// Package gctune is an application-level GC controller (week 4).
//
// Once per GC cycle it reads runtime/metrics, summarizes the cycles since its
// last decision, asks a Policy for new settings, and applies them with
// debug.SetGCPercent and debug.SetMemoryLimit. It does not replace the pacer:
// the runtime still decides when each cycle starts; the controller only moves
// the targets (GOGC and the memory limit).
//
// The per-cycle hook is a finalizer that re-arms itself, the technique used by
// Uber's GOGCTuner. The finalizer only signals a channel; metric reads, the
// policy, and the actuators run on the controller's own goroutine, so a slow
// decision does not hold up other finalizers.
package gctune

import (
	"encoding/csv"
	"errors"
	"io"
	"math"
	"runtime"
	"runtime/debug"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// Off disables proportional GC (GOGC=off).
const Off = -1

// NoLimit is the memory limit when none is set.
const NoLimit = math.MaxInt64

// Settings are the two knobs the controller drives.
type Settings struct {
	GOGC  int   // percent, or Off
	Limit int64 // bytes, or NoLimit
}

// Obs is what a Policy sees at a decision. Rates and fractions cover the
// window since the previous decision; the CPU metrics only advance at the end
// of a GC cycle, so that window always ends at a cycle boundary.
type Obs struct {
	Elapsed   time.Duration // since Start
	Cycles    uint64        // GC cycles completed in total
	NewCycles uint64        // cycles since the previous decision
	Window    time.Duration // wall time since the previous decision

	HeapLive, HeapGoal, MemTotal uint64 // bytes, at the decision

	// GCDemand is GC CPU minus idle-priority marking, as a share of non-idle
	// CPU minus idle marking: the GC cost the program pays (as in gcserve).
	GCDemand float64
	// Assist is mark assist CPU as a share of non-idle CPU.
	Assist float64
	// P99Ms is the latest value of Options.P99, or NaN without one.
	P99Ms float64

	Current Settings
}

// A Policy maps an observation to the settings to use until the next decision.
// Decide is called from a single goroutine.
type Policy interface {
	Decide(Obs) Settings
}

// PolicyFunc adapts a function to Policy.
type PolicyFunc func(Obs) Settings

func (f PolicyFunc) Decide(o Obs) Settings { return f(o) }

// Static always returns s. Run through the controller it behaves like the
// fixed configuration s, which isolates the controller's own overhead (RQ3).
func Static(s Settings) Policy {
	return PolicyFunc(func(Obs) Settings { return s })
}

// Options configure a Controller.
type Options struct {
	Policy Policy
	// P99, if set, returns the application's latest p99 latency in ms.
	P99 func() float64
	// MinInterval is the minimum time between decisions; cycles in between
	// are folded into the next window. 0 decides after every cycle.
	MinInterval time.Duration
	// Log, if set, receives one CSV row per decision.
	Log io.Writer
}

// Stats describe the controller's own activity, for the overhead analysis.
type Stats struct {
	Hooks     uint64 // finalizer wake-ups
	Decisions uint64 // policy calls
	Changes   uint64 // decisions that changed a setting
	// Busy is wall time from wake-up to the end of the decision (metric read,
	// policy, actuators, log); it includes any time the goroutine is preempted.
	Busy    time.Duration
	MaxBusy time.Duration // longest single wake-up
}

// Controller runs a Policy once per GC cycle. Create it with Start.
type Controller struct {
	opt   Options
	start time.Time
	wake  chan struct{}
	quit  chan struct{}
	done  chan struct{}
	stop  atomic.Bool
	once  sync.Once

	rd    *reader
	prev  sample
	prevT time.Time
	log   *csv.Writer
	stats Stats
	err   error
}

// sentinel is the object whose finalizer fires once per GC cycle. It holds a
// pointer, so it is never placed in a tiny-allocator block (finalizers on tiny
// objects can be delayed indefinitely).
type sentinel struct{ c *Controller }

func onGC(s *sentinel) {
	if s.c.stop.Load() {
		return
	}
	select {
	case s.c.wake <- struct{}{}:
	default: // a wake-up is already pending; the next window covers both cycles
	}
	runtime.SetFinalizer(s, onGC) // re-arm for the next cycle
}

// Start begins controlling the GC. Settings are left as the policy last set
// them when the controller stops.
func Start(opt Options) (*Controller, error) {
	if opt.Policy == nil {
		return nil, errors.New("gctune: no policy")
	}
	c := &Controller{
		opt:   opt,
		start: time.Now(),
		wake:  make(chan struct{}, 1),
		quit:  make(chan struct{}),
		done:  make(chan struct{}),
		rd:    newReader(),
	}
	c.prev, c.prevT = c.rd.read(), c.start
	if opt.Log != nil {
		c.log = csv.NewWriter(opt.Log)
		c.log.Write(logHeader)
	}
	runtime.SetFinalizer(&sentinel{c}, onGC)
	go c.loop()
	return c, nil
}

// Stop ends the controller, flushes the log, and returns its statistics.
// It is safe to call more than once.
func (c *Controller) Stop() (Stats, error) {
	c.once.Do(func() {
		c.stop.Store(true)
		close(c.quit)
		<-c.done
		if c.log != nil {
			c.log.Flush()
			if err := c.log.Error(); err != nil && c.err == nil {
				c.err = err
			}
		}
	})
	return c.stats, c.err
}

func (c *Controller) loop() {
	defer close(c.done)
	for {
		select {
		case <-c.quit:
			return
		case <-c.wake:
		}
		t0 := time.Now()
		c.stats.Hooks++
		c.step(t0)
		d := time.Since(t0)
		c.stats.Busy += d
		c.stats.MaxBusy = max(c.stats.MaxBusy, d)
	}
}

func (c *Controller) step(now time.Time) {
	if now.Sub(c.prevT) < c.opt.MinInterval {
		return
	}
	cur := c.rd.read()
	o := observe(c.prev, cur)
	o.Elapsed, o.Window = now.Sub(c.start), now.Sub(c.prevT)
	o.P99Ms = math.NaN()
	if c.opt.P99 != nil {
		o.P99Ms = c.opt.P99()
	}
	next := c.opt.Policy.Decide(o)
	c.stats.Decisions++
	if apply(o.Current, next) {
		c.stats.Changes++
	}
	if c.log != nil {
		c.log.Write(logRow(o, next))
	}
	c.prev, c.prevT = cur, now
}

// apply sets the knobs that differ from cur and reports whether any did.
// Note that switching GOGC to Off waits for an in-progress mark phase to end.
func apply(cur, next Settings) bool {
	changed := false
	if next.GOGC != cur.GOGC {
		debug.SetGCPercent(next.GOGC)
		changed = true
	}
	if next.Limit != cur.Limit {
		debug.SetMemoryLimit(next.Limit)
		changed = true
	}
	return changed
}

var logHeader = []string{
	"t_sec", "gc_cycles", "new_cycles", "window_ms",
	"heap_live_mib", "heap_goal_mib", "mem_total_mib",
	"gc_demand_frac", "assist_busy_frac", "p99_ms",
	"gogc", "memlimit_mib", "next_gogc", "next_memlimit_mib",
}

func logRow(o Obs, next Settings) []string {
	return []string{
		ff(o.Elapsed.Seconds(), 3), strconv.FormatUint(o.Cycles, 10), strconv.FormatUint(o.NewCycles, 10),
		ff(float64(o.Window.Microseconds())/1000, 2),
		ff(float64(o.HeapLive)/mib, 2), ff(float64(o.HeapGoal)/mib, 2), ff(float64(o.MemTotal)/mib, 2),
		ff(o.GCDemand, 4), ff(o.Assist, 4), ff(o.P99Ms, 3),
		GOGCString(o.Current.GOGC), LimitString(o.Current.Limit),
		GOGCString(next.GOGC), LimitString(next.Limit),
	}
}

const mib = 1 << 20

func ff(v float64, prec int) string {
	if math.IsNaN(v) {
		return ""
	}
	return strconv.FormatFloat(v, 'f', prec, 64)
}

// GOGCString formats a GOGC value as gcserve's CSV does ("off" or a number).
func GOGCString(g int) string {
	if g < 0 {
		return "off"
	}
	return strconv.Itoa(g)
}

// LimitString formats a memory limit in MiB, or "inf" for NoLimit.
func LimitString(l int64) string {
	if l == NoLimit {
		return "inf"
	}
	return ff(float64(l)/mib, 1)
}
