package gctune

import (
	"math"
	"testing"
	"time"
)

func newTestSearch() *SearchPolicy {
	return &SearchPolicy{Budget: 200 * testMiB, Ceiling: 300 * testMiB, P99Target: 30, RelaxAfter: 3}
}

func TestSearchPolicyPressure(t *testing.T) {
	for _, c := range []struct {
		name string
		o    Obs
		sig  int
	}{
		{"calm", obs(200, 180, 0.30, 5), 0}, // 0.30 assists are pressure for v1, not v2
		{"slightly over limit", obs(200, 205, 0.05, 5), 0},
		{"over limit", obs(200, 220, 0.05, 5), 1},
		{"assists", obs(200, 180, 0.40, 5), 2},
		{"p99", obs(200, 180, 0.05, 50), 4},
		{"p99 unknown", obs(200, 180, 0.05, math.NaN()), 0},
	} {
		p := newTestSearch()
		p.assist = c.o.Assist // as if the share had been steady
		if got := p.Pressure(c.o); got != c.sig {
			t.Errorf("%s: Pressure = %d, want %d", c.name, got, c.sig)
		}
	}
}

func TestSearchPolicyFloor(t *testing.T) {
	p := newTestSearch()
	limit := int64(200)
	decide := func(o Obs) int64 {
		s := p.Decide(o)
		if s.GOGC != Off {
			t.Fatalf("GOGC = %d", s.GOGC)
		}
		limit = s.Limit / testMiB
		return limit
	}
	// A pressure episode starting at 200 sets the floor to 220. The same high
	// p99 seen again within P99Hold (500 ms) is ignored; after it, it counts.
	var now time.Duration
	at := func(o Obs) Obs { o.Elapsed = now; now += 100 * time.Millisecond; return o }
	for i, want := range []int64{220, 220, 220, 220, 220, 240, 240} {
		if got := decide(at(obs(limit, 150, 0.05, 50))); got != want {
			t.Fatalf("back-off step %d: limit %d, want %d", i, got, want)
		}
	}
	// Memory over the limit is not held back; the episode continues.
	if got := decide(at(obs(limit, 260, 0.05, 50))); got != 260 {
		t.Fatalf("over limit during hold: %d", got)
	}
	if f := p.Floor() / testMiB; f != 220 {
		t.Fatalf("floor %d, want 220", f)
	}
	// Calm with assists that v1 would call pressure: relax every 3 decisions
	// by 10 MiB, down to the floor and no further.
	for range 30 {
		decide(obs(limit, 150, 0.30, 5))
	}
	if limit != 220 {
		t.Fatalf("relaxed to %d, want floor 220", limit)
	}
	// p99 between 0.75 x target and target holds.
	for range 10 {
		if got := decide(obs(limit, 150, 0.05, 25)); got != 220 {
			t.Fatalf("hold: limit %d", got)
		}
	}
	// One window of high assists is smoothed away; a sustained level is not.
	if got := decide(obs(limit, 150, 0.9, 5)); got != 220 {
		t.Fatalf("assist spike raised the limit to %d", got)
	}
	for range 10 {
		decide(obs(limit, 150, 0.05, 5))
	}
	// A new episode at 220 raises the floor to 240.
	decide(obs(limit, 240, 0.05, 5))
	if f := p.Floor() / testMiB; f != 240 || limit != 240 {
		t.Fatalf("second episode: floor %d limit %d", f, limit)
	}
	// Floor and limit never exceed the ceiling.
	for range 20 {
		decide(obs(limit, 400, 0.5, 100))
	}
	if limit != 300 || p.Floor()/testMiB != 240 {
		t.Fatalf("ceiling: limit %d floor %d", limit, p.Floor()/testMiB)
	}
	// A window without a completed cycle neither ends the episode nor counts as calm.
	o := obs(limit, 150, 0, 5)
	o.NewCycles = 0
	decide(o)
	if !p.inEpisode || p.calm != 0 || limit != 300 {
		t.Fatalf("no-cycle window: episode %v calm %d limit %d", p.inEpisode, p.calm, limit)
	}
}
