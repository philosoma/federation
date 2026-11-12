package server

import (
	"bufio"
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Summary is what another app, such as Signpost, may read about the peerings:
// counts and one line per link. No logs, outputs, keys or addresses.
type Summary struct {
	Checked   time.Time     `json:"checked,omitzero"`
	Errors    int           `json:"errors"`
	Live      int           `json:"live"`
	Attention int           `json:"attention"`
	Setting   int           `json:"setting"`
	Links     []SummaryLink `json:"links"`
}

// SummaryLink is one peering. State is "live", "attention" or "setup".
type SummaryLink struct {
	Them   string `json:"them"`
	Name   string `json:"name"`
	State  string `json:"state"`
	Detail string `json:"detail"`
}

// handleSummary answers GET /api/summary for a caller holding a service key.
// It sits outside the login door: the caller is another container, not a person.
func (s *server) handleSummary(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.summaryKeyOK(r.Header.Get("Authorization")) {
		http.Error(w, "A service key is required.", http.StatusUnauthorized)
		return
	}
	v := s.buildStatus(s.st.List(), s.run.Busy())
	out := Summary{Errors: len(v.Errors), Live: v.Live, Attention: v.Attention, Setting: v.Setting, Links: []SummaryLink{}}
	if snap := s.run.Status(); !snap.Checked.IsZero() {
		out.Checked = snap.Checked.UTC()
	}
	for _, l := range v.Links {
		state := "attention"
		switch {
		case l.Chip == "ok":
			state = "live"
		case l.Chip == "":
			state = "setup"
		}
		out.Links = append(out.Links, SummaryLink{Them: l.Them, Name: l.Name, State: state, Detail: l.StateText})
	}
	writeJSON(w, out)
}

// summaryKeyOK checks a "Bearer <key>" header against the key store: files
// named *.key in SummaryKeysDir, each holding "id:key" lines. The store is read
// on every call, so a new or removed key needs no restart. No store, no access.
func (s *server) summaryKeyOK(header string) bool {
	given, ok := strings.CutPrefix(header, "Bearer ")
	given = strings.TrimSpace(given)
	if !ok || given == "" || s.cfg.SummaryKeysDir == "" {
		return false
	}
	files, err := filepath.Glob(filepath.Join(s.cfg.SummaryKeysDir, "*.key"))
	if err != nil {
		return false
	}
	want := sha256.Sum256([]byte(given))
	match := 0
	for _, f := range files {
		fh, err := os.Open(f)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(fh)
		for sc.Scan() {
			_, key, ok := strings.Cut(strings.TrimSpace(sc.Text()), ":")
			if !ok || key == "" {
				continue
			}
			have := sha256.Sum256([]byte(key))
			match |= subtle.ConstantTimeCompare(want[:], have[:])
		}
		fh.Close()
	}
	return match == 1
}
