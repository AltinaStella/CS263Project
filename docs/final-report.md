# Evaluating Adaptive Garbage Collection Tuning in Go: Memory, Throughput, and Tail Latency

CS 263 final project report - Yi Lin, Fall 2026

Code: <https://github.com/AltinaStella/CS263Project>. Reproduction steps:
[REPRODUCE.md](../REPRODUCE.md). Weekly notes with more detail:
[week 1](week1-progress.md), [week 2](week2-progress.md), [week 3](week3-progress.md),
[week 4](week4-progress.md).

## 1. Problem

Go's garbage collector has two knobs. `GOGC` sets how much the heap may grow
between collections relative to the live heap (default 100, i.e. 2x the live
heap), and `GOMEMLIMIT` (Go 1.19+) is a soft cap on total runtime memory. Both are
set once, at start-up. A service, however, sees changing load and a changing live
heap, and the right setting depends on both: a high `GOGC` buys lower latency
with memory, a tight limit saves memory but makes the GC run more often and
steal CPU from requests.

Industry has built feedback controllers around these knobs (Uber's GOGCTuner,
Twitch's memory ballast, see [background.md](background.md) section 6), but
their reports give few numbers on tail latency, and they predate `GOMEMLIMIT`.
This project asks:

- **RQ1.** How do fixed `GOGC` / `GOMEMLIMIT` settings trade memory against
  throughput and p99 latency, across load levels and workload shapes?
- **RQ2.** Can a lightweight controller that reads `runtime/metrics` and adjusts
  the knobs at run time improve on fixed settings under a memory budget?
- **RQ3.** What does such a controller cost?

## 2. Background in brief

The Go GC is a concurrent, non-moving mark-sweep collector. The pacer starts a
cycle so that marking finishes when the heap reaches its goal; if the program
allocates faster than marking proceeds, allocating goroutines are made to help
("mark assists"), which shows up directly as request latency. Dedicated mark
workers take 25% of the Ps (GOMAXPROCS) during a cycle. Under `GOMEMLIMIT` the
heap goal shrinks toward the limit, and GC CPU is capped at about 50% so that a
too-small limit cannot cause a complete death spiral (proposal 48409). More
detail: [background.md](background.md).

## 3. What I built

| Component | Path | Purpose |
|---|---|---|
| `gcprobe` | `cmd/gcprobe` | Week 1 allocation probe: fixed allocation rate and object lifetime, samples `runtime/metrics` |
| `gcserve` | `cmd/gcserve` | In-process request-serving workload (below) |
| `gctune` | `internal/gctune` | The GC controller: per-cycle hook, metrics window, policies v1 and v2 |
| Matrix runner | `scripts/run_matrix.py` | Runs workloads x configs x reps in shuffled order with shared seeds, `--resume` |
| Analysis | `scripts/aggregate.py`, `analyze_baseline.py`, `analyze_controller.py` | Medians with order-statistic CIs, tables, figures |

**Workload (`gcserve`).** An open-loop Poisson generator sends requests to a
pool of worker goroutines over a bounded queue. Each request builds a
pointer-rich tree (short-lived garbage) and reads and updates a long-lived cache
whose size (`-cache` MiB) sets the live heap. Open loop matters: a closed-loop
client slows down when the server slows down and hides tail latency
(coordinated omission). Latency is measured from the scheduled arrival time, so
it includes queueing and "dispatch lag" (the time the generator itself waits to
run). Phases (`-phases`) change rate and cache size over time. Each run writes a
per-interval CSV and a JSON summary: p50/p99/p99.9, throughput, drops, peak and
mean memory, and GC CPU split into demand, assist and idle mark.

**Controller (`gctune`).** A finalizer on a sentinel object re-arms itself every
time it runs, so the controller is woken once per GC cycle (the same trick as
GOGCTuner). It reads `runtime/metrics` for the window since its last decision
(live heap, heap goal, total memory, GC CPU and assist share, number of cycles)
plus the application's latest p99, calls a policy, and applies only the knobs
that changed via `debug.SetMemoryLimit` / `debug.SetGCPercent`. Decisions are at
least 100 ms apart. Every decision is logged to a CSV.

Both policies start at `GOGC = off` with the limit at the budget, and raise the
limit by budget/10 under pressure, up to a hard ceiling (default 1.5x the
budget):

- **v1 (budget + back-off)**: pressure = memory over the limit, window assist
  share >= 0.25, or p99 > 30 ms. After 20 calm decisions it lowers the limit
  again, down to the budget.
- **v2 (back-off with a floor)**: smooths the assist share (EWMA, threshold
  0.35), ignores p99 for 500 ms after a p99-driven raise (gcserve only updates
  p99 that often), and never relaxes below the limit where the last pressure
  episode began. v1 raced to its ceiling and stayed there; v2 was written to find
  the lowest limit that holds.

## 4. Method

Windows 11, Intel i9-14900HX (32 logical CPUs, AC power), Go 1.27.3,
`GOMAXPROCS=4`. Runs last 20 s; the first 5 s are left out. Each config is run 6
times; order is shuffled within each repetition and all configs in a repetition
share the same random seed. I report medians; with n = 6, [min, max] is a 96.9%
confidence interval for the median. The timer floor on this machine is about
0.4 ms, so differences under 1 ms are noise.

Five workloads (`experiments/final.json`): steady-low / med / high at 10k, 30k
and 50k req/s (saturation is about 65k req/s), bursty (4 s at 10k, 1 s at 50k,
repeated) and phase (10 s at 10k req/s with a 64 MiB cache, then 15 s at 40k
with 256 MiB). Memory budgets are multiples (1.2x, 1.5x) of each workload's peak
live heap, measured in week 3 (139, 160, 194, 178 and 342 MiB).

Sections 5 and 6 use the final matrix (`results/final/`, run on 12/4 at commit
`75a733a`, 240/240 runs OK). The drift check passed: steady-high `off-lim1.5`
p99 was 12.4 ms (week 3: 15.8 ms), so the machine was, if anything, a little
faster than in week 3. The week 3 baseline (`results/week3-baseline/`) adds
GOGC 50/200 and GOGC = 100 under a 1.2x limit.

## 5. RQ1: fixed settings

Median p99 (ms) / peak runtime memory (MiB), final run:

| Config | steady-low | steady-med | steady-high | bursty | phase |
|---|---|---|---|---|---|
| default (GOGC 100) | 7.2 / 285 | 11.6 / 287 | 12.2 / 325 | 10.7 / 301 | 15.7 / 619 |
| gogc400 | 1.0 / 692 | 7.5 / 715 | 9.9 / 778 | 7.1 / 727 | 11.0 / 1479 |
| lim1.5 (GOGC 100) | 10.1 / 204 | 12.4 / 235 | 12.4 / 285 | 10.8 / 260 | 16.6 / 491 |
| off-lim1.5 | 10.1 / 206 | 12.5 / 237 | 12.4 / 287 | 10.8 / 260 | 16.6 / 497 |
| off-lim1.2 | 10.8 / 168 | 14.5 / 214 | 17.1 / 265 | 13.4 / 216 | 20.9 / 432 |

![p99 vs. memory, week 3](../results/week3-baseline/rq1_tradeoff.png)

- **Without a budget, memory buys latency.** GOGC = 400 has the lowest p99 on
  every workload, at 4-5x the live heap. The gain is largest at low load
  (steady-low 7.2 -> 1.0 ms) and small near saturation (12.2 -> 9.9 ms).
- **With a budget, use `GOMEMLIMIT`.** A fixed GOGC cannot hold a memory budget
  across loads, while `lim1.5` / `off-lim1.5` stay within 1.5x everywhere with
  p99 close to the default. `off-lim1.5` also adapts across phases on its own: in
  the low phase of the phase workload it fills the budget and gets
  GOGC-400-like latency (week 3: 0.9 ms low-phase p99).
- **The tail is mostly GC stealing CPU, not GC pausing.** Stop-the-world pauses
  are well under 1 ms. A `runtime/trace` of steady-high showed that the load
  generator waits for a P while mark workers run: p99 wait 13.7 ms during
  marking vs. 0.25 ms outside it ([experiment-design.md](experiment-design.md),
  "Dispatch lag and the GC mark phase"). Under tight budgets, mark assists
  add to this (assist share 1-5% at 1.5x, 19-25% at 1.2x).
- **1.2x is the edge.** GC demand reaches 56-59% of busy CPU, i.e. the runtime's
  ~50% GC CPU cap (proposal 48409), and memory overshoots the limit (steady-high
  265 vs. 233 MiB). In week 3 this collapsed: the queue filled, about 20k
  requests per run were dropped and p99 reached 2.6 s at steady-high. On 12/4 the
  median survived (17 ms), but individual runs did not (next section).

## 6. RQ2 and RQ3: the controller

Controller configs start at a 1.2x or 1.5x budget and may raise the limit to
1.5x the budget.

Median p99 (ms) / mean memory (MiB) over the measured period:

| Config | steady-low | steady-med | steady-high | bursty | phase |
|---|---|---|---|---|---|
| off-lim1.2 (fixed) | 10.8 / 168 | 14.5 / 202 | 17.1 / 244 | 13.4 / 216 | 20.9 / 407 |
| **v1-1.2** | 10.7 / 173 | 12.3 / 247 | 12.4 / 302 | 10.6 / 254 | 16.9 / 444 |
| **v2-1.2** | 10.6 / 167 | 13.3 / 205 | 14.4 / 248 | 13.4 / 216 | 17.4 / 426 |
| off-lim1.5 (fixed) | 10.1 / 206 | 12.5 / 237 | 12.4 / 287 | 10.8 / 260 | 16.6 / 495 |
| **v2-1.5** | 10.1 / 202 | 12.2 / 235 | 12.5 / 287 | 10.6 / 260 | 16.6 / 490 |

Worst p99 of the 6 runs (ms):

| Config | steady-low | steady-med | steady-high | bursty | phase |
|---|---|---|---|---|---|
| off-lim1.2 (fixed) | 12.2 | 64.0 | **1310.7** | 77.8 | 66.6 |
| v1-1.2 | 12.2 | 14.3 | 14.5 | 10.9 | 21.5 |
| v2-1.2 | 14.0 | 16.1 | 15.0 | 14.6 | 18.4 |
| off-lim1.5 (fixed) | 10.2 | 20.7 | 15.5 | 12.3 | 19.5 |
| v2-1.5 | 11.5 | 12.4 | 19.7 | 11.3 | 16.6 |

![Median and worst-run p99](../results/final/p99_worst.png)

No run of any config dropped requests on 12/4.

- **A fixed 1.2x limit is fragile; the controllers are not.** `off-lim1.2`
  usually works on 12/4, but 4 of 5 workloads had a run with p99 of 64 ms to
  1.3 s, when the GC hit its CPU cap and the queue built up. Starting from the
  same budget, the worst run of v1 or v2 on any workload was 21.5 ms.
- **v2 gets most of the latency back for little memory.** At steady-high, v2-1.2
  uses about the same memory as the fixed 1.2x limit (mean 248 vs. 244 MiB),
  improves the median p99 from 17.1 to 14.4 ms and the worst run from 1311 to
  15 ms. Compared with the fixed 1.5x limit, it uses 14% less memory for about
  2 ms more p99. It changed the limit only 0-2 times per run.
- **v1 is the same as fixing the limit higher.** It raises the limit to its
  ceiling early and stays there; its p99 matches `off-lim1.5` while using more
  memory.
- **With an adequate budget, v2 stays out of the way.** v2-1.5 made no changes
  and is within noise of `off-lim1.5` (worst-run 19.7 vs. 15.5 ms at
  steady-high is within the spread of the fixed config's other workloads).
- **The controller does not beat a well-chosen fixed setting.** If an operator
  knows the right limit (1.5x here), a fixed limit is as good. The controller's
  value is robustness when the budget is set too tight, or when the right value
  is not known in advance.
- **RQ3: the cost is negligible.** 90-170 decisions per 20 s run, 11-34 us of
  wall time per decision, 1-6 ms per run in total (well under 0.1% of one CPU).
  The finalizer hook allocates one small object per GC cycle.

![Controller timeline](../results/final/ctrl_timeline.png)

(Rep 1 of each config: the limit the controller set, total memory, and interval p99.)

### Reproducibility across days

The 1.2x comparison was run on four occasions. Steady-high, median p99 (worst
of 6 runs), ms:

| Run | off-lim1.2 | v1-1.2 | v2-1.2 | off-lim1.5 |
|---|---|---|---|---|
| Week 3 baseline (11/12) | 2621 (3015) | - | - | 15.8 (20.2) |
| Week 4 controller (11/23) | 2605 (2884) | 15.0 (25.9) | 18.7 (23.6) | 15.5 (39.9) |
| Earlier final run (11/23, slower machine state) | 2933 (3015) | 14.3 (21.0) | 39.2 (49.2) | 26.8 (39.4) |
| Final run (12/4) | 17.1 (1311) | 12.4 (14.5) | 14.4 (15.0) | 12.4 (15.5) |

Absolute numbers moved by up to 2x between days, and so did how often the fixed
1.2x limit collapsed (6 of 6 steady-high runs in week 3, 1 of 6 on 12/4). The
main result did not change: on every day, the fixed 1.2x limit had by far the
worst tail and the controllers avoided its collapse. How well v2 does is less
stable: on the slower day its steady-high p99 was 39 ms (bursty 39 ms, worst run
83 ms), better than the fixed 1.2x limit's seconds but clearly worse than
fixed 1.5x. v1, which simply goes to its higher ceiling, was steady on all days.
The 11/23 full run is not committed (it was replaced by the 12/4 rerun); its
numbers are quoted here only for this comparison.

## Conclusion

For a Go service with a memory budget, `GOGC = off` plus `GOMEMLIMIT` at a
sensible level is already a strong adaptive configuration, and a controller does
not improve on it. When the limit is too tight, the runtime's own protection
(the 50% GC CPU cap) prevents a death spiral but not a latency collapse under
open-loop load. A small controller that reads `runtime/metrics` once per GC
cycle and raises the limit when assists, memory or p99 show pressure turns that
collapse into a bounded cost (on 12/4, worst p99 under 22 ms in all 60
controller runs at 1.2x; up to 83 ms on a slower day, against seconds for the
fixed limit), for 0-60 MiB of extra memory and negligible overhead.

## 7. Limitations

- One machine and one OS; absolute numbers move with machine state (the 11/19
  pilot ran about 2x slower than the same configs on 11/23, cause unknown).
  Every matrix therefore includes `off-lim1.5` as a drift check against week 3.
- Requests are tiny (`-work 1`), so GC is a larger share of CPU than in typical
  services; GC effects are magnified.
- The controller's signals are late: p99 arrives every 500 ms, and memory only
  exceeds the limit once the runtime is already at the GC CPU cap. v2 therefore
  always pays a short latency spike before it reacts.
- Policy thresholds were tuned on single steady-high runs; no sensitivity study.
- 20 s runs; long-running behaviour (e.g. whether v2's floor should decay) is
  untested.

## 8. Related work

- **Uber GOGCTuner** (2021): a finalizer-driven loop that sets `GOGC` from a
  target memory fraction of the container. The hook design here follows it;
  this project adds tail-latency measurement and works with `GOMEMLIMIT`.
- **Twitch memory ballast** (2019): a large unused allocation that raises the
  heap goal; made unnecessary by `GOMEMLIMIT` + `GOGC=off`, which is one of the
  baselines here.
- **Go proposal 48409 (soft memory limit)**: defines `GOMEMLIMIT` and the 50% GC
  CPU cap that this project observes at 1.2x budgets.

Full list: [background.md](background.md) and [reading-log.md](reading-log.md).

## 9. Reproducing

See [REPRODUCE.md](../REPRODUCE.md): build and test take about a minute, the
quick demo (`experiments/quick.json`, 4 runs) about two minutes, and the full
matrix (`experiments/final.json`, 240 runs) about 100 minutes.
