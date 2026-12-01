package runner

import (
	"bufio"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/philosoma/federation/internal/store"
)

// SendPhase is the log name and busy marker of a "what we send" change.
const SendPhase = "send"

// AcceptPhase is the log name and busy marker of a "what we accept" change.
const AcceptPhase = "accept"

// Topic is a group of internal topics released together: the turret, say.
type Topic struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Detail string   `json:"detail,omitempty"`
	Src    []string `json:"src"`
	Found  bool     `json:"-"` // on the core, not in the release file yet
}

// ReleasePlan is the release file: the topics we can send and who gets which.
type ReleasePlan struct {
	Set    string              `json:"set"`
	Topics []Topic             `json:"topics"`
	Send   map[string][]string `json:"send"`
	Accept map[string][]string `json:"accept"` // partner -> <set>/<app> copied into its pseudo-slot
	Legacy bool                `json:"-"`      // still the old shared src -> dst list
}

// SendResult is how the last change for a partner went.
type SendResult struct {
	Status string // passed, failed
	Note   string
	At     time.Time
	By     string
}

func releaseFile() string {
	if f := os.Getenv("FED_RELEASE_FILE"); f != "" {
		return f
	}
	return "ops/release-bridge/release-bridge.json"
}

// Release reads the release file from the config clone the status check keeps
// fresh. ok is false when there isn't one.
func (r *Runner) Release() (ReleasePlan, bool) {
	b, err := os.ReadFile(filepath.Join(r.root, "repos", "config-status", releaseFile()))
	if err != nil {
		return ReleasePlan{}, false
	}
	var raw struct {
		ReleasePlan
		Map []json.RawMessage `json:"map"`
	}
	if json.Unmarshal(b, &raw) != nil {
		return ReleasePlan{}, false
	}
	p := raw.ReleasePlan
	p.Legacy = len(raw.Map) > 0
	return p, true
}

// LastSend is how the last change for a partner went, if there was one since
// the app started.
func (r *Runner) LastSend(them string) (SendResult, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	res, ok := r.sends[SendPhase+"/"+them]
	return res, ok
}

// BackoutPhase is the log name and busy marker of a goatbuilder backout.
const BackoutPhase = "backout"

// LastBackout is how the last backout (or its dry run) for a partner went.
func (r *Runner) LastBackout(them string) (SendResult, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	res, ok := r.sends[BackoutPhase+"/"+them]
	return res, ok
}

// StartBackout backs one goatbuilder peering out, or with dry only surveys
// what that would remove. In the background, waiting its turn like a phase.
func (r *Runner) StartBackout(them, name string, dry bool, by string) error {
	p, ok := r.st.Get(them)
	if !ok || p.Method != store.MethodGoatbuilder {
		return errors.New("backout is for peerings run by goatbuilder federate")
	}
	if err := r.claim(them, BackoutPhase); err != nil {
		return err
	}
	d := "0"
	if dry {
		d = "1"
	}
	go r.runAction(them, name, BackoutPhase, "gb-backout.sh", []string{"FED_BACKOUT_DRY=" + d}, by)
	return nil
}

// claim takes the one-at-a-time slot for an action.
func (r *Runner) claim(them, kind string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.current != "" {
		return fmt.Errorf("something else is running (%s). Wait for it to finish.", r.current)
	}
	r.current = them + "/" + kind
	r.progress = Progress{Started: time.Now()}
	return nil
}

// FoundTopics: what the core router has publishers for that no topic in the
// release file covers, one topic per publisher slot and app (<slot>/<app>).
// A found topic's sources are the exact keys seen, never a prefix: a key the
// app starts publishing later (its commands, say) isn't sent until it's
// ticked in its own right.
func FoundTopics(plan ReleasePlan, published []string) []Topic {
	covered := func(k string) bool {
		for _, t := range plan.Topics {
			for _, src := range t.Src {
				src = strings.Trim(src, "/")
				if k == src || strings.HasPrefix(k, src+"/") {
					return true
				}
			}
		}
		return false
	}
	// A partner's accepted data, copied into its pseudo-slot, isn't ours.
	pseudo := map[string]bool{}
	for them := range plan.Accept {
		pseudo[PseudoSlot(them)] = true
	}
	var out []Topic
	idx := map[string]int{}
	for _, k := range published {
		p := strings.SplitN(k, "/", 3)
		if len(p) < 2 || !foundSlot.MatchString(p[0]) || pseudo[p[0]] || !foundPart.MatchString(p[1]) || covered(k) {
			continue
		}
		g := p[0] + "/" + p[1]
		i, ok := idx[g]
		if !ok {
			i = len(out)
			idx[g] = i
			out = append(out, Topic{ID: "found-" + p[1] + "-" + p[0][:8], Name: p[1], Found: true})
		}
		out[i].Src = append(out[i].Src, k)
	}
	for i := range out {
		var rest []string
		for _, k := range out[i].Src {
			if p := strings.SplitN(k, "/", 3); len(p) == 3 {
				rest = append(rest, p[2])
			}
		}
		out[i].Detail = strings.Join(rest, ", ")
		if out[i].Detail != "" {
			out[i].Detail += " · "
		}
		out[i].Detail += "slot " + out[i].Src[0][:8]
	}
	return out
}

