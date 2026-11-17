package runner

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// GBWork is goatbuilder's work directory for a peering: its journal, the
// packages, the agreement, the plan and the acceptance evidence.
func (r *Runner) GBWork(them string) string { return filepath.Join(r.root, "gb", them) }

// PlanView is the bounded plan as a person reads it before approving.
type PlanView struct {
	Hash      string
	Verdict   string
	Transport string
	Subnet    string
	Conflicts []string
	Owns      []string // what the peering owns on shared hosts
	Restarts  []Restart
	NotReady  []string // readiness rows that didn't pass and do apply
	NotApply  []string // readiness rows goatbuilder skipped as not applicable
	Admission string   // what our core will admit, as goatbuilder wrote it
	Admits    *Admits  // the same, in plain words
}

// Restart is one thing Deploy starts or restarts.
type Restart struct {
	Phase  string
	What   string
	Effect string // what it means for people
	Shared bool   // it touches more than this partner
}

// Admits is the admission in plain words, read from goatbuilder's review.
type Admits struct {
	Names    []string // the certificate names our core will let in
	Writes   []string // what they may write
	Reads    []string // what they may read, from peerings.yml (what the router enforces)
	TheirCA  string   // in groups of four
	Digest   string   // the agreement digest the admission is bound to
	Restarts bool     // the core router restarts
}

var (
	reCN     = regexp.MustCompile(`cert_common_names:\s*\["([^"]+)"\]`)
	reCA     = regexp.MustCompile(`their CA\s+\d+ groups:\s*([0-9a-f ]+?)\s*\(`)
	reDigest = regexp.MustCompile(`Agreement digest:\s*(sha256:[0-9a-f]{64})`)
)

// admits reads the review goatbuilder wrote. The write rule is the one named
// fed-w-<them>; the reads are the partner's own entry in peerings.yml, which
// is what the router enforces (the fragment's broad read rule is not).
func (r *Runner) admits(them, review string) *Admits {
	a := &Admits{Restarts: strings.Contains(review, "zenoh-deploy.yml")}
	for _, m := range reCN.FindAllStringSubmatch(review, -1) {
		a.Names = append(a.Names, m[1])
	}
	if m := reCA.FindStringSubmatch(review); m != nil {
		a.TheirCA = strings.TrimSpace(m[1])
	}
	if m := reDigest.FindStringSubmatch(review); m != nil {
		a.Digest = m[1]
	}
	if i := strings.Index(review, `id: "fed-w-`+them+`"`); i >= 0 {
		a.Writes = quoted(review[i:], "key_exprs: [", "]")
	}
	files, _ := filepath.Glob(filepath.Join(r.root, "repos", "config", "ops", "ansible", "group_vars", "*_hosts", "peerings.yml"))
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		t := string(b)
		re := regexp.MustCompile(`(?m)^\s*- sovereign: ` + regexp.QuoteMeta(them) + `\s*$`)
		loc := re.FindStringIndex(t)
		if loc == nil {
			continue
		}
		rest := t[loc[1]:]
		if j := regexp.MustCompile(`(?m)^\s*- sovereign:`).FindStringIndex(rest); j != nil {
			rest = rest[:j[0]]
		}
		if k := strings.Index(rest, "release_key_exprs:"); k >= 0 {
			block := rest[k+len("release_key_exprs:"):]
			if e := strings.Index(block, "release_interest_key_exprs"); e >= 0 {
				block = block[:e]
			}
			a.Reads = regexp.MustCompile(`[a-zA-Z0-9_./*-]+/\*\*`).FindAllString(block, -1)
		}
		break
	}
	return a
}

// quoted returns the quoted strings between the first open and the next close.
func quoted(s, open, close string) []string {
	i := strings.Index(s, open)
	if i < 0 {
		return nil
	}
	s = s[i+len(open):]
	if j := strings.Index(s, close); j >= 0 {
		s = s[:j]
	}
	var out []string
	for _, m := range regexp.MustCompile(`"([^"]+)"`).FindAllStringSubmatch(s, -1) {
		out = append(out, m[1])
	}
	return out
}

