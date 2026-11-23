# Week 4 Progress - Adaptive Controller

Code: [`internal/gctune`](../internal/gctune) (controller and policies),
`gcserve -controller`. Setup is as in week 3 ([week3-progress.md](week3-progress.md)).

## Done

- [x] `internal/gctune`: per-GC-cycle hook (self-re-arming finalizer, as in Uber's
  GOGCTuner), `runtime/metrics` window since the last decision, actuators
  (`debug.SetGCPercent`, `debug.SetMemoryLimit`), decision log CSV, overhead stats
- [x] Policy v1 "budget + back-off" (`BudgetPolicy`) and policy v2 "back-off with a
  floor" (`SearchPolicy`), both tested as pure functions
- [x] `gcserve -controller v1|v2|static -budget -ceiling -p99target`; the runner
  resolves `budget_x` against each workload's peak live heap
- [x] Controller pilot (11/19) and a rerun with v2 (11/23): 3 workloads x 8
  configs x 6 reps, 144/144 runs OK each
- [x] Machine drift checked (see "The 11/19 pilot")
- [ ] `runtime/metrics` docs and background section 5 TODO (still open)

## How the controller works

After each GC cycle the finalizer signals the controller goroutine. It reads
`runtime/metrics`, builds an observation for the window since its last decision
(live heap, heap goal, total memory, GC demand, assist share, cycles in the
window, and the application's latest p99), asks the policy for new settings, and
applies only the knobs that changed. Decisions are at least 100 ms apart; cycles
in between are folded into the next window. CPU metrics only advance at the end
of a cycle, so windows always end on a cycle boundary. The `static` policy always
returns GOGC = off with limit = budget; run through the controller, it isolates
the controller's own cost.

Both policies start like `off-lim<budget>` (GOGC = off, limit = budget) and raise
the limit by budget/10 under pressure, up to a hard ceiling (default 1.5 x budget,
i.e. 1.8 x peak live heap for a 1.2 x budget).

| | v1 (`BudgetPolicy`) | v2 (`SearchPolicy`) |
|---|---|---|
| Pressure | memory > limit, or window assist share >= 0.25, or p99 > 30 ms | memory > 1.05 x limit, or smoothed assist share (EWMA) >= 0.35, or p99 > 30 ms |
| p99 staleness | none | after a p99-driven raise, p99 is ignored for 500 ms (one gcserve sample) |
| Calm | no pressure, assists < 0.15, p99 < 15 ms | no pressure, p99 < 22.5 ms |
| Relax | after 20 calm decisions, lower by budget/20, down to the budget | same, but never below a floor: limit at the start of the last pressure episode + one step |

Why v2: in the pilot, v1 went to the ceiling within about a second and stayed
there. Under a tight budget the per-window assist share is around 0.25 and swings
by 0.2 or more from one window to the next, so v1 saw pressure almost every time
and never reached its "calm" assist level. Single test runs of a first v2 draft
showed a second problem: gcserve updates p99 every 500 ms, so the same high value
was seen by several decisions and pushed the limit to the ceiling in 0.5 s. The
floor keeps relaxing from going back to a limit that already failed.

## Results (11/23)

Windows 11, i9-14900HX, Go 1.27.3, GOMAXPROCS = 4, commit `4beacca`; 20 s runs,
first 5 s left out; medians of 6 runs. Budgets are multiples of the peak live
heap from week 3. Raw data: `results/week4-controller/`.

Median p99 (ms) / peak runtime memory (MiB); no config dropped requests except
where noted:

| Config | steady-med | steady-high | phase |
|---|---|---|---|
| off-lim1.2 (fixed) | 28.7 / 249 | 2605 / 329 (24k dropped) | 1630 / 536 |
| static1.2 (fixed, via controller) | 32.4 / 253 | 2253 / 329 (10k dropped) | 209 / 544 |
| **v1-1.2** | 13.9 / 278 | 15.0 / 342 | 16.3 / 587 |
| **v2-1.2** | 15.8 / 236 | 18.7 / 294 | 18.9 / 524 |
| off-lim1.5 (fixed) | 16.6 / 239 | 15.5 / 293 | 19.3 / 532 |
| lim1.5 (fixed, GOGC = 100) | 16.0 / 237 | 20.6 / 297 | 16.4 / 502 |
| **v2-1.5** | 16.4 / 241 | 16.3 / 293 | 17.2 / 544 |
| off-lim1.8 (fixed, = v1/v2-1.2 ceiling) | 15.2 / 281 | 13.5 / 343 | 16.6 / 595 |

Mean memory over the measured period (MiB), which shows how long each config
held memory:

| Config | steady-med | steady-high | phase |
|---|---|---|---|
| v1-1.2 | 267 | 337 | 496 |
| v2-1.2 | 228 | 275 | 460 |
| off-lim1.5 | 238 | 292 | 499 |
| off-lim1.8 | 281 | 343 | 594 |

![Controller timeline](../results/week4-controller/ctrl_timeline.png)

(Rep 1 of each config: memory limit set by the controller, total memory, and
interval p99.)

## Findings (RQ2)

- **Both controllers prevent the 1.2x collapse.** With a fixed 1.2x budget,
  steady-high and phase build a queue and p99 reaches 1.6-2.6 s; steady-med p99
  doubles. Starting from the same budget, v1 and v2 keep p99 at 14-19 ms with no
  drops, at the cost of going over the budget (by design, up to the ceiling).
- **v1 is equivalent to fixing the limit at its ceiling.** Its p99 and peak
  memory match `off-lim1.8` on every workload. Its only gain is in the phase
  workload, where it stays at the budget during the low phase (mean memory 496
  vs. 594 MiB).
- **v2 finds roughly the 1.5x level on its own.** Starting at 1.2x it settles at
  about 1.25-1.5x of the peak live heap, with peak memory close to `off-lim1.5`
  and lower mean memory (e.g. 275 vs. 292 MiB at steady-high), but p99 is 2-3 ms
  higher at steady-high, because it spends the first seconds at limits that are
  too low and only raises after p99 or memory has already moved.
- **With an adequate budget, v2 stays out of the way.** At 1.5x it made no
  changes on the steady workloads (p99 within noise of `off-lim1.5`) and one
  change in the phase workload.
- **So the controller does not beat a well-chosen fixed configuration;** its
  value is robustness when the budget is set too low. In week 3, the best fixed
  config per workload is only known after a sweep; v2 reaches a similar
  operating point from a wrong starting budget without one.
- **Overhead (RQ3) is small.** 25-50 us of wall time per decision and 4-8 ms per
  20 s run (under 0.01% of the 4 Ps), with 100-170 decisions per run. Under
  overload (`static1.2` at steady-high), the same measurement reads 2-4 s
  because it is wall time and includes waiting to be scheduled; it is not CPU
  spent by the controller.
- `static1.2` and `off-lim1.2` apply the same settings; their difference is
  within the very wide spread of collapsing runs (phase p99 CI 98-1917 ms vs.
  60-2425 ms).

## The 11/19 pilot

The first controller pilot (`results/week4-controller-pilot/`, commit `aeca290`)
showed much slower 1.5x baselines than week 3 (steady-high `off-lim1.5` p99 28.5
vs. 15.8 ms; phase `off-lim1.5` built a queue). On 11/23, 3 reps of week 3
configs gave week 3 numbers again (steady-high `off-lim1.5` 15.4 ms, phase
17.7 ms), and the full rerun agrees. The pilot was affected by the machine state
that day (cause not identified; the laptop was on AC power on 11/23, and
background processes used about 20% of the 32 logical CPUs on both days). Its
comparisons within the same run still hold (v1 avoids the collapse), but its
absolute numbers are not used. For week 5, every matrix will include
`off-lim1.5` as a drift check against week 3.

## Limitations

- p99 reaches the controller with up to 500 ms delay (gcserve's sampling
  interval), and memory goes over the limit only after the runtime is at the GC
  CPU cap; both are late signals, so v2 always pays a short latency spike before
  it raises the limit.
- The thresholds (p99 target 30 ms, assist 0.35, step budget/10) were tuned on
  single steady-high runs and are not yet tested for sensitivity.
- Runs are 20 s; a longer run would show whether v2's floor ever needs to decay.

## Plan for week 5 (evaluation and final report)

- Full comparison on all 5 workloads (adding steady-low and bursty) at 1.2x and
  1.5x budgets, with week 3's best fixed configs and `off-lim1.5` as a drift check
- Sensitivity: p99 target and step size for v2; longer runs (60 s)
- Optional: policy v3 using queue length / dispatch lag as an earlier signal
- Final report and presentation
