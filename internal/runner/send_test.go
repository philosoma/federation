package runner

import (
	"slices"
	"testing"
)

func TestFoundTopics(t *testing.T) {
	plan := ReleasePlan{Topics: []Topic{{ID: "turret", Src: []string{"916c2360e395caf408e06e5f97aefc00/turret/cots"}}}}
	pub := []string{
		"916c2360e395caf408e06e5f97aefc00/turret/cots",        // in the release file
		"916c2360e395caf408e06e5f97aefc00/turret/cots/v1",     // under its prefix
		"916c2360e395caf408e06e5f97aefc00/turret/sensor/x",    // same app, not covered
		"42de35081efa74875485af2640c7c1d4/tarsier/alpha-fob/contacts/v1",
		"42de35081efa74875485af2640c7c1d4/tarsier/alpha-fob/tracks/v1",
		"180a16da45bd22650b0aabdeb492ead5/tarsier/bravo-fob/contacts/v1",
		"release/REL-ALL/can/turret/cots", // ours to partners: never offered
		"from/gbr/REL-ALL/x",
		"notaslot/app/x",
	}
	got := FoundTopics(plan, pub)
	var ids []string
	for _, f := range got {
		ids = append(ids, f.ID)
	}
	want := []string{"found-turret-916c2360", "found-tarsier-42de3508", "found-tarsier-180a16da"}
	if !slices.Equal(ids, want) {
		t.Fatalf("ids %v, want %v", ids, want)
	}
	if !slices.Equal(got[0].Src, []string{"916c2360e395caf408e06e5f97aefc00/turret/sensor/x"}) {
		t.Fatalf("turret src %v: only the uncovered key", got[0].Src)
	}
	if len(got[1].Src) != 2 || got[1].Detail != "alpha-fob/contacts/v1, alpha-fob/tracks/v1 · slot 42de3508" {
		t.Fatalf("tarsier: %+v", got[1])
	}
}