// Plan reads <work>/plan.json and the admission review, if the plan step has
// written them.
func (r *Runner) Plan(them string) (*PlanView, bool) {
	b, err := os.ReadFile(filepath.Join(r.GBWork(them), "plan.json"))
	if err != nil {
		return nil, false
	}
	var raw struct {
		Hash      string `json:"hash"`
		Verdict   any    `json:"verdict"`
		Agreement struct {
			Transport  any `json:"transport"`
			LinkSubnet any `json:"link_subnet"`
		} `json:"agreement"`
		Conflicts []any `json:"conflicts"`
		Resources []struct {
			Kind, Name, On string
		} `json:"resources"`
		Restarts  []any `json:"restarts"`
		Readiness []struct {
			Check, Outcome, Code, Detail string
		} `json:"readiness"`
	}
	if json.Unmarshal(b, &raw) != nil {
		return nil, false
	}
	v := &PlanView{Hash: raw.Hash, Verdict: text(raw.Verdict), Transport: text(raw.Agreement.Transport), Subnet: text(raw.Agreement.LinkSubnet)}
	for _, c := range raw.Conflicts {
		v.Conflicts = append(v.Conflicts, text(c))
	}
	for _, res := range raw.Resources {
		v.Owns = append(v.Owns, strings.TrimSpace(fmt.Sprintf("%s %s on %s", res.Kind, res.Name, res.On)))
	}
	for _, x := range raw.Restarts {
		v.Restarts = append(v.Restarts, restart(x))
	}
	for _, x := range raw.Readiness {
		o := strings.ToUpper(x.Outcome)
		switch {
		case o == "PASS" || o == "OK" || o == "":
		case o == "NOT APPLICABLE":
			v.NotApply = append(v.NotApply, x.Check+": "+x.Detail)
		default:
			v.NotReady = append(v.NotReady, strings.TrimSpace(fmt.Sprintf("%s: %s %s %s", x.Check, x.Outcome, x.Code, x.Detail)))
		}
	}
	if a, err := os.ReadFile(filepath.Join(r.GBWork(them), "admission", "review.md")); err == nil {
		v.Admission = strings.TrimSpace(string(a))
		v.Admits = r.admits(them, v.Admission)
	} else if a, err := os.ReadFile(filepath.Join(r.GBWork(them), "admission-summary.txt")); err == nil {
		v.Admission = strings.TrimSpace(string(a))
	}
	return v, true
}

// restart puts one of the plan's restarts in plain words.
func restart(x any) Restart {
	m, ok := x.(map[string]any)
	if !ok {
		return Restart{What: text(x)}
	}
	rs := Restart{What: text(m["what"])}
	if n, ok := m["phase"].(float64); ok {
		rs.Phase = fmt.Sprintf("%d", int(n))
	}
	switch {
	case strings.Contains(rs.What, "core router"):
		rs.Shared = true
		rs.Effect = "Everything connected to our core drops for a few seconds and reconnects, other partners' links included."
	case strings.Contains(text(m["required"]), "depends"):
		rs.Effect = "Only this partner, and only if we send them anything."
	default:
		rs.Effect = "Only this partner's link."
	}
	return rs
}

// text flattens a JSON value goatbuilder may write as a string or an object.
func text(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// Check is one acceptance check from the evidence.
type Check struct {
	Name, Verdict, Reason string
}

// AcceptanceView is our half of acceptance, from the evidence goatbuilder wrote.
type AcceptanceView struct {
	Verdict string
	Checks  []Check
	Counts  map[string]int
}

// Acceptance reads <work>/evidence/acceptance/result.json.
func (r *Runner) Acceptance(them string) (*AcceptanceView, bool) {
	b, err := os.ReadFile(filepath.Join(r.GBWork(them), "evidence", "acceptance", "result.json"))
	if err != nil {
		return nil, false
	}
	var raw struct {
		Verdict string         `json:"verdict"`
		Counts  map[string]int `json:"counts"`
		Checks  []struct {
			Name    string `json:"name"`
			Verdict string `json:"verdict"`
			Reason  string `json:"reason"`
		} `json:"checks"`
	}
	if json.Unmarshal(b, &raw) != nil {
		return nil, false
	}
	v := &AcceptanceView{Verdict: raw.Verdict, Counts: raw.Counts}
	for _, c := range raw.Checks {
		v.Checks = append(v.Checks, Check{c.Name, strings.ToUpper(c.Verdict), c.Reason})
	}
	return v, true
}

// Explain is what `goatbuilder explain` said about the code a failed step
// stopped on, kept by the step beside its work.
func (r *Runner) Explain(them, phaseID string) string {
	b, err := os.ReadFile(filepath.Join(r.root, "work", them, phaseID+".explain"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}
