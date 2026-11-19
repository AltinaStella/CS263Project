package gctune

import (
	"math"
	"testing"
)

const testMiB = 1 << 20

func newTestPolicy() *BudgetPolicy {
	return &BudgetPolicy{Budget: 200 * testMiB, Ceiling: 300 * testMiB, P99Target: 30, RelaxAfter: 3}
}

func obs(limitMiB int64, memMiB uint64, assist, p99 float64) Obs {
	return Obs{NewCycles: 1, MemTotal: memMiB * testMiB, Assist: assist, P99Ms: p99,
		Current: Settings{GOGC: Off, Limit: limitMiB * testMiB}}
}

func TestBudgetPolicyInitial(t *testing.T) {
	p := newTestPolicy()
	if s := p.Initial(); s != (Settings{GOGC: Off, Limit: 200 * testMiB}) {
		t.Errorf("Initial = %+v", s)
	}
	// Starting from no limit, the first calm decision sets the budget.
	o := obs(0, 100, 0, 1)
	o.Current.Limit = NoLimit
	if s := p.Decide(o); s.Limit != 200*testMiB || s.GOGC != Off {
		t.Errorf("from no limit: %+v", s)
	}
}

func TestBudgetPolicyPressure(t *testing.T) {
	for _, c := range []struct {
		name string
		o    Obs
		sig  int
	}{
		{"calm", obs(200, 180, 0.05, 5), 0},
		{"over limit", obs(200, 210, 0.05, 5), 1},
		{"assists", obs(200, 180, 0.30, 5), 2},
		{"p99", obs(200, 180, 0.05, 50), 4},
		{"p99 unknown", obs(200, 180, 0.05, math.NaN()), 0},
		{"all", obs(200, 250, 0.40, 100), 7},
	} {
		if got := newTestPolicy().Pressure(c.o); got != c.sig {
			t.Errorf("%s: Pressure = %d, want %d", c.name, got, c.sig)
		}
	}
}

func TestBudgetPolicyBackOffAndRelax(t *testing.T) {
	p := newTestPolicy()
	limit := int64(200)
	decide := func(o Obs) int64 {
		s := p.Decide(o)
		if s.GOGC != Off {
			t.Fatalf("GOGC = %d", s.GOGC)
		}
		limit = s.Limit / testMiB
		return limit
	}
	// Pressure raises the limit by Budget/10 per decision, capped at Ceiling.
	for _, want := range []int64{220, 240, 260, 280, 300, 300} {
		if got := decide(obs(limit, 150, 0.30, 5)); got != want {
			t.Fatalf("back-off: limit %d, want %d", got, want)
		}
	}
	// Between thresholds (assists 0.20): hold, and reset the calm count.
	decide(obs(limit, 150, 0.05, 5))
	decide(obs(limit, 150, 0.05, 5))
	if got := decide(obs(limit, 150, 0.20, 5)); got != 300 {
		t.Fatalf("hold: limit %d", got)
	}
	// Three calm decisions lower it by Step/2 = 10 MiB.
	for i, want := range []int64{300, 300, 290, 290, 290, 280} {
		if got := decide(obs(limit, 150, 0.05, 5)); got != want {
			t.Fatalf("relax step %d: limit %d, want %d", i, got, want)
		}
	}
	// A window with no completed cycle does not count as calm.
	o := obs(limit, 150, 0, 5)
	o.NewCycles = 0
	for range 5 {
		if got := decide(o); got != 280 {
			t.Fatalf("no-cycle window changed limit to %d", got)
		}
	}
	// Relaxing never goes below the budget.
	for range 100 {
		decide(obs(limit, 150, 0.05, 5))
	}
	if limit != 200 {
		t.Fatalf("relaxed to %d, want budget 200", limit)
	}
	// p99 between target/2 and target is not calm.
	for range 10 {
		decide(obs(limit, 150, 0.05, 20))
	}
	if limit != 200 || p.calm != 0 {
		t.Fatalf("p99 hold: limit %d calm %d", limit, p.calm)
	}
}
