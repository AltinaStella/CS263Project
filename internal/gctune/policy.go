package gctune

import "math"

// BudgetPolicy is policy v1 ("budget + back-off"). Normally it runs with
// GOGC=off and the memory limit at Budget, which behaves like the fixed
// GOGC=off + GOMEMLIMIT configuration. When it sees pressure it raises the
// limit by Step, up to Ceiling, giving up memory before the runtime reaches
// its 50% GC CPU cap and the request queue builds up. After RelaxAfter calm
// decisions in a row it lowers the limit by Step/2 toward Budget.
//
// Pressure is any of:
//   - total memory above the limit (the runtime has already given up on the
//     limit, i.e. GC is at its CPU cap),
//   - assist share at or above AssistHigh,
//   - p99 above P99Target (if set).
//
// A decision is calm when there is no pressure, assists are below AssistLow,
// and p99 is below half the target. The gap between the pressure and calm
// thresholds is the hysteresis against oscillation.
//
// The zero value is not usable; set at least Budget and Ceiling.
type BudgetPolicy struct {
	Budget, Ceiling int64   // bytes
	Step            int64   // bytes; default Budget/10
	AssistHigh      float64 // default 0.25
	AssistLow       float64 // default 0.15
	P99Target       float64 // ms; 0 disables the latency signal
	RelaxAfter      int     // default 20

	calm int
}

// Initial returns the settings to apply before the first decision.
func (p *BudgetPolicy) Initial() Settings { return Settings{GOGC: Off, Limit: p.Budget} }

// Pressure reports which pressure signals are present in o, as a bit set
// (1 = over limit, 2 = assists, 4 = p99), for logging and tests.
func (p *BudgetPolicy) Pressure(o Obs) int {
	sig := 0
	if o.Current.Limit != NoLimit && o.MemTotal > uint64(o.Current.Limit) {
		sig |= 1
	}
	if o.Assist >= p.assistHigh() {
		sig |= 2
	}
	if p.P99Target > 0 && !math.IsNaN(o.P99Ms) && o.P99Ms > p.P99Target {
		sig |= 4
	}
	return sig
}

func (p *BudgetPolicy) Decide(o Obs) Settings {
	limit := o.Current.Limit
	if limit == NoLimit || limit < p.Budget {
		limit = p.Budget
	}
	step := p.Step
	if step <= 0 {
		step = p.Budget / 10
	}
	relax := p.RelaxAfter
	if relax <= 0 {
		relax = 20
	}
	low := p.AssistLow
	if low <= 0 {
		low = 0.15
	}

	switch {
	case p.Pressure(o) != 0:
		p.calm = 0
		limit = min(limit+step, p.Ceiling)
	case o.NewCycles == 0:
		// No cycle ended, so the CPU signals are stale; do not count it as calm.
	case o.Assist < low && (p.P99Target <= 0 || math.IsNaN(o.P99Ms) || o.P99Ms < p.P99Target/2):
		p.calm++
		if p.calm >= relax && limit > p.Budget {
			limit = max(limit-step/2, p.Budget)
			p.calm = 0
		}
	default:
		p.calm = 0 // between the thresholds: hold
	}
	return Settings{GOGC: Off, Limit: limit}
}

func (p *BudgetPolicy) assistHigh() float64 {
	if p.AssistHigh <= 0 {
		return 0.25
	}
	return p.AssistHigh
}
