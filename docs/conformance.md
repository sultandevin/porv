# Workflow conformance (existential DFA search)

This adds the thesis verifier from proposal Bab III next to the earlier
causal-prerequisite rules. `porv verify` is unchanged.

```sh
go build -o bin/porv ./cmd/porv
./bin/porv conform --model examples/workflow/checkout.yaml --trace examples/workflow/worked-example.json
./bin/porv conform --model examples/workflow/checkout.yaml --trace examples/workflow/worked-example.json --strategy timestamp
```

Exit codes: 0 every workflow compatible, 1 any incompatible, 3 otherwise
inconclusive, 2 input error.

## Model

YAML in the shape of Listing 3.1: `name`, `correlation`, `initial`,
`accepting`, `events` (symbol → business event type and owning service) and
`transitions` as `[from, symbol, to]`. Unlisted event types are context events
(ε): they keep their place in the graph but do not change the state. Missing
transitions reject.

## Verdicts

| Verdict | When |
| --- | --- |
| compatible | Complete evidence and at least one linear extension is accepted; the witness is printed |
| incompatible | Complete evidence and the exhaustive search (or a local per-service check) shows no accepted extension |
| inconclusive | Evidence incomplete or defective (unresolved reference, missing correlation, cycle), or the search hit 10 s / 10^6 configurations |

## Package layout

- `internal/workflow/model.go`: model parsing, DFA, projection `Proj(P, Σ_ℓ)` by subset construction.
- `internal/workflow/observation.go`: per-workflow causal graph, reachability, poset width (Dilworth via bipartite matching), evidence gate.
- `internal/workflow/search.go`: memoized search over `(S, q)` with limits and the local check.
- `internal/workflow/comparators.go`: multitrace without cross-service edges, one deterministic topological order (Kahn, smallest ID), raw timestamp order, interval timestamps with clock bounds and abstention.
- `internal/workflow/oracle.go`: independent oracles: full enumeration of linear extensions (small graphs) and a forward count over order ideals (larger graphs).
- `internal/synth`: graphs with verified width `w`, random total DFAs, accepting sets chosen to give the `all`, `none` or `mixed` class, and simulated clocks with per-service offsets.
- `internal/conformance`, `cmd/conformance-eval`: experiment runner driven by `experiments/manifest.json`.
- `experiments/analysis/analyze.py`: standard-library analysis (confusion matrices, coverage, Clopper-Pearson, exact McNemar with Holm, paired cluster bootstrap, scaling table).

## Experiments

```sh
go build -o bin/conformance-eval ./cmd/conformance-eval
./bin/conformance-eval --manifest experiments/manifest.json
python3 -I experiments/analysis/analyze.py .evaluation-runs/conformance-pre-calibration-1
```

The runner writes `suite.csv` (E1 small-graph agreement with both oracles,
with and without the local check), `decisions.csv` (E2, every strategy per
base graph, timestamp strategies per clock offset and interval multiplier k),
`timing.csv` (E3, warmups plus measured repetitions, core time only),
`cells.csv`, `manifest.json` and `environment.json`.

`experiments/manifest.json` is the pre-calibration manifest. Use a separate
seed for calibration runs, then copy it to a final manifest with a new seed
and version before the official corpus, as the freeze sequence requires.

## Choices to review

- Multitrace keeps only direct same-service edges.
- Synthetic models are random total DFAs with two symbols per service; the
  accepting set is chosen from the reachable final states to hit the class.
  `none` therefore uses states no extension reaches.
- Clock simulation: exponential gaps (mean 20 ms), per-service offset with a
  random sign (service `s0` is the reference), ±1 ms jitter, bound = |offset| + 1 ms.
- Classes are defined by extension counts: `all` and `none` are the
  swap-invariant cases, `mixed` has accepted and rejected extensions.

## Controlled application (E4)

`cmd/shop-demo` runs the four services of Bab III (order, payment, shipping,
notification) as separate processes with separate SQLite stores. Each service
records business events as OTLP spans with `order.id` and `porv.predecessors`,
and appends each committed action to its own ledger file. The ledger is the
application oracle (`AppFacts`: payment succeeded before every shipment by the
shared host clock, exactly one shipment and one notification, no failed attempt
after success). Completeness is asserted only when every ledger action appears
in the export and no exporter reports loss.

```sh
CGO_ENABLED=1 go build -o bin/shop-demo ./cmd/shop-demo
./bin/shop-demo run --scenario s7-unordered-prerequisite
./bin/shop-demo batch --runs 30 --output .evaluation-runs/e4
python3 -I experiments/analysis/analyze.py .evaluation-runs/e4
```

Live scenarios: S1, S2, S4, S5, S6, S7, S8 and three S11 variants. Derived
offline from each run: S3 clock shifts (0, ±100 ms, ±1 s, ±5 min; payment and
notification +, shipping −), and from S2 runs the S9 defects (missing
correlation, broken reference, cycle). S10 is covered by the synthetic mixed
class. Every strategy, the interval comparator at k ∈ {0, 0.5, 1, 2} and the
prerequisite rules run on every variant; the analysis script reports
application-label matrices, the ten planned McNemar tests with Holm, and the
interval risk–coverage grid.

Each service waits a uniform 5 to 20 ms before committing (`--latency-ms`,
default `5,20`; `0,0` disables it). Without it, business events on one host
land less than 1 ms apart and the interval comparator abstains on most runs.
S7 adds 150 ms to payment on top of this so shipping commits first.
