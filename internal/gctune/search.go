package gctune

import (
	"math"
	"time"
)

// SearchPolicy is policy v2 ("budget + back-off + floor"). It fixes two
// problems seen with BudgetPolicy (v1) in the week 4 pilot:
//
//   - Under a tight budget the assist share sits near v1's 0.25 threshold all
//     the time, and one window's share swings by 0.2 or more, so v1 saw
//     pressure on almost every decision. v2 smooths assists (EWMA, weight 0.2
//     per decision) and counts them only at AssistHigh (default 0.35). It
//     relies mainly on p99 and on memory exceeding the limit by more than
//     5%, which happens when the runtime hits its 50% GC CPU cap (a small
//     overshoot is normal, since the limit is soft).
//   - v1 needed assists below 0.15 to call a decision calm, which never
//     happens at these loads, so it never stepped back down. v2's calm test
//     is only "no pressure and p99 well below the target".
//
// To keep relaxing from re-entering a limit that already caused trouble, v2
// keeps a floor: when a pressure episode (consecutive pressure decisions)
// starts at limit L, the floor becomes L+Step. Relaxing never goes below the
// floor, so the limit settles one step above the highest level that failed,
// rather than at the ceiling. Starting the floor at the episode's first limit,
// not its last, undoes the overshoot caused by p99 lagging behind the queue.
//
// The application's p99 is sampled less often than GC cycles end, so the
// same high value is seen by several decisions in a row. After a raise caused
// by p99, the p99 signal is ignored for P99Hold (default 500 ms, gcserve's
// sampling interval) so one stale value does not push the limit to the
// ceiling. A decision is calm when there is no pressure and p99 is below
// 0.75 x P99Target.
//
// The zero value is not usable; set at least Budget and Ceiling.
type SearchPolicy struct {
	Budget, Ceiling int64         // bytes
	Step            int64         // bytes; default Budget/10
	AssistHigh      float64       // default 0.35
	P99Target       float64       // ms; 0 disables the latency signal
	RelaxAfter      int           // default 20
	P99Hold         time.Duration // default 500 ms

	calm      int
	floor     int64
	inEpisode bool
	assist    float64       // EWMA of Obs.Assist over windows with a completed cycle
	p99Until  time.Duration // ignore p99 before this Obs.Elapsed
}

// Initial returns the settings to apply before the first decision.
func (p *SearchPolicy) Initial() Settings { return Settings{GOGC: Off, Limit: p.Budget} }

// Floor returns the current lower bound for relaxing.
func (p *SearchPolicy) Floor() int64 { return max(p.floor, p.Budget) }

// Pressure reports which pressure signals are present in o, as a bit set
// (1 = over limit, 2 = assists, 4 = p99). The assist signal uses the smoothed
// share as of the last Decide, so it does not depend on o.Assist.
func (p *SearchPolicy) Pressure(o Obs) int {
	sig := 0
	if o.Current.Limit != NoLimit && float64(o.MemTotal) > 1.05*float64(o.Current.Limit) {
		sig |= 1
	}
	high := p.AssistHigh
	if high <= 0 {
		high = 0.35
	}
	if p.assist >= high {
		sig |= 2
	}
	if p.P99Target > 0 && !math.IsNaN(o.P99Ms) && o.P99Ms > p.P99Target && o.Elapsed >= p.p99Until {
		sig |= 4
	}
	return sig
}

func (p *SearchPolicy) Decide(o Obs) Settings {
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
	if o.NewCycles > 0 {
		p.assist += 0.2 * (o.Assist - p.assist)
	}

	hold := p.P99Hold
	if hold <= 0 {
		hold = 500 * time.Millisecond
	}

	switch sig := p.Pressure(o); {
	case sig != 0:
		if sig&4 != 0 {
			p.p99Until = o.Elapsed + hold
		}
		if !p.inEpisode {
			p.floor = min(limit+step, p.Ceiling)
			p.inEpisode = true
		}
		p.calm = 0
		limit = min(limit+step, p.Ceiling)
	case o.NewCycles == 0:
		// No cycle ended, so the CPU signals are stale; neither calm nor pressure.
	case p.P99Target > 0 && o.P99Ms > p.P99Target:
		// p99 is high but held back (P99Hold): the episode is not over yet.
		p.calm = 0
	default:
		p.inEpisode = false
		if p.P99Target > 0 && !math.IsNaN(o.P99Ms) && o.P99Ms >= 0.75*p.P99Target {
			p.calm = 0 // between the thresholds: hold
			break
		}
		p.calm++
		if p.calm >= relax && limit > p.Floor() {
			limit = max(limit-step/2, p.Floor())
			p.calm = 0
		}
	}
	return Settings{GOGC: Off, Limit: limit}
}