var (
	foundSlot = regexp.MustCompile(`^[0-9a-f]{32}$`)
	foundPart = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
)

// StartSend sets which topics a partner gets: commits the release file and
// restarts the bridge, in the background. It waits its turn like a phase. A
// ticked topic found on the core is added to the release file first (and the
// file is started if there isn't one).
func (r *Runner) StartSend(them, name string, topics []string, by string) error {
	if !store.ValidSovereign(them) {
		return errors.New("unknown partner")
	}
	plan, _ := r.Release()
	if plan.Legacy {
		return errors.New("the release file still uses the old shared list: convert it first (see the README)")
	}
	var known []string
	for _, t := range plan.Topics {
		known = append(known, t.ID)
	}
	found := FoundTopics(plan, r.Status().Published)
	var add []Topic
	for _, t := range topics {
		if slices.Contains(known, t) {
			continue
		}
		i := slices.IndexFunc(found, func(f Topic) bool { return f.ID == t })
		if i < 0 {
			return fmt.Errorf("unknown topic %q", t)
		}
		add = append(add, found[i])
	}
	newJSON, err := json.Marshal(add)
	if err != nil {
		return err
	}
	if err := r.claim(them, SendPhase); err != nil {
		return err
	}
	go r.runAction(them, name, SendPhase, "send.sh", []string{"FED_SEND=" + strings.Join(topics, " "), "FED_SEND_NEW=" + string(newJSON)}, by)
	return nil
}

// runAction runs one script that isn't a phase (a release change, a backout)
// and keeps how it went.
func (r *Runner) runAction(them, name, kind, script string, extra []string, by string) {
	res := SendResult{Status: store.StatusFailed, By: by}
	defer func() {
		res.At = time.Now().UTC()
		r.mu.Lock()
		if r.sends == nil {
			r.sends = map[string]SendResult{}
		}
		r.sends[kind+"/"+them] = res
		r.mu.Unlock()
		r.log.Info("action finished", "kind", kind, "them", them, "env", extra, "status", res.Status, "by", by)
		// Refresh the status clone before the page stops showing "Applying",
		// or it redraws the old choice from the stale clone.
		r.measure(context.Background())
		r.release()
	}()

	work := filepath.Join(r.root, "work", them)
	logPath := r.LogPath(them, kind)
	if err := errors.Join(os.MkdirAll(filepath.Dir(logPath), 0o700), os.MkdirAll(work, 0o700)); err != nil {
		res.Note = err.Error()
		return
	}
	logf, err := os.OpenFile(logPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		res.Note = err.Error()
		return
	}
	defer logf.Close()
	fmt.Fprintf(logf, "== %s %s %v\n== %s, by %s\n\n", kind, them, extra, time.Now().UTC().Format(time.RFC3339), orDash(by))

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "bash", filepath.Join(r.root, "scripts", script))
	cmd.Dir = work
	cmd.Env = append(append([]string{}, r.env...),
		"FED_US="+r.us, "FED_THEM="+them, "FED_NAME="+name, "FED_WORK="+work,
		"FED_STATE="+r.root, "FED_SCRIPTS="+filepath.Join(r.root, "scripts"))
	cmd.Env = append(cmd.Env, extra...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	done := make(chan struct{})
	go func() {
		defer close(done)
		sc := bufio.NewScanner(pr)
		for sc.Scan() {
			line := sc.Text()
			if rest, ok := strings.CutPrefix(line, "::note "); ok {
				res.Note = rest
			}
			if strings.HasPrefix(line, "::") {
				continue
			}
			fmt.Fprintln(logf, line)
		}
		_, _ = io.Copy(io.Discard, pr)
	}()
	err = cmd.Run()
	pw.Close()
	<-done
	if err != nil {
		fmt.Fprintf(logf, "\n== FAILED: %v\n", err)
		if res.Note == "" {
			res.Note = "The change failed. Open the log."
		}
		return
	}
	fmt.Fprintf(logf, "\n== done\n")
	res.Status, res.Note = store.StatusPassed, ""
}

