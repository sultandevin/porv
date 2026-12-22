# PORV — Partial Order Runtime Verifier

An offline Go CLI that checks asynchronous workflows against causal evidence. Independent payment and stock branches may run concurrently; both must precede shipping. Timestamps never establish cross-service order.

## Run

Requires Go 1.25 or newer. The verifier builds without CGO or a C compiler.
The demo and evaluation tools use SQLite through CGO and need a C compiler.

```sh
go mod download
go test ./...
go vet ./...
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/porv ./cmd/porv
./bin/porv verify --protocol examples/checkout/protocol.yaml --trace examples/checkout/traces/valid-otlp.json
./bin/porv verify --protocol examples/checkout/protocol.yaml --trace examples/checkout/traces/invalid-missing-payment.json --format json
```

The last command intentionally exits with code 1. Use `./bin/porv --help` for syntax. Run commands from the repository root.

| Outcome | Exit code | Meaning |
| --- | ---: | --- |
| valid | 0 | Supported rules pass under the documented input contract |
| invalid | 1 | At least one rule violation is established |
| input error | 2 | Invalid protocol, malformed trace, bad arguments, or unreadable file |
| inconclusive | 3 | Missing, ambiguous, or contradictory evidence |

Results go to stdout; input errors go to stderr. `--format json` produces structured results, including input errors after format validation. No network calls or database are involved.

## Rules

```yaml
name: checkout
correlation:
  attribute: order.id
events:
  paid:
    match:
      name: payment.succeeded
  shipped:
    match:
      name: order.shipped
rules:
  - id: pay_first
    before: paid
    after: shipped
  - id: ship_once
    event: shipped
    max_occurrences: 1
```

`before` requires every matching dependent to have at least one matching prerequisite reachable through one or more causal edges in the same workflow. Intermediate events need not match an alias. An absent dependent satisfies this rule vacuously; these rules do not require a workflow to finish. `max_occurrences` limits the count of matching events per workflow. Aliases match exact, case-sensitive event types. Limits are nonnegative safe integers. Unknown aliases, duplicate rule IDs, duplicate YAML keys, and extra protocol fields are errors.

## Normalized JSON

```json
{
  "complete": true,
  "events": [
    {"id":"p","type":"payment.succeeded","traceId":"t","spanId":"p","correlation":{"order.id":"42"}},
    {"id":"s","type":"order.shipped","traceId":"t","spanId":"s","correlation":{"order.id":"42"},"predecessors":["p"]}
  ]
}
```

Required event fields: `id`, `type`, `traceId`, and `spanId`. Optional fields: `service` (defaults to `unknown`), `correlation`, `attributes`, `timestamp` (string or number), and `predecessors` (event IDs). IDs must be globally unique within an export. The adapter translates OTLP references into this single predecessor representation. Normalized inputs must do the same; raw parent/link fields are not accepted in normalized events.

Keep every intermediate causal event and its correlation key. Different workflow keys are never joined, even if their IDs are explicitly linked. Unresolved references, including edges crossing workflow boundaries, make ordering checks inconclusive. A relevant event without a nonempty correlation key makes the export inconclusive unless an independently established occurrence violation makes the aggregate invalid.

## OTLP JSON contract

