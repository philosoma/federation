// Package server draws the one Federation page and starts phase runs.
package server

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/philosoma/federation/internal/runner"
	"github.com/philosoma/federation/internal/store"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static
var staticFS embed.FS

// Config is what the server needs from the config file.
type Config struct {
	SiteName       string
	Flag           string
	RequiredGroups []string // empty: no group check (loopback only, enforced by main)
	FrameAncestors []string // origins allowed to show the page in a frame, e.g. Signpost; empty: none
	FlashlightURL  string   // Flashlight's address, for "see their data" links; empty: no links
	Us             string   // our sovereign id
	PublicName     string   // the forwarder's name partners dial, e.g. fed.example.org
	SummaryKeysDir string   // service keys allowed to read /api/summary; empty: the summary is off
}

type server struct {
	cfg     Config
	st      *store.Store
	run     *runner.Runner
	version string
	log     *slog.Logger
	tmpl    *template.Template
}

// New builds the HTTP handler.
func New(cfg Config, st *store.Store, run *runner.Runner, version string, log *slog.Logger) (http.Handler, error) {
	tmpl, err := template.New("").Funcs(template.FuncMap{
		"ago":   ago,
		"label": outputLabel,
		"upper": strings.ToUpper,
		// isURL: an output that is a web address is shown as a link.
		"isURL": func(v string) bool { return strings.HasPrefix(v, "https://") },
		// flag gives the flag file for an alpha-3 code, or "" when there's none
		// (a code that isn't a country, such as uk1).
		"flag": func(them string) string { c, _ := country3(them); return c.Flag },
	}).ParseFS(templateFS, "templates/*.html")
	if err != nil {
		return nil, err
	}
	s := &server{cfg: cfg, st: st, run: run, version: version, log: log, tmpl: tmpl}

	static, err := fs.Sub(staticFS, "static")
	if err != nil {
		return nil, err
	}
	app := http.NewServeMux()
	// Status is the front page; Setup runs the phases.
	app.HandleFunc("GET /{$}", s.handleStatus)
	app.HandleFunc("GET /setup", s.handlePage)
	app.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/", http.StatusMovedPermanently)
	})
	app.HandleFunc("GET /api/state", s.handleState)
	app.HandleFunc("POST /peerings", s.handleCreate)
	app.HandleFunc("POST /run", s.handleRun)
	app.HandleFunc("POST /record", s.handleRecord)
	app.HandleFunc("POST /delete", s.handleDelete)
	app.HandleFunc("POST /listen", s.handleListen)
	app.HandleFunc("POST /rename", s.handleRename)
	app.HandleFunc("POST /send", s.handleSend)
	app.HandleFunc("POST /accept", s.handleAccept)
	app.HandleFunc("POST /backout", s.handleBackout)
	app.HandleFunc("POST /restart", s.handleRestart)
	app.HandleFunc("POST /spire", s.handleSpire)
	app.HandleFunc("GET /log", s.handleLog)
	app.Handle("GET /static/", http.StripPrefix("/static/", cacheStatic(http.FileServerFS(static))))

	root := http.NewServeMux()
	root.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprintln(w, "ok")
	})
	// Read by Signpost with a service key, not through the login door.
	root.HandleFunc("GET /api/summary", s.handleSummary)
	root.Handle("/", s.requireGroup(sameOrigin(app)))
	return securityHeaders(root, cfg.FrameAncestors), nil
}

// ----- Access -------------------------------------------------------------

