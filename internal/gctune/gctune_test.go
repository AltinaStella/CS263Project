package gctune

import (
	"bytes"
	"encoding/csv"
	"math"
	"runtime"
	"runtime/debug"
	"testing"
	"time"
)

func TestObserve(t *testing.T) {
	prev := sample{cycles: 10, cpuTotal: 4, cpuIdle: 1, cpuGC: 1, cpuAssist: 0.1, cpuIdleMark: 0.5,
		gogc: 100, limit: math.MaxInt64}
	// Window: 2 s non-idle CPU, 1 s GC of which 0.4 s idle marking, 0.2 s assists.
	cur := sample{cycles: 13, heapLive: 100 << 20, heapGoal: 200 << 20, memTotal: 250 << 20,
		cpuTotal: 7, cpuIdle: 2, cpuGC: 2, cpuAssist: 0.3, cpuIdleMark: 0.9,
		gogc: uint64(math.MaxUint64), limit: 300 << 20} // GOGC=off as the runtime reports it
	o := observe(prev, cur)
	if o.NewCycles != 3 || o.Cycles != 13 || o.HeapLive != 100<<20 {
		t.Errorf("cycles/heap: %+v", o)
	}
	if want := 0.6 / 1.6; math.Abs(o.GCDemand-want) > 1e-9 {
		t.Errorf("GCDemand = %v, want %v", o.GCDemand, want)
	}
	if want := 0.1; math.Abs(o.Assist-want) > 1e-9 {
		t.Errorf("Assist = %v, want %v", o.Assist, want)
	}
	if o.Current != (Settings{GOGC: Off, Limit: 300 << 20}) {
		t.Errorf("Current = %+v", o.Current)
	}
	if s := prev.settings(); s != (Settings{GOGC: 100, Limit: NoLimit}) {
		t.Errorf("prev settings = %+v", s)
	}
	// No CPU advanced (no cycle ended): fractions are 0, not NaN.
	if o := observe(cur, cur); o.GCDemand != 0 || o.Assist != 0 || o.NewCycles != 0 {
		t.Errorf("empty window: %+v", o)
	}
}

func TestFormat(t *testing.T) {
	for _, c := range []struct{ got, want string }{
		{GOGCString(Off), "off"}, {GOGCString(200), "200"},
		{LimitString(NoLimit), "inf"}, {LimitString(240 << 20), "240.0"},
	} {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
}

var sink [][]byte

// churn allocates enough garbage to run many GC cycles at a small heap goal.
func churn(n int) {
	for i := range n {
		sink = append(sink, make([]byte, 64<<10))
		if i%64 == 63 {
			sink = sink[:0]
		}
	}
}

func TestController(t *testing.T) {
	oldGOGC := debug.SetGCPercent(100)
	oldLimit := debug.SetMemoryLimit(NoLimit)
	t.Cleanup(func() { debug.SetGCPercent(oldGOGC); debug.SetMemoryLimit(oldLimit) })

	want := Settings{GOGC: 50, Limit: 512 << 20}
	var log bytes.Buffer
	var seen []Obs
	c, err := Start(Options{
		Policy: PolicyFunc(func(o Obs) Settings { seen = append(seen, o); return want }),
		P99:    func() float64 { return 1.5 },
		Log:    &log,
	})
	if err != nil {
		t.Fatal(err)
	}
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	before := ms.NumGC
	churn(20000) // about 1.3 GiB of garbage
	time.Sleep(50 * time.Millisecond)
	st, err := c.Stop()
	if err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&ms)
	cycles := uint64(ms.NumGC - before)
	t.Logf("cycles %d, %+v", cycles, st)

	// The finalizer is queued after each cycle; wake-ups that arrive while one
	// is pending are merged, so hooks <= cycles but should not be far below.
	if cycles < 20 || st.Hooks < cycles/2 || st.Hooks > cycles+1 {
		t.Errorf("hooks %d for %d cycles", st.Hooks, cycles)
	}
	if st.Decisions != st.Hooks || st.Changes != 1 {
		t.Errorf("decisions %d, changes %d", st.Decisions, st.Changes)
	}
	if g := debug.SetGCPercent(50); g != 50 {
		t.Errorf("GOGC after controller = %d, want 50", g)
	}
	if l := debug.SetMemoryLimit(-1); l != want.Limit {
		t.Errorf("limit after controller = %d", l)
	}
	if len(seen) == 0 || seen[0].P99Ms != 1.5 || seen[len(seen)-1].Current != want {
		t.Errorf("observations: first %+v", seen[:min(1, len(seen))])
	}
	rows, err := csv.NewReader(&log).ReadAll()
	if err != nil || len(rows) != int(st.Decisions)+1 || len(rows[0]) != len(logHeader) {
		t.Errorf("log: %d rows, err %v", len(rows), err)
	}

	// After Stop, further cycles do not wake the controller.
	runtime.GC()
	runtime.GC()
	time.Sleep(20 * time.Millisecond)
	if st2, _ := c.Stop(); st2.Hooks != st.Hooks {
		t.Errorf("hooks after Stop: %d -> %d", st.Hooks, st2.Hooks)
	}
}

func TestMinInterval(t *testing.T) {
	c, err := Start(Options{Policy: PolicyFunc(func(o Obs) Settings { return o.Current }),
		MinInterval: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	churn(5000)
	time.Sleep(20 * time.Millisecond)
	st, _ := c.Stop()
	if st.Hooks == 0 || st.Decisions != 0 {
		t.Errorf("hooks %d, decisions %d", st.Hooks, st.Decisions)
	}
}

func TestNoPolicy(t *testing.T) {
	if _, err := Start(Options{}); err == nil {
		t.Error("Start without a policy succeeded")
	}
}