// GBStatus is what `goatbuilder federate status` recorded for one peering, as
// the status check last wrote it: its next step and last acceptance verdict.
type GBStatus struct {
	Next       string
	Acceptance string
	LastRun    string
}

// GoatbuilderStatus reads it; ok is false when goatbuilder knows nothing of them.
func (r *Runner) GoatbuilderStatus(them string) (GBStatus, bool) {
	b, err := os.ReadFile(filepath.Join(r.root, "gb-status.json"))
	if err != nil {
		return GBStatus{}, false
	}
	var raw struct {
		Peerings []struct {
			Peering string `json:"peering"`
			Next    any    `json:"next"`
			LastRun *struct {
				Stage   string `json:"stage"`
				Outcome string `json:"outcome"`
			} `json:"last_run"`
			Acceptance *struct {
				Verdict   string `json:"verdict"`
				Agreement string `json:"agreement"`
			} `json:"acceptance"`
		} `json:"peerings"`
	}
	if json.Unmarshal(b, &raw) != nil {
		return GBStatus{}, false
	}
	for _, p := range raw.Peerings {
		if p.Peering != them {
			continue
		}
		var s GBStatus
		if p.Next != nil {
			s.Next = fmt.Sprint(p.Next)
		}
		if p.LastRun != nil {
			s.LastRun = strings.TrimSpace(p.LastRun.Stage + " " + p.LastRun.Outcome)
		}
		if p.Acceptance != nil && p.Acceptance.Verdict != "" {
			s.Acceptance = p.Acceptance.Verdict
			if p.Acceptance.Agreement == "stale" {
				s.Acceptance += " (stale: a different agreement)"
			}
		}
		return s, true
	}
	return GBStatus{}, false
}

// PseudoSlot is the slot a partner's accepted data is put under on our core:
// md5("fed:<them>") in hex, as the release bridge computes it.
func PseudoSlot(them string) string {
	h := md5.Sum([]byte("fed:" + them))
	return hex.EncodeToString(h[:])
}

// InboundTopics: the <set>/<app> a partner's release put on our core, from
// keys from/<them>/<set>/<us>/<app>/..., sorted.
func InboundTopics(us, them string, keys []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, k := range keys {
		p := strings.SplitN(k, "/", 6)
		if len(p) < 5 || p[0] != "from" || p[1] != them || p[3] != us || them == us || !acceptSet.MatchString(p[2]) || !foundPart.MatchString(p[4]) {
			continue
		}
		if it := p[2] + "/" + p[4]; !seen[it] {
			seen[it] = true
			out = append(out, it)
		}
	}
	slices.Sort(out)
	return out
}

var acceptSet = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// LastAccept is how the last "what we accept" change for a partner went.
func (r *Runner) LastAccept(them string) (SendResult, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	res, ok := r.sends[AcceptPhase+"/"+them]
	return res, ok
}

// StartAccept sets which of a partner's topics we copy into its pseudo-slot:
// commits the release file and restarts the bridge, in the background. Only
// topics already accepted or seen arriving from that partner can be ticked.
func (r *Runner) StartAccept(them, name string, items []string, by string) error {
	if !store.ValidSovereign(them) {
		return errors.New("unknown partner")
	}
	plan, _ := r.Release()
	if plan.Legacy {
		return errors.New("the release file still uses the old shared list: convert it first (see the README)")
	}
	known := append(slices.Clone(plan.Accept[them]), InboundTopics(r.us, them, r.Status().Inbound)...)
	for _, it := range items {
		if !slices.Contains(known, it) {
			return fmt.Errorf("%q hasn't arrived from that partner", it)
		}
	}
	if err := r.claim(them, AcceptPhase); err != nil {
		return err
	}
	go r.runAction(them, name, AcceptPhase, "accept.sh", []string{"FED_ACCEPT=" + strings.Join(items, " ")}, by)
	return nil
}
