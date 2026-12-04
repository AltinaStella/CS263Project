# Evaluating Adaptive Garbage Collection Tuning in Go: Memory, Throughput, and Tail Latency

CS 263 final project - Yi Lin

## Description

This project investigates whether adaptive garbage collection tuning can improve the trade-off between memory usage, throughput, and tail latency in Go applications. I will survey Go's garbage collector and tuning mechanisms, implement workloads with different allocation rates and object lifetimes, and develop a lightweight controller that adjusts GC settings using runtime metrics. I will compare the controller against default and tuned fixed configurations under different memory budgets and workload patterns, measuring memory consumption, throughput, p99 request latency, and GC CPU overhead. The project will proceed through five weekly milestones: background research and experimental design, workload implementation, baseline evaluation, adaptive controller implementation, and comparative evaluation and analysis.

## Milestones

| Week | Focus | Status |
|---|---|---|
| 1 | Background research and experimental design | Done |
| 2 | Workload implementation | Done |
| 3 | Baseline evaluation (default and fixed GC configurations) | Done |
| 4 | Adaptive controller implementation | Done |
| 5 | Comparative evaluation, analysis, and final report | Done |

**Final report: [docs/final-report.md](docs/final-report.md).**

Weekly progress notes are in [`docs/`](docs/). Week 1: [progress](docs/week1-progress.md),
[reading list](readings/README.md), [reading log](docs/reading-log.md). Week 2: [progress](docs/week2-progress.md). Week 3: [progress](docs/week3-progress.md). Week 4: [progress](docs/week4-progress.md).

## Results in brief

From the final evaluation (`results/final/`: 5 workloads x 8 configs x 6 runs,
GOMAXPROCS = 4):

- Without a memory budget, GOGC = 400 gives the lowest p99, at 4-5x the live heap.
- With a budget, `GOGC=off` + `GOMEMLIMIT` at 1.5x the live heap is a strong
  fixed setting; the adaptive controller does not beat it.
- At a tight 1.2x limit the GC hits its ~50% CPU cap and p99 can collapse
  (worst run 1.3 s at 50k req/s, up to 2.6 s median in week 3). The controller
  (`internal/gctune`, policies v1/v2) starting from the same budget avoided the
  collapse in every run (worst p99 21.5 ms on 12/4), for 0-60 MiB more memory.
- Controller overhead: 11-34 us per decision, a few ms per 20 s run.
- Much of the p99 is not GC pauses but GC mark workers taking CPU from the
  load generator and request goroutines (shown with `runtime/trace`).

## Repository layout

```
cmd/gcprobe/     minimal allocation workload + runtime/metrics sampler (week 1)
cmd/gcserve/     request-serving workload with open-loop load and latency (week 2)
internal/gctune/ GC controller: per-cycle hook, policies v1/v2 (week 4)
experiments/     experiment matrices for scripts/run_matrix.py
docs/            background notes, experiment design, weekly progress
readings/        reading list by topic, plus local copies of openly licensed Go docs
scripts/         experiment and plotting scripts
results/         experiment outputs (CSV, figures, run metadata)
```

## Quick start

Step-by-step build, quick demo, and reproduction of every result: [REPRODUCE.md](REPRODUCE.md).

Experiments use Go 1.27.3 (pinned by the `toolchain` line in `go.mod`; any Go 1.21+
fetches it automatically). The sweep script fixes `GOMAXPROCS=4` by default.

```bash
# one run: 200 MiB/s allocation, objects live ~500 ms, 10 s, GOGC=100
GOGC=100 go run ./cmd/gcprobe -rate 200 -lifetime 500ms -duration 10s -out results/probe.csv

# week 1 sweep over GOGC = 50/100/200/400, then plot (needs pandas + matplotlib)
bash scripts/sweep_gogc.sh
python scripts/plot_week1.py
```

`gcprobe` flags: `-rate` (MiB/s), `-obj` (object size, bytes), `-lifetime`, `-duration`, `-interval` (sampling period), `-gogc` (integer or `off`), `-memlimit` (MiB), `-out` (CSV path or `-`).

```bash
# request-serving workload: 8000 req/s Poisson arrivals, 128 MiB cache, GOGC=200
GOMAXPROCS=4 go run ./cmd/gcserve -rate 8000 -cache 128 -gogc 200 -duration 30s -out results/run.csv

# phase change: low load with a small cache, then high load with a large cache
GOMAXPROCS=4 go run ./cmd/gcserve -phases "15s:rate=2000,cache=64;15s:rate=8000,cache=256"
```

`gcserve` writes a per-interval CSV (latency percentiles + runtime metrics) and a JSON
summary of the run after warm-up. Run `go run ./cmd/gcserve -h` for all flags.

```bash
# experiment matrix (workloads x GC configs x repetitions), then median + CI and plot
python scripts/run_matrix.py experiments/pilot.json        # --dry-run to preview
python scripts/aggregate.py results/week2-pilot
```

```bash
# GC controller (week 4): start at a 233 MiB budget, may raise the limit up to 349 MiB
GOMAXPROCS=4 go run ./cmd/gcserve -rate 50000 -controller v2 -budget 233 -ceiling 349 -duration 20s -out results/run.csv
```

Matrix files live in `experiments/`; see the docstring of `scripts/run_matrix.py`
for the format.

## Acknowledgments and AI use

This project was done with an AI coding assistant (the Codex desktop app), used
throughout the quarter.

- **Planning and design:** the assistant drafted the weekly plans, the experiment
  design (research questions, metrics, repetition and CI method), and the
  controller policy designs. I chose the topic, reviewed and approved each plan,
  and decided the open questions along the way (for example staying on one
  Windows machine, keeping requests small, and running 6 repetitions).
- **Code:** the assistant wrote most of the code in `cmd/gcprobe`, `cmd/gcserve`,
  `internal/gctune`, and `scripts/`, from my requests and with my review.
- **Experiments and analysis:** the assistant ran the experiment matrices and
  drafted the analysis, the weekly progress notes and the final report; I
  reviewed the results and the conclusions.
- **Reading:** I read the papers and posts in `readings/`. The reflections in
  `docs/reading-log.md` were written by the assistant at my request after I
  had read them.

Techniques from prior work are credited where they are used: the per-GC-cycle
finalizer hook follows Uber's GOGCTuner
(<https://www.uber.com/blog/how-we-saved-70k-cores-across-30-mission-critical-services/>,
<https://github.com/cch123/gogctuner>); no code was copied from it.

## License

MIT; see [LICENSE](LICENSE).