// requireGroup is a second check behind the oauth2-proxy door. Only
// X-Forwarded-Groups is read: oauth2-proxy sets it from the session.
func (s *server) requireGroup(next http.Handler) http.Handler {
	if len(s.cfg.RequiredGroups) == 0 {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, line := range r.Header.Values("X-Forwarded-Groups") {
			for _, g := range strings.Split(line, ",") {
				if slices.Contains(s.cfg.RequiredGroups, strings.TrimSpace(g)) {
					next.ServeHTTP(w, r)
					return
				}
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		http.Error(w, "You do not have access to Federation.", http.StatusForbidden)
	})
}

// sameOrigin refuses cross-site writes. Sec-Fetch-Site is set by the browser
// and can't be forged by a page; Origin is the fallback for older clients.
func sameOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			if site := r.Header.Get("Sec-Fetch-Site"); site != "" {
				if site != "same-origin" && site != "none" {
					http.Error(w, "Cross-site request refused.", http.StatusForbidden)
					return
				}
			} else if o := r.Header.Get("Origin"); o != "" {
				u, err := url.Parse(o)
				if err != nil || u.Host != r.Host {
					http.Error(w, "Cross-site request refused.", http.StatusForbidden)
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func securityHeaders(next http.Handler, frameAncestors []string) http.Handler {
	ancestors := "'none'"
	if len(frameAncestors) > 0 {
		ancestors = strings.Join(frameAncestors, " ")
	}
	csp := "default-src 'none'; style-src 'self'; script-src 'self'; connect-src 'self'; img-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors " + ancestors
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

func cacheStatic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-cache")
		next.ServeHTTP(w, r)
	})
}

func viewer(r *http.Request) string {
	if e := r.Header.Get("X-Forwarded-Email"); e != "" {
		return e
	}
	return r.Header.Get("X-Forwarded-User")
}

// ----- Page ---------------------------------------------------------------

type pageData struct {
	Tab                                string // "setup" or "status"
	PublicName                         string
	Site, Flag, Viewer, Version, Error string
	Peerings                           []store.Peering
	Sel                                *store.Peering
	Busy                               string
	Rows                               []row
	Done, Total                        int
	CanChangeListener                  bool
	Backout                            *backoutView
	Legacy, LegacyDone, AllDone        bool
	StepNow                            int
	GB                                 *runner.GBStatus
	Endpoint                           *runner.Endpoint
	Now                                time.Time
	Status                             *statusView
}

type backoutView struct {
	Running, Busy bool
	Last, Note    string
}

type row struct {
	runner.Phase
	Status, Chip, StatusText string
	Note                     string
	Outputs                  []kv // values that belong to neither side
	Ours, Theirs             []kv // codes to give them, and codes to check with them
	Partner                  string
	ShowAfter                bool
	Confirm                  []kv
	CanRun                   bool
	Why                      string
	Log                      string
	OpenLog                  bool
	Finished                 time.Time
	Took                     string // how long the last run took
	By                       string
	Progress                 *progressView
	Index                    int  // 1-based position
	Done, Current, Locked    bool // finished; the one to do now; waiting on an earlier step
	Summary                  string
	Verb                     string // the run button's label
	ConfirmText              string // a confirm dialog before running
	Checks                   []checkRow
	Plan                     *runner.PlanView
	CAMatch, DigestMatch     bool // the admission names the CA and agreement confirmed with them
	Acc                      *runner.AcceptanceView
	Explain                  string
}

// checkRow is one line of the readiness list: ok, warn or fail.
type checkRow struct{ State, Name, Detail string }

type progressView struct {
	N       int    `json:"n"`
	M       int    `json:"m"`
	Pct     int    `json:"pct"`
	Label   string `json:"label"`
	Elapsed string `json:"elapsed"`
	Left    string `json:"left"`
}

func (s *server) progressOf(them, phaseID string) *progressView {
	p, ok := s.run.ProgressOf(them, phaseID)
	if !ok {
		return nil
	}
	label := p.Label
	if p.Phase != "" {
		label += " · " + p.Phase
	}
	return &progressView{N: p.N, M: p.M, Pct: p.Pct(), Label: label, Elapsed: elapsed(time.Since(p.Started)), Left: p.Remaining()}
}

func elapsed(d time.Duration) string {
	d = d.Round(time.Second)
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	return fmt.Sprintf("%dm %02ds", int(d.Minutes()), int(d.Seconds())%60)
}

type kv struct{ Key, Value string }

func (s *server) handlePage(w http.ResponseWriter, r *http.Request) {
	list := s.st.List()
	d := pageData{Tab: "setup", PublicName: s.cfg.PublicName, Site: s.cfg.SiteName, Flag: s.cfg.Flag, Viewer: viewer(r), Version: s.version,
		Error: r.URL.Query().Get("error"), Peerings: list, Busy: s.run.Busy(), Now: time.Now()}
	// /setup?new shows only the new-peering form. With no peering named and
	// every peering finished, that's what Setup opens on too.
	want := r.URL.Query().Get("n")
	_, showNew := r.URL.Query()["new"]
	if want == "" && !showNew {
		showNew = true
		for i := range list {
			if _, done, total := s.rows(&list[i], ""); done < total && list[i].Method == store.MethodGoatbuilder {
				showNew = false
				break
			}
		}
	}
	for i := range list {
		if showNew && want == "" {
			break
		}
		if want == "" || list[i].Them == want {
			d.Sel = &list[i]
			break
		}
	}
	if d.Sel != nil {
		d.Rows, d.Done, d.Total = s.rows(d.Sel, d.Busy)
		d.Legacy = d.Sel.Method != store.MethodGoatbuilder
		d.AllDone = !d.Legacy && d.Done == d.Total
		d.StepNow = min(d.Done+1, d.Total)
		if d.Legacy {
			run := d.Sel.Runs["p14"]
			d.LegacyDone = run != nil && run.Status == store.StatusPassed
		}
		if d.Sel.Method == store.MethodGoatbuilder {
			b := &backoutView{Running: d.Busy == d.Sel.Them+"/"+runner.BackoutPhase, Busy: d.Busy != ""}
			if res, ok := s.run.LastBackout(d.Sel.Them); ok {
				b.Last = fmt.Sprintf("%s %s by %s", map[bool]string{true: "Passed", false: "Failed"}[res.Status == store.StatusPassed], ago(time.Now(), res.At), res.By)
				b.Note = res.Note
			}
			d.Backout = b
			if g, ok := s.run.GoatbuilderStatus(d.Sel.Them); ok {
				d.GB = &g
			}
		}
		p5 := d.Sel.Runs["g2"]
		d.CanChangeListener = d.Busy == "" && (p5 == nil || p5.Status != store.StatusPassed)
		if d.Sel.WeListen && s.cfg.PublicName != "" {
			if ep, ok := s.run.EndpointFor(d.Sel.Them, s.cfg.PublicName); ok {
				d.Endpoint = &ep
			}
		}
	}
	s.render(w, "page.html", d)
}

func (s *server) rows(p *store.Peering, busy string) (rows []row, done, total int) {
	for _, ph := range runner.Phases {
		run := p.Runs[ph.ID]
		if run == nil {
			run = &store.Run{}
		}
		rw := row{Phase: ph, Status: run.Status, Note: run.Note, Finished: run.Finished, By: run.By}
		if !run.Started.IsZero() && run.Finished.After(run.Started) {
			rw.Took = elapsed(run.Finished.Sub(run.Started))
		}
		rw.Chip, rw.StatusText = chip(run.Status)
		// "Not yet" from a step (their package isn't published, say) is their
		// move, not ours; a step that ran and wants a confirmation is ours.
		if run.Status == store.StatusWaiting && run.Exit == runner.ExitWaiting {
			rw.StatusText = "Waiting for them"
		}
		rw.Partner = p.Name
		rw.Index, rw.ConfirmText, rw.Summary = len(rows)+1, ph.Confirm, run.Outputs["summary"]
		rw.Done = run.Status == store.StatusPassed
		rw.Verb = "Run"
		if ph.ID == "ready" {
			rw.Verb = "Check"
		}
		for _, k := range sortedKeys(run.Outputs) {
			switch {
			case k == "summary" || strings.HasPrefix(k, "raw_"):
			case strings.HasPrefix(k, "check_"):
				if f := strings.SplitN(run.Outputs[k], "|", 3); len(f) == 3 {
					rw.Checks = append(rw.Checks, checkRow{f[0], f[1], f[2]})
				}
			case strings.HasPrefix(k, "our_"):
				rw.Ours = append(rw.Ours, kv{k, run.Outputs[k]})
			case strings.HasPrefix(k, "their_"):
				rw.Theirs = append(rw.Theirs, kv{k, run.Outputs[k]})
			default:
				rw.Outputs = append(rw.Outputs, kv{k, run.Outputs[k]})
			}
		}
		// The ticks only after a run that got everything to check: a "not yet"
		// (their package isn't published) has nothing to confirm.
		rw.ShowAfter = run.Status == store.StatusWaiting && run.Exit == 0 && len(ph.After) > 0
		for _, f := range ph.After {
			if v, ok := run.Confirm[f.Key]; ok {
				if f.Kind == "check" {
					v = "yes"
				}
				rw.Confirm = append(rw.Confirm, kv{f.Label, v})
			}
		}
		rw.CanRun, rw.Why = runner.CanRun(p, ph.ID)
		if busy != "" {
			rw.CanRun, rw.Why = false, "Another phase is running."
		}
		if run.Status != "" {
			rw.Log = s.run.Tail(p.Them, ph.ID, 48<<10)
		}
		rw.OpenLog = run.Status == store.StatusFailed
		if run.Status == store.StatusFailed {
			rw.Explain = s.run.Explain(p.Them, ph.ID)
		}
		if ph.ID == "g4" && run.Status != "" && run.Status != store.StatusRunning && run.Status != store.StatusFailed {
			if pv, ok := s.run.Plan(p.Them); ok {
				rw.Plan = pv
				// Match the admission against what was confirmed with them.
				if a := pv.Admits; a != nil {
					if g2 := p.Runs["g2"]; g2 != nil && a.TheirCA != "" {
						rw.CAMatch = strings.ReplaceAll(g2.Outputs["their_ca"], " ", "") == strings.ReplaceAll(a.TheirCA, " ", "")
					}
					if g3 := p.Runs["g3"]; g3 != nil && a.Digest != "" {
						rw.DigestMatch = g3.Outputs["raw_digest"] == a.Digest
					}
				}
			}
		}
		if ph.ID == "g6" && run.Status != "" && run.Status != store.StatusRunning {
			if av, ok := s.run.Acceptance(p.Them); ok {
				rw.Acc = av
			}
		}
		if run.Status == store.StatusRunning {
			rw.Progress = s.progressOf(p.Them, ph.ID)
		}
		if !ph.Optional {
			total++
			if run.Status == store.StatusPassed {
				done++
			}
		}
		rows = append(rows, rw)
	}
	// The one step to do now is the first that isn't done; later ones wait.
	cur := -1
	for i := range rows {
		if !rows[i].Done && !rows[i].Optional {
			cur = i
			break
		}
	}
	for i := range rows {
		rows[i].Current = i == cur
		rows[i].Locked = cur >= 0 && i > cur && rows[i].Status == ""
	}
	return rows, done, total
}

func chip(status string) (string, string) {
	switch status {
	case store.StatusRunning:
		return "info", "Running"
	case store.StatusPassed:
		return "ok", "Done"
	case store.StatusFailed:
		return "err", "Failed"
	case store.StatusWaiting:
		return "warn", "Waiting for you"
	}
	return "", "Not run"
}

// HasFlag reports whether a flag file is bundled for an alpha-2 code.
func HasFlag(code string) bool {
	_, err := staticFS.ReadFile("static/flags/" + code + ".svg")
	return err == nil && code != "" && !strings.ContainsAny(code, "./")
}

// ----- Status ---------------------------------------------------------------

type statusView struct {
	Checked                  string
	Errors                   []string
	Links                    []linkRow
	Live, Attention, Setting int
}

type linkRow struct {
	Them, Name              string
	Chip, StateText         string
	Handshake, Traffic      string
	EdgeRouter, Republisher string
	Expires                 string
	DaysLeft                int
	Problems                []string
	FlashFrom, FlashOurs    string
	SetupLink, SetupNote    string
	Dials, Tunnel, Link     string // who dials whom and where; our WireGuard end; the link's addresses
	Admitted                bool
	Send                    *sendView
	Accept                  *acceptView
}

// acceptView is the "what we accept" box on a partner's card: their topics,
// copied into their pseudo-slot on our core.
type acceptView struct {
	Them, Name string
	Slot       string // the pseudo-slot it's copied into
	Topics     []topicBox
	Applying   bool
	Failed     string
	Done       string
	Busy       bool
	Summary    string
	Open       bool
}

// sendView is the "what we send" box on a partner's card.
type sendView struct {
	Them     string
	Name     string
	Topics   []topicBox
	Found    []topicBox // on the core, not in the release file yet
	NoFile   bool       // the release file has no topics (or there isn't one)
	Applying bool       // the change is being applied now
	Failed   string     // the last change failed: why
	Done     string     // the last change: when and by whom
	Busy     bool       // something else is running: the boxes can't be saved
	Summary  string     // what goes now, for the closed box: "Sentry turret, Sat tracker"
	Open     bool       // start open: applying, or the last change failed
}

type topicBox struct {
	ID, Name, Detail string
	On               bool
}

func (s *server) handleStatus(w http.ResponseWriter, r *http.Request) {
	list := s.st.List()
	d := pageData{Tab: "status", PublicName: s.cfg.PublicName, Site: s.cfg.SiteName, Flag: s.cfg.Flag, Viewer: viewer(r), Version: s.version,
		Error: r.URL.Query().Get("error"), Peerings: list, Busy: s.run.Busy(), Now: time.Now()}
	d.Status = s.buildStatus(list, d.Busy)
	s.render(w, "page.html", d)
}

// buildStatus measures each link and counts them, for the status page and
// the summary Signpost reads.
func (s *server) buildStatus(list []store.Peering, busy string) *statusView {
	snap := s.run.Status()
	v := &statusView{Errors: snap.Errors}
	if !snap.Checked.IsZero() {
		v.Checked = ago(time.Now(), snap.Checked)
	}
	records := map[string]store.Peering{}
	for _, p := range list {
		records[p.Them] = p
	}
	plan, havePlan := s.run.Release()
	seen := map[string]bool{}
	for _, l := range snap.Links {
		seen[l.Them] = true
		row := s.linkRow(l, records)
		row.Accept = s.acceptView(l.Them, row.Name, plan, snap.Inbound, busy)
		found := runner.FoundTopics(plan, snap.Published)
		if (havePlan && !plan.Legacy) || (!havePlan && len(found) > 0) {
			row.Send = s.sendView(l.Them, row.Name, plan, found, busy)
			if row.FlashOurs != "" {
				set := plan.Set
				if set == "" {
					set = "REL-ALL"
				}
				row.FlashOurs = strings.TrimRight(s.cfg.FlashlightURL, "/") + "/?key=" + url.QueryEscape("from/"+s.cfg.Us+"/"+set+"/"+l.Them+"/**") + "&since=15m"
			}
		}
		// Admitted on the core but still being set up here (phase 10 passed,
		// 11-14 to go): that's progress, not a fault, so not red.
		// A link that is up stays shown as it measures, with a note (a renewal
		// of a running peering must not hide its health).
		if p, ok := records[l.Them]; ok && p.Method == store.MethodGoatbuilder {
			if _, done, total := s.rows(&p, ""); done < total {
				if row.Chip == "ok" {
					row.SetupNote = fmt.Sprintf("Being set up again: step %d of %d", min(done+1, total), total)
				} else {
					row.Chip, row.StateText, row.Problems = "", fmt.Sprintf("In setup: step %d of %d", min(done+1, total), total), nil
					v.Setting++
					v.Links = append(v.Links, row)
					continue
				}
			}
		}
		switch row.Chip {
		case "ok":
			v.Live++
		default:
			v.Attention++
		}
		v.Links = append(v.Links, row)
	}
	// Peerings still being set up in this app, not yet admitted on the core.
	for _, p := range list {
		if seen[p.Them] {
			continue
		}
		_, done, total := s.rows(&p, "")
		state := fmt.Sprintf("In setup: step %d of %d", min(done+1, total), total)
		if p.Method != store.MethodGoatbuilder {
			state = "Not finished (earlier method)"
		}
		v.Setting++
		v.Links = append(v.Links, linkRow{Them: p.Them, Name: p.Name, Chip: "", StateText: state, SetupLink: "/setup?n=" + p.Them})
	}
	return v
}

func (s *server) linkRow(l runner.LinkStatus, records map[string]store.Peering) linkRow {
	row := linkRow{Them: l.Them, Admitted: true, EdgeRouter: orDash(l.EdgeRouter), Republisher: orDash(l.Republisher), Expires: l.Expires}
	row.Tunnel = l.Iface
	if l.ListenPort != "" {
		row.Tunnel += " · edge port udp/" + l.ListenPort
	}
	row.Link = "not on the interface yet"
	if l.Address != "" {
		row.Link = l.Address + " (ours) · zenoh tcp/7448"
	}
	// Who dials whom. A partner that dials us may come in through the
	// forwarder, so the tunnel's peer address is the carrier, not them: the
	// public address they dial is the one to show.
	if l.PeerEndpoint != "" {
		row.Dials = "their end is at " + l.PeerEndpoint
	} else {
		row.Dials = "their end hasn't been seen yet"
	}
	if p, ok := records[l.Them]; ok {
		row.Name, row.SetupLink = p.Name, "/setup?n="+l.Them
		if g1 := p.Runs["g1"]; p.WeListen {
			row.Dials = "they dial us"
			if g1 != nil && g1.Outputs["endpoint"] != "" {
				row.Dials += " at " + g1.Outputs["endpoint"]
			}
			if l.HandshakeAge == nil {
				row.Dials += "; not connected yet"
			}
		} else if l.PeerEndpoint != "" {
			row.Dials = "we dial them at " + l.PeerEndpoint
		} else {
			row.Dials = "we dial them; their address isn't set yet"
		}
	} else if c, ok := country3(l.Them); ok {
		row.Name = c.Name
	} else {
		row.Name = strings.ToUpper(l.Them)
	}
	severity := 0 // 0 green, 1 amber, 2 red
	raise := func(n int, why string) {
		if n > severity {
			severity = n
		}
		row.Problems = append(row.Problems, why)
	}
	switch {
	case l.HandshakeAge == nil:
		row.Handshake = "never"
		raise(2, "The tunnel has never completed a handshake.")
	default:
		age := time.Duration(*l.HandshakeAge) * time.Second
		row.Handshake = elapsed(age) + " ago"
		if age > 10*time.Minute {
			raise(2, "No tunnel handshake for "+elapsed(age)+": the link is down.")
		} else if age > 5*time.Minute {
			raise(1, "The last tunnel handshake is "+elapsed(age)+" old.")
		}
	}
	row.Traffic = fmt.Sprintf("%s in · %s out", bytesHuman(l.RX), bytesHuman(l.TX))
	if !strings.HasPrefix(l.EdgeRouter, "Up") {
		raise(2, "The edge router goat-zenoh-edge-"+l.Them+" isn't running.")
	}
	if !strings.HasPrefix(l.Republisher, "Up") {
		raise(1, "The republisher isn't running: nothing of ours reaches them.")
	}
	if t, err := time.Parse("2006-01-02", l.Expires); err == nil {
		row.DaysLeft = int(time.Until(t).Hours() / 24)
		if row.DaysLeft < 0 {
			raise(2, "The agreement has expired.")
		} else if row.DaysLeft < 14 {
			raise(1, fmt.Sprintf("The agreement ends in %d days: renew it.", row.DaysLeft))
		}
	}
	row.Chip, row.StateText = []string{"ok", "warn", "err"}[severity], []string{"Federated", "Needs attention", "Down"}[severity]
	if s.cfg.FlashlightURL != "" {
		base := strings.TrimRight(s.cfg.FlashlightURL, "/")
		row.FlashFrom = base + "/?key=" + url.QueryEscape("from/"+l.Them+"/**") + "&since=15m"
		if s.cfg.Us != "" {
			row.FlashOurs = base + "/?key=" + url.QueryEscape("from/"+s.cfg.Us+"/**") + "&since=15m"
		}
	}
	return row
}

func (s *server) sendView(them, name string, plan runner.ReleasePlan, found []runner.Topic, busy string) *sendView {
	v := &sendView{Them: them, Name: name, Applying: busy == them+"/"+runner.SendPhase}
	v.Busy = busy != "" && !v.Applying
	on := plan.Send[them]
	for _, t := range plan.Topics {
		v.Topics = append(v.Topics, topicBox{ID: t.ID, Name: t.Name, Detail: t.Detail, On: slices.Contains(on, t.ID)})
		if slices.Contains(on, t.ID) {
			if v.Summary != "" {
				v.Summary += ", "
			}
			v.Summary += t.Name
		}
	}
	for _, t := range found {
		v.Found = append(v.Found, topicBox{ID: t.ID, Name: t.Name, Detail: t.Detail})
	}
	v.NoFile = len(plan.Topics) == 0
	if v.Summary == "" {
		v.Summary = "nothing"
	}
	if res, ok := s.run.LastSend(them); ok {
		if res.Status == store.StatusFailed {
			v.Failed = res.Note
		} else {
			v.Done = "Changed " + ago(time.Now(), res.At) + " by " + res.By
		}
	}
	v.Open = v.Applying || v.Failed != ""
	return v
}

func (s *server) acceptView(them, name string, plan runner.ReleasePlan, inbound []string, busy string) *acceptView {
	v := &acceptView{Them: them, Name: name, Slot: runner.PseudoSlot(them), Applying: busy == them+"/"+runner.AcceptPhase}
	v.Busy = busy != "" && !v.Applying
	on := plan.Accept[them]
	items := slices.Clone(on)
	for _, it := range runner.InboundTopics(s.cfg.Us, them, inbound) {
		if !slices.Contains(items, it) {
			items = append(items, it)
		}
	}
	slices.Sort(items)
	for _, it := range items {
		set, app, _ := strings.Cut(it, "/")
		b := topicBox{ID: it, Name: app, Detail: "their " + set + " · arrives as " + v.Slot[:8] + "…/" + app + "/…", On: slices.Contains(on, it)}
		v.Topics = append(v.Topics, b)
		if b.On {
			if v.Summary != "" {
				v.Summary += ", "
			}
			v.Summary += app
		}
	}
	if v.Summary == "" {
		v.Summary = "nothing"
	}
	if res, ok := s.run.LastAccept(them); ok {
		if res.Status == store.StatusFailed {
			v.Failed = res.Note
		} else {
			v.Done = "Changed " + ago(time.Now(), res.At) + " by " + res.By
		}
	}
	v.Open = v.Applying || v.Failed != ""
	return v
}

// handleAccept sets which of a partner's topics we copy into its pseudo-slot.
func (s *server) handleAccept(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Bad form.", http.StatusBadRequest)
		return
	}
	them := r.PostFormValue("n")
	name := strings.ToUpper(them)
	if p, ok := s.st.Get(them); ok {
		name = p.Name
	} else if c, ok := country3(them); ok {
		name = c.Name
	}
	admitted := false
	for _, l := range s.run.Status().Links {
		admitted = admitted || l.Them == them
	}
	var err error
	if !admitted {
		err = errors.New("that partner isn't admitted on our core")
	} else {
		err = s.run.StartAccept(them, name, r.PostForm["topic"], viewer(r))
	}
	q := url.Values{}
	if err != nil {
		q.Set("error", err.Error())
	} else {
		s.log.Info("accept change started", "them", them, "topics", r.PostForm["topic"], "by", viewer(r))
	}
	to := "/"
	if len(q) > 0 {
		to += "?" + q.Encode()
	}
	http.Redirect(w, r, to+"#link-"+them, http.StatusSeeOther)
}