Accepts a single JSON object with `resourceSpans[].scopeSpans[].spans[]`, following the [OTLP JSON encoding](https://opentelemetry.io/docs/specs/otlp/#json-protobuf-encoding). It does not accept protobuf, JSONL, legacy `instrumentationLibrarySpans`, or Jaeger exports.

- Span IDs use `traceId:spanId`; span-event IDs append `:event:<zero-based-index>`. Hex trace/span IDs are validated and normalized to lowercase.
- Each span represents its **start**, not its completion. Event types prefer `event.type`, then `app.event.name`, then the name. Represent actual business completion with a span event or a dedicated span that starts at that action.
- `service.name` comes from resource attributes. Correlation comes from resource/span/event attributes, with more specific values taking precedence. Scalar correlation values become strings. Span events do not inherit semantic event-name attributes.
- A parent's start precedes the child's start. A late event in the parent is **not** assumed to precede its child.
- Exported span events must retain their recorded execution order. The span start precedes the first event, and consecutive array entries are connected. This is an exporter contract: arbitrary reordering of events within a span is unsupported. Event timestamps are not sorted.
- A span link produces `linked span start -> current span start` only when its link attributes contain `porv.causal: true`. This annotation is an application assertion, not a standard OTLP guarantee. Unannotated links produce inconclusive evidence diagnostics.
- `porv.predecessors` on a span or span event is an OTLP string-array attribute containing explicit predecessor event IDs. Use it to reference actual completion events when linking starts is insufficient.
- Nanosecond timestamps remain strings, preserving precision. Dropped-telemetry counts produce inconclusive diagnostics.

### Completeness

Missing evidence cannot prove application misbehavior. Both formats default to incomplete. To assert a closed, fully recorded workflow export with all domain events **and causal edges**, use `"complete": true` for normalized JSON or add `"porv": {"complete": true}` beside `resourceSpans` for OTLP JSON. This is a verifier-specific assertion from the exporter/operator; it cannot be established from ordinary OTLP alone.

With complete evidence, an absent prerequisite or missing causal path is invalid. Without it, a failed ordering check or an unexceeded maximum is inconclusive. An observed excess count is invalid even on incomplete exports. Positive causal paths can prove `before` rules on incomplete exports. Explicit evidence defects override the completeness assertion for ordering checks. An empty export or one without correlated protocol events is inconclusive.

## Explanations and determinism

Each violation includes the rule, workflow key, reason, and relevant event summaries. Ordering explanations show one shortest root-to-dependent path, breaking ties lexically by event ID. Existing unordered prerequisites and causally later prerequisites are listed separately. Occurrence explanations keep the lexically first `limit + 1` events. Unrelated attributes and branches are omitted.

This is a deterministic causal slice, **not a globally minimal counterexample**. A missing path is established by checking the full workflow graph; a displayed slice alone cannot prove absence. Related prerequisite lists can be large. Output ordering does not depend on normalized event order, OTLP span order, rule order, or timestamps. Span-event array order is meaningful input.

## Development

The project uses one Go module with feature packages under `internal/`:

```text
cmd/
  porv/main.go         Verifier entrypoint
  checkout-demo/main.go Demo entrypoint
  evaluate/main.go      Evaluation entrypoint
internal/
  protocol/            Rule definitions and YAML validation
  trace/               Normalized traces and OTLP adaptation
  verification/        Causal graphs, rule checks, counterexamples
  cli/                 Verifier command and result formatting
  checkout/            Demo runner, telemetry, and service features
  evaluation/          Evaluation runs, scaling, and measurements
docs/                  Design decisions and tool documentation
examples/              Protocols and trace fixtures
testdata/              Captured output compatibility fixtures
```

Each checkout service feature keeps its behavior and database schema together.
Shared HTTP/process lifecycle stays in `internal/checkout/runner.go`, with
operation payload validation in `operation.go`. Tests live beside their features
as `*_test.go`. Internal packages are implementation details of the commands.

Protocol YAML uses `go.yaml.in/yaml/v3`; JSON decoding and validation use the
standard library.
`go.sum` pins dependency checksums. YAML duplicate keys, cyclic aliases, and
excessive alias expansion are rejected. Error wording follows Go validation;
verdicts, exit codes, and deterministic result formats preserve the original contract.

Tests cover all original fixtures and output snapshots, adapter conventions,
CLI subprocess exit codes, seeded DAG reachability, and a 12,000-event chain.
`testdata/results` preserves the original TypeScript CLI outputs as compatibility
fixtures. Integration tests launch separate Go service and benchmark processes.

The [checkout demo](docs/checkout-demo.md) adds four Go HTTP services with
separate SQLite databases, explicit OTLP business events, and controlled failure
scenarios. Build and run it with:

```sh
CGO_ENABLED=1 go build -trimpath -ldflags="-s -w" -o bin/checkout-demo ./cmd/checkout-demo
./bin/checkout-demo --scenario healthy
```

The [evaluation harness](docs/evaluation.md) runs all seven scenarios
repeatedly and measures offline verification time and process memory snapshots
across replicated workflow counts:

```sh
CGO_ENABLED=1 go build -trimpath -ldflags="-s -w" -o bin/evaluate ./cmd/evaluate
./bin/evaluate --repeats 3 --sizes 1,10,100,1000
```

The evaluation memory sampler requires Linux `/proc`. Reports contain JSON,
CSV, and Markdown with the Go version and platform. These are controlled
regression and independent-workflow scaling measurements, not general accuracy
or production throughput claims. Verification time excludes startup and parsing;
memory snapshots are not peak usage.

`make build`, `make test`, and `make check` provide equivalent development commands.
The verifier binary does not include the HTTP demo or SQLite driver. Demo and
evaluation binaries embed `internal/checkout/protocol.yaml` and work outside the
repository. A test checks that the embedded protocol matches the example protocol.

There is no streaming support, dashboard, automated instrumentation, or timestamp
baseline. Reachability uses iterative graph traversal per query; worst-case
performance within a large, connected workflow remains unbenchmarked.

## Workflow conformance

`porv conform` checks each workflow against a DFA model with existential
semantics (accept when at least one causally compatible order is accepted),
with the four comparators and the synthetic experiment runner. See
[docs/conformance.md](docs/conformance.md).
