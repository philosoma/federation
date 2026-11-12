package server

import (
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/philosoma/federation/internal/runner"
	"github.com/philosoma/federation/internal/store"
)

func newSummaryTest(t *testing.T, keysDir string) (*store.Store, func(auth string) (int, string)) {
	t.Helper()
	dir := t.TempDir()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	st, err := store.Open(filepath.Join(dir, "federation.json"))
	if err != nil {
		t.Fatal(err)
	}
	rn, err := runner.NewWithScripts(st, dir, "gbr", nil, log, fstest.MapFS{"scripts/x.sh": &fstest.MapFile{Data: []byte("true")}})
	if err != nil {
		t.Fatal(err)
	}
	h, err := New(Config{SiteName: "x", RequiredGroups: []string{"PLATFORM-ADMIN"}, SummaryKeysDir: keysDir}, st, rn, "t", log)
	if err != nil {
		t.Fatal(err)
	}
	return st, func(auth string) (int, string) {
		hdr := map[string]string{}
		if auth != "" {
			hdr["Authorization"] = auth
		}
		w := do(h, "GET", "/api/summary", nil, hdr)
		return w.Code, w.Body.String()
	}
}

func TestSummaryNeedsAServiceKey(t *testing.T) {
	keys := t.TempDir()
	if err := os.WriteFile(filepath.Join(keys, "signpost.key"), []byte("signpost:s3cret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	st, get := newSummaryTest(t, keys)
	if err := st.Create("lva", "Latvia", false, store.MethodGoatbuilder); err != nil {
		t.Fatal(err)
	}
	for _, auth := range []string{"", "Bearer wrong", "s3cret", "Bearer ", "Bearer signpost:s3cret"} {
		if code, _ := get(auth); code != 401 {
			t.Errorf("%q: %d, want 401", auth, code)
		}
	}
	code, body := get("Bearer s3cret")
	if code != 200 {
		t.Fatalf("good key: %d %s", code, body)
	}
	var s Summary
	if err := json.Unmarshal([]byte(body), &s); err != nil {
		t.Fatal(err)
	}
	if s.Setting != 1 || len(s.Links) != 1 || s.Links[0].Them != "lva" || s.Links[0].Name != "Latvia" || s.Links[0].State != "setup" {
		t.Fatalf("summary = %+v", s)
	}
	if !strings.HasPrefix(s.Links[0].Detail, "In setup") {
		t.Fatalf("detail = %q", s.Links[0].Detail)
	}
	// Removing the key file shuts the door without a restart.
	os.Remove(filepath.Join(keys, "signpost.key"))
	if code, _ := get("Bearer s3cret"); code != 401 {
		t.Fatalf("after removal: %d", code)
	}
}

func TestSummaryOffWithoutAKeyStore(t *testing.T) {
	_, get := newSummaryTest(t, "")
	if code, _ := get("Bearer anything"); code != 401 {
		t.Fatalf("no store: %d", code)
	}
}

func TestSummaryEmptyIsAList(t *testing.T) {
	keys := t.TempDir()
	os.WriteFile(filepath.Join(keys, "a.key"), []byte("a:k\n"), 0o600)
	_, get := newSummaryTest(t, keys)
	if _, body := get("Bearer k"); !strings.Contains(body, `"links":[]`) {
		t.Fatalf("body = %s", body)
	}
}