func (s *server) handleSend(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Bad form.", http.StatusBadRequest)
		return
	}
	them := r.PostFormValue("n")
	name := strings.ToUpper(them)
	if p, ok := s.st.Get(them); ok {
		name = p.Name
	} else if c, ok := country3(them); ok {
		name = c.Name
	}
	// Only partners the core admits: the box isn't shown for any other.
	admitted := false
	for _, l := range s.run.Status().Links {
		admitted = admitted || l.Them == them
	}
	var err error
	if !admitted {
		err = errors.New("that partner isn't admitted on our core")
	} else {
		err = s.run.StartSend(them, name, r.PostForm["topic"], viewer(r))
	}
	q := url.Values{}
	if err != nil {
		q.Set("error", err.Error())
	} else {
		s.log.Info("release change started", "them", them, "topics", r.PostForm["topic"], "by", viewer(r))
	}
	to := "/"
	if len(q) > 0 {
		to += "?" + q.Encode()
	}
	http.Redirect(w, r, to+"#link-"+them, http.StatusSeeOther)
}

func bytesHuman(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

func orDash(s string) string {
	if s == "" {
		return "not running"
	}
	return s
}

// handleState is what the page polls while a phase runs.
func (s *server) handleState(w http.ResponseWriter, r *http.Request) {
	p, ok := s.st.Get(r.URL.Query().Get("n"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	type phaseState struct {
		ID       string        `json:"id"`
		Status   string        `json:"status"`
		Log      string        `json:"log,omitempty"`
		Progress *progressView `json:"progress,omitempty"`
	}
	out := struct {
		Busy   string       `json:"busy"`
		Phases []phaseState `json:"phases"`
	}{Busy: s.run.Busy()}
	for _, ph := range runner.Phases {
		st := phaseState{ID: ph.ID}
		if run := p.Runs[ph.ID]; run != nil {
			st.Status = run.Status
			if run.Status == store.StatusRunning {
				st.Log = s.run.Tail(p.Them, ph.ID, 48<<10)
				st.Progress = s.progressOf(p.Them, ph.ID)
			}
		}
		out.Phases = append(out.Phases, st)
	}
	writeJSON(w, out)
}

func (s *server) handleLog(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if !store.ValidSovereign(q.Get("n")) {
		http.NotFound(w, r)
		return
	}
	if _, ph := runner.Lookup(q.Get("phase")); ph == nil && q.Get("phase") != runner.SendPhase && q.Get("phase") != runner.AcceptPhase && q.Get("phase") != runner.BackoutPhase {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(s.run.LogPath(q.Get("n"), q.Get("phase")))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, "", time.Time{}, f)
}

func (s *server) handleCreate(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Bad form.", http.StatusBadRequest)
		return
	}
	them := strings.ToLower(strings.TrimSpace(r.PostFormValue("them")))
	name := strings.TrimSpace(r.PostFormValue("name"))
	if len(name) > 80 {
		name = name[:80]
	}
	if name == "" {
		name = strings.ToUpper(them)
	}
	if err := s.st.Create(them, name, r.PostFormValue("listen") != "them", store.MethodGoatbuilder); err != nil {
		back(w, r, "", err)
		return
	}
	if r.PostFormValue("spire") == "on" {
		_ = s.st.SetSpire(them, true)
	}
	s.log.Info("peering started", "them", them, "by", viewer(r))
	back(w, r, them, nil)
}

func (s *server) handleRun(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Bad form.", http.StatusBadRequest)
		return
	}
	them, phase := r.PostFormValue("n"), r.PostFormValue("phase")
	err := s.run.Start(them, phase, viewer(r))
	if err == nil {
		s.log.Info("phase started", "them", them, "phase", phase, "by", viewer(r))
	}
	if wantsJSON(r) {
		if err != nil {
			w.WriteHeader(http.StatusConflict)
			writeJSON(w, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, map[string]string{"ok": "started"})
		return
	}
	back(w, r, them, err)
}

func (s *server) handleRecord(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Bad form.", http.StatusBadRequest)
		return
	}
	them, phase := r.PostFormValue("n"), r.PostFormValue("phase")
	values := map[string]string{}
	for k := range r.PostForm {
		values[k] = r.PostFormValue(k)
	}
	err := s.run.Record(them, phase, values)
	if err == nil {
		s.log.Info("phase recorded", "them", them, "phase", phase, "by", viewer(r))
	}
	back(w, r, them, err)
}

func (s *server) handleListen(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Bad form.", http.StatusBadRequest)
		return
	}
	them := r.PostFormValue("n")
	if s.run.Busy() != "" {
		back(w, r, them, errors.New("wait for the running phase to finish"))
		return
	}
	weListen := r.PostFormValue("listen") != "them"
	err := s.st.SetListener(them, weListen)
	if err == nil {
		s.log.Info("listener changed", "them", them, "we_listen", weListen, "by", viewer(r))
	}
	back(w, r, them, err)
}

