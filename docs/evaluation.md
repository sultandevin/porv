# Offline evaluation harness

```sh
./bin/evaluate
./bin/evaluate --repeats 5 --sizes 1,10,100,1000
./bin/evaluate --repeats 1 --sizes 1,2 --output /tmp/porv-evaluation
```

Build with `CGO_ENABLED=1 go build -o bin/evaluate ./cmd/evaluate`. Requires Go 1.25 or newer,
a C compiler for SQLite, and Linux `/proc` for resident memory snapshots. Defaults: three repetitions, seven checkout scenarios,
and 1, 10, 100, 1,000 independent workflows. No new dependencies are needed.

## Method

1. Run each real checkout scenario repeatedly, creating fresh processes and SQLite
   databases each time. Compare the verdict with the scenario's expected verdict.
   Save the full run artifacts. Record end-to-end elapsed time, including service
   startup, database initialization, telemetry export, verification, and shutdown.
2. Take the first recorded trace per scenario and normalize it. Replicate it at
   each requested workflow count, renaming event, trace, span, and correlation IDs.
   Preserve causal edges, unresolved references, evidence issues, and completeness.
   Save these generated inputs under `corpus/`.
3. For every size and repetition, start a fresh Go worker. Load and validate the
   input and parse the protocol, then collect garbage before measurement. Time
   only `Verify()`. Check the aggregate verdict and workflow count.

This separates real scenario checks from synthetic scaling. It does not run
1,000 orders through live services or measure distributed-system throughput.
Event count depends on the scenario: 1,000 workflows contain 4,000–6,000 events.

## Results

Each invocation creates a unique directory under `.evaluation-runs/` containing:

- `report.md`: observed verdict accuracy and median/minimum/maximum verification
  times by scenario and size, with median resident memory after verification.
- `report.json`: settings, Go/platform metadata, every real run, and every sample.
- `samples.csv`: all scaling measurements, with explicit units in column names.
- `config.json`, `runs/`, and `corpus/`: settings and replayable evidence.
- `failure.json` on execution failure: the error and measurements collected so far.

Exit codes: 0 means every verdict and workflow count matched; 1 means a mismatch;
2 means invalid arguments or an execution failure. Failed executions are not
counted as verifier verdicts. Benchmark workers have a 60-second deadline.

`verifyMs` excludes process startup, file reads, protocol/input parsing, corpus
generation, and result serialization. Samples use fresh processes with no warmup;
they include cold verifier behavior. RSS and Go heap allocation values are before/after
process snapshots in bytes, **not peak usage or verifier-only allocations**.
`explanationBytes` measures UTF-8 serialized violation arrays, not the entire
result or a globally minimal counterexample. Raw repetitions remain available
so noisy observations are visible.

These seven scripted cases are a regression corpus, not a general accuracy
estimate. Independent workflow replication does not characterize worst-case
reachability within one large workflow. Longer/deeper/denser generated graphs,
a timestamp baseline, and a broader labeled corpus remain future evaluation work.

Implementation lives in `internal/evaluation`: `runner.go` owns command parsing,
scenario runs, worker lifecycle, and reporting; `scale.go` constructs independent
workflow copies; `measurement.go` owns verifier timing and memory snapshots.
`cmd/evaluate/main.go` handles signals and starts the command. Tests live beside
the corresponding feature files.
