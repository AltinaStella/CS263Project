package gctune

import (
	"math"
	"runtime/metrics"
)

// sample is one read of the metrics the controller uses. Byte counts and
// settings stay integers (the "no limit" value does not survive a float64
// round trip); CPU times are cumulative seconds.
type sample struct {
	cycles, heapLive, heapGoal, memTotal uint64
	gogc, limit                          uint64
	cpuTotal, cpuIdle, cpuGC             float64
	cpuAssist, cpuIdleMark               float64
}

var metricNames = []string{
	"/gc/cycles/total:gc-cycles",
	"/gc/heap/live:bytes",
	"/gc/heap/goal:bytes",
	"/memory/classes/total:bytes",
	"/gc/gogc:percent",
	"/gc/gomemlimit:bytes",
	"/cpu/classes/total:cpu-seconds",
	"/cpu/classes/idle:cpu-seconds",
	"/cpu/classes/gc/total:cpu-seconds",
	"/cpu/classes/gc/mark/assist:cpu-seconds",
	"/cpu/classes/gc/mark/idle:cpu-seconds",
}

type reader struct{ s []metrics.Sample }

func newReader() *reader {
	r := &reader{s: make([]metrics.Sample, len(metricNames))}
	for i, n := range metricNames {
		r.s[i].Name = n
	}
	return r
}

func (r *reader) read() sample {
	metrics.Read(r.s)
	u := func(i int) uint64 {
		if r.s[i].Value.Kind() == metrics.KindUint64 {
			return r.s[i].Value.Uint64()
		}
		return 0
	}
	fl := func(i int) float64 {
		if r.s[i].Value.Kind() == metrics.KindFloat64 {
			return r.s[i].Value.Float64()
		}
		return 0
	}
	return sample{
		cycles: u(0), heapLive: u(1), heapGoal: u(2), memTotal: u(3),
		gogc: u(4), limit: u(5),
		cpuTotal: fl(6), cpuIdle: fl(7), cpuGC: fl(8), cpuAssist: fl(9), cpuIdleMark: fl(10),
	}
}

// settings decodes the configured knobs. With GOGC=off the runtime reports
// the int32 -1 converted to uint64.
func (s sample) settings() Settings {
	g := Off
	if s.gogc <= math.MaxInt32 {
		g = int(s.gogc)
	}
	l := int64(NoLimit)
	if s.limit <= math.MaxInt64 {
		l = int64(s.limit)
	}
	return Settings{GOGC: g, Limit: l}
}

// observe builds the policy input for the window from prev to cur (all fields
// except Elapsed, Window and P99Ms).
func observe(prev, cur sample) Obs {
	busy := (cur.cpuTotal - cur.cpuIdle) - (prev.cpuTotal - prev.cpuIdle)
	idleMark := cur.cpuIdleMark - prev.cpuIdleMark
	return Obs{
		Cycles:    cur.cycles,
		NewCycles: cur.cycles - prev.cycles,
		HeapLive:  cur.heapLive,
		HeapGoal:  cur.heapGoal,
		MemTotal:  cur.memTotal,
		GCDemand:  frac(cur.cpuGC-prev.cpuGC-idleMark, busy-idleMark),
		Assist:    frac(cur.cpuAssist-prev.cpuAssist, busy),
		Current:   cur.settings(),
	}
}

func frac(num, den float64) float64 {
	if den <= 0 {
		return 0
	}
	return num / den
}