// handleRename changes the name a peering is shown by. Display only: the id
// (them) names it in the config and on the directory, and never changes.
func (s *server) handleRename(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Bad form.", http.StatusBadRequest)
		return
	}
	them := r.PostFormValue("n")
	name := strings.TrimSpace(r.PostFormValue("name"))
	if len(name) > 80 {
		name = name[:80]
	}
	if name == "" {
		back(w, r, them, errors.New("the name can't be empty"))
		return
	}
	var old string
	err := s.st.Update(them, func(p *store.Peering) error {
		old, p.Name = p.Name, name
		return nil
	})
	if err == nil {
		s.log.Info("peering renamed", "them", them, "from", old, "to", name, "by", viewer(r))
	}
	back(w, r, them, err)
}

// handleRestart moves a peering set up with the earlier method onto
// goatbuilder: its recorded steps are cleared and the guided steps begin from
// the top. Nothing on a host changes.
func (s *server) handleRestart(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Bad form.", http.StatusBadRequest)
		return
	}
	them := r.PostFormValue("n")
	if s.run.Busy() != "" {
		back(w, r, them, errors.New("wait for the running step to finish"))
		return
	}
	err := s.st.Update(them, func(p *store.Peering) error {
		p.Method, p.Runs = store.MethodGoatbuilder, nil
		return nil
	})
	if err == nil {
		s.log.Info("peering restarted with goatbuilder", "them", them, "by", viewer(r))
	}
	back(w, r, them, err)
}

