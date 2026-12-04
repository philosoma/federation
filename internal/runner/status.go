package runner

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"
)

// LinkStatus is one admitted peering as status.sh measured it.
type LinkStatus struct {
	Them         string `json:"them"`
	Iface        string `json:"iface"`
	Digest       string `json:"digest"`
	Expires      string `json:"expires"`
	HandshakeAge *int   `json:"handshake_age"`
	RX           int64  `json:"rx"`
	TX           int64  `json:"tx"`
	ListenPort   string `json:"listen_port"`   // our edge's WireGuard port
	PeerEndpoint string `json:"peer_endpoint"` // where their end was last seen
	Address      string `json:"address"`       // our end of the link, with its prefix
	EdgeRouter   string `json:"edge_router"`
	Republisher  string `json:"republisher"`
	// LastSeen: when the tunnel last completed a handshake, as this app saw
	// it. WireGuard forgets it when the edge restarts; this doesn't.
	LastSeen time.Time `json:"-"`
}

// StatusSnapshot is the latest measurement of every link.
type StatusSnapshot struct {
	Checked time.Time
	Links   []LinkStatus
	Errors  []string
	// Published: the key expressions the core router has publishers for
	// (<slot>/<app>/...), for "What we send". Nil when it couldn't be read.
	Published []string
}

type statusCache struct {
	mu   sync.Mutex
	snap StatusSnapshot
}

// Status returns the latest link measurement.
func (r *Runner) Status() StatusSnapshot {
	r.status.mu.Lock()
	defer r.status.mu.Unlock()
	return r.status.snap
}

// WatchStatus measures the links now and then every interval until ctx ends.
// It's read-only and may run beside a phase.
func (r *Runner) WatchStatus(ctx context.Context, interval time.Duration) {
	for {
		r.measure(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}

func (r *Runner) measure(ctx context.Context) {
	r.measureMu.Lock()
	defer r.measureMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "bash", filepath.Join(r.root, "scripts", "status.sh"))
	cmd.Env = append(append([]string{}, r.env...), "FED_STATE="+r.root, "FED_US="+r.us)
	out, err := cmd.Output()
	var raw struct {
		Checked   int64        `json:"checked"`
		Links     []LinkStatus `json:"links"`
		Errors    []string     `json:"errors"`
		Published []string     `json:"published"`
	}
	snap := StatusSnapshot{Checked: time.Now()}
	if err != nil {
		snap.Errors = []string{"status check failed: " + err.Error()}
	} else if err := json.Unmarshal(out, &raw); err != nil {
		snap.Errors = []string{"status check printed something unreadable"}
	} else {
		snap.Links, snap.Errors, snap.Published = raw.Links, raw.Errors, raw.Published
	}
	r.rememberHandshakes(snap.Links, snap.Checked)
	r.status.mu.Lock()
	// A failed check keeps the last links, so the page doesn't go blank.
	if snap.Links == nil {
		snap.Links = r.status.snap.Links
	}
	if snap.Published == nil {
		snap.Published = r.status.snap.Published
	}
	r.status.snap = snap
	r.status.mu.Unlock()
	if err != nil {
		r.log.Warn("link status", "error", err)
	}
}

// rememberHandshakes keeps each link's last handshake time in
// <root>/handshakes.json and fills LastSeen from it, so a link that is down
// after the edge restarted shows when it was last up rather than "never".
func (r *Runner) rememberHandshakes(links []LinkStatus, now time.Time) {
	f := filepath.Join(r.root, "handshakes.json")
	seen := map[string]time.Time{}
	if b, err := os.ReadFile(f); err == nil {
		_ = json.Unmarshal(b, &seen)
	}
	changed := false
	for i := range links {
		l := &links[i]
		if l.HandshakeAge != nil {
			t := now.Add(-time.Duration(*l.HandshakeAge) * time.Second).Truncate(time.Second)
			if t.After(seen[l.Them]) {
				seen[l.Them], changed = t, true
			}
		}
		l.LastSeen = seen[l.Them]
	}
	if changed {
		if b, err := json.Marshal(seen); err == nil {
			tmp := f + ".tmp"
			if os.WriteFile(tmp, b, 0o600) == nil {
				_ = os.Rename(tmp, f)
			}
		}
	}
}
