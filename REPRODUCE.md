# Building and Reproducing the Results

Everything runs on one machine; no network services or credentials are needed.

## 1. Requirements

| Tool | Version used | Notes |
|---|---|---|
| Go | 1.27.3 | Pinned by the `toolchain` line in `go.mod`; any Go 1.21+ downloads it automatically on first build |
| Python | 3.12 | `pip install pandas matplotlib` (only for aggregation and figures) |
| OS | Windows 11 (all reported results); Linux and macOS also work | `scripts/sweep_gogc.sh` needs a POSIX shell |

Results in `docs/` were measured on an Intel i9-14900HX (32 logical CPUs, AC
power) with `GOMAXPROCS=4`. Absolute numbers depend on the machine; the
comparisons between configurations are what should reproduce.

## 2. Build and test (1 minute)

```bash
git clone https://github.com/AltinaStella/CS263Project.git
cd CS263Project
go build ./...
go vet ./...
go test ./...          # gcserve histogram/schedule tests, controller and policy tests
```

## 3. Quick demo (about 2 minutes)

The core result in four 20 s runs: at 50000 req/s with a memory budget of
1.2x the live heap, the fixed limit collapses and the controller does not.

```bash
python scripts/run_matrix.py experiments/quick.json
python scripts/aggregate.py results/quick
```

Expected (medians differ by machine): `off-lim1.2` p99 in seconds with dropped
requests; `v2-1.2` p99 around 15-25 ms with no drops; `default` and `off-lim1.5`
around 15 ms. `results/quick/steady-high/v2-1.2/ctrl_rep1.csv` is the
controller's decision log (one row per decision: inputs and the new limit).

A single run by hand (PowerShell: `$env:GOMAXPROCS=4` first):

```bash
GOMAXPROCS=4 go run ./cmd/gcserve -rate 50000 -cache 128 -controller v2 -budget 233 -duration 20s -out results/scratch/v2.csv
GOMAXPROCS=4 go run ./cmd/gcserve -rate 50000 -cache 128 -gogc off -memlimit 233 -duration 20s -out results/scratch/fixed.csv
```

Each run prints a one-line summary to stderr and writes a per-interval CSV
plus a JSON summary next to `-out`. `go run ./cmd/gcserve -h` lists all flags.

## 4. Full experiments

`scripts/run_matrix.py` runs a matrix (workloads x configs x repetitions) with
shuffled order and shared seeds, and writes `results/<name>/` with one
`repN.{csv,json,log}` per run plus `run_info.json` (machine, Go version, git
commit). `--dry-run` prints the plan; `--resume` continues an interrupted run.
A result directory that already exists is not overwritten, so move or rename the
committed one first.

| Week | Matrix | Runs | Time | Analysis | Output in `docs/` |
|---|---|---|---|---|---|
| 1 | `scripts/sweep_gogc.sh` | 4 | 1 min | `python scripts/plot_week1.py` | week1-progress.md |
| 2 | `experiments/pilot.json` | 48 | 20 min | `aggregate.py results/week2-pilot` | week2-progress.md |
| 3 | `experiments/baseline-livecal.json` | 15 | 6 min | peak live heap per workload (`peak_heap_live_mib`) | week3-progress.md |
| 3 | `experiments/baseline.json` | 240 | 100 min | `aggregate.py`, then `analyze_baseline.py results/week3-baseline` | week3-progress.md |
| 4 | `experiments/controller.json` | 144 | 60 min | `aggregate.py`, then `analyze_controller.py results/week4-controller` | week4-progress.md |
| 5 | `experiments/final.json` | 240 | 100 min | `aggregate.py`, then `analyze_controller.py results/final` | [final-report.md](docs/final-report.md) |

Example for week 4:

```bash
python scripts/run_matrix.py experiments/controller.json
python scripts/aggregate.py results/week4-controller
python scripts/analyze_controller.py results/week4-controller
```

Memory budgets are relative: a workload's `live_mib` (its measured peak live
heap) times a config's `memlimit_x` (fixed GOMEMLIMIT) or `budget_x`
(controller budget). On a different machine, re-measure `live_mib` with
`experiments/baseline-livecal.json` and update the matrices, or the budgets
will not mean 1.2x / 1.5x.

## 5. Tips for stable numbers

- Plug in the laptop and close heavy programs; the runner pauses between runs
  but cannot remove background load. One pilot (11/19) ran on a bad machine day
  and was rerun; see `docs/week4-progress.md`.
- Every final matrix includes `off-lim1.5`; compare it with the week 3 value
  (steady-high p99 about 15 ms) before trusting a new run.
- Differences below about 1 ms in p50/p99 are timer noise on Windows
  (`docs/experiment-design.md`, "Calibration").