// handleSpire turns SPIRE federation on or off for a peering.
func (s *server) handleSpire(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Bad form.", http.StatusBadRequest)
		return
	}
	them := r.PostFormValue("n")
	if s.run.Busy() != "" {
		back(w, r, them, errors.New("wait for the running step to finish"))
		return
	}
	on := r.PostFormValue("spire") == "on"
	err := s.st.SetSpire(them, on)
	if err == nil {
		s.log.Info("spire federation changed", "them", them, "on", on, "by", viewer(r))
	}
	back(w, r, them, err)
}

// handleBackout surveys (dry) or backs out one goatbuilder peering. The real
// one needs the partner's code typed, as goatbuilder asks at a terminal.
func (s *server) handleBackout(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Bad form.", http.StatusBadRequest)
		return
	}
	them := r.PostFormValue("n")
	dry := r.PostFormValue("dry") == "1"
	p, ok := s.st.Get(them)
	if !ok {
		back(w, r, "", errors.New("no such peering"))
		return
	}
	if !dry && r.PostFormValue("confirm") != them {
		back(w, r, them, fmt.Errorf("type %s to back it out", them))
		return
	}
	err := s.run.StartBackout(them, p.Name, dry, viewer(r))
	if err == nil {
		s.log.Info("backout started", "them", them, "dry", dry, "by", viewer(r))
	}
	back(w, r, them, err)
}

func (s *server) handleDelete(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Bad form.", http.StatusBadRequest)
		return
	}
	them := r.PostFormValue("n")
	if r.PostFormValue("confirm") != them {
		back(w, r, them, fmt.Errorf("type %s to confirm", them))
		return
	}
	if s.run.Busy() != "" {
		back(w, r, them, errors.New("wait for the running phase to finish"))
		return
	}
	if err := s.st.Delete(them); err != nil {
		back(w, r, them, err)
		return
	}
	s.log.Info("peering record deleted", "them", them, "by", viewer(r))
	back(w, r, "", nil)
}

// ----- Helpers ------------------------------------------------------------

func back(w http.ResponseWriter, r *http.Request, them string, err error) {
	q := url.Values{}
	if them != "" {
		q.Set("n", them)
	}
	if err != nil {
		q.Set("error", err.Error())
	}
	to := "/setup"
	if len(q) > 0 {
		to += "?" + q.Encode()
	}
	if ph := r.PostFormValue("phase"); ph != "" && err == nil {
		to += "#" + ph
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// outputLabel names the values scripts show on the page.
func outputLabel(k string) string {
	switch k {
	case "our_key", "their_key":
		return "Verifying key"
	case "our_ca", "their_ca":
		return "CA fingerprint"
	case "digest":
		return "Agreement digest (confirm it's the same on both sides)"
	case "expires":
		return "Agreement ends"
	case "link":
		return "Link"
	case "endpoint":
		return "Our endpoint"
	case "directory":
		return "Directory"
	case "directory_entry":
		return "Their entry on the directory"
	case "their_new_package":
		return "Their new package's digest (compare it with them on the call)"
	case "what_changed":
		return "What changed in their package"
	case "tunnel":
		return "The tunnel on our edge"
	}
	s := strings.ReplaceAll(k, "_", " ")
	return strings.ToUpper(s[:1]) + s[1:]
}

// country3 finds a peering code's country: the code itself, else its first
// three letters, so a second peering with the same nation (est2) keeps the flag.
func country3(them string) (country, bool) {
	if c, ok := countries[them]; ok {
		return c, true
	}
	if len(them) > 3 {
		c, ok := countries[them[:3]]
		return c, ok
	}
	return country{}, false
}

func sortedKeys(m map[string]string) []string {
	order := []string{"our_key", "our_ca", "their_key", "their_ca", "digest", "expires"}
	var out []string
	for _, k := range order {
		if _, ok := m[k]; ok {
			out = append(out, k)
		}
	}
	var rest []string
	for k := range m {
		if !slices.Contains(order, k) {
			rest = append(rest, k)
		}
	}
	slices.Sort(rest)
	return append(out, rest...)
}

func ago(now, t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return t.Local().Format("2 Jan 2006")
}

func wantsJSON(r *http.Request) bool {
	return strings.Contains(r.Header.Get("Accept"), "application/json")
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

func (s *server) render(w http.ResponseWriter, name string, data any) {
	var buf bytes.Buffer
	if err := s.tmpl.ExecuteTemplate(&buf, name, data); err != nil {
		s.log.Error("render", "template", name, "error", err)
		http.Error(w, "Could not render the page.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(buf.Bytes())
}
