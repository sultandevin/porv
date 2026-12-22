# Runnable checkout demo

Requires Go 1.25 or newer and a C compiler for the SQLite driver. From the project root:

```sh
CGO_ENABLED=1 go build -trimpath -ldflags="-s -w" -o bin/checkout-demo ./cmd/checkout-demo
./bin/checkout-demo
./bin/checkout-demo --scenario healthy-payment-first
./bin/checkout-demo --scenario early-shipping
./bin/checkout-demo --scenario duplicate-shipping
./bin/checkout-demo --scenario missing-stock
./bin/checkout-demo --scenario dropped-telemetry
./bin/checkout-demo --scenario clock-skew
```

The runner starts four separate Go processes on automatically assigned loopback
ports. Checkout calls payment and stock over HTTP concurrently, then calls shipping
with their completion event IDs. Each service owns a separate SQLite database,
accessed through `database/sql` and `github.com/mattn/go-sqlite3`. There is no external database or collector to install.

| Scenario | Behavior | Expected verdict |
| --- | --- | --- |
| `healthy` | Stock has a shorter delay than payment; shipping waits for both | valid |
| `healthy-payment-first` | Payment has a shorter delay than stock; shipping waits for both | valid |
| `early-shipping` | Checkout reserves stock, ships, then requests payment | invalid: payment_before_shipping |
| `duplicate-shipping` | Checkout calls shipping twice after payment and reservation | invalid: ship_at_most_once |
| `missing-stock` | Checkout pays and ships without calling stock | invalid: stock_before_shipping |
| `dropped-telemetry` | Healthy checkout; exporter omits the committed payment event | inconclusive |
| `clock-skew` | Healthy checkout; payment clock +5 minutes, stock +2, shipping −5 | valid |

Delays encourage different completion orders; correctness never depends on their
timing. Early shipping is deterministic: payment is causally later than shipping.
Workflow faults change actual application behavior and database writes. Evidence
faults affect the exporter: dropped telemetry leaves the payment database row
intact and preserves unresolved predecessor references. Clock skew changes only
recorded timestamps, so shipping appears earlier than its prerequisites.
Shipping deliberately lacks an order uniqueness constraint to expose duplicate
shipments. Payment is simulated; no money or external payment provider is involved.
Each order purchases one `demo-item` for 2,500 cents from an initial stock of ten.

## Files

```text
internal/checkout/
  runner.go             Process and HTTP lifecycle, collection, verification
  operation.go          Validated HTTP payloads and completion receipts
  telemetry.go          Explicit business point spans in OTLP JSON
  checkout.go           Checkout orchestration, schema, scenarios, command
  payment.go            Payment behavior and schema
  stock.go              Reservation behavior, schema, transactional rollback
  shipping.go           Shipping behavior and schema
  protocol.yaml         Embedded scenario protocol
cmd/checkout-demo/
  main.go               Signal handling and command startup
```

Every run creates `.demo-runs/<scenario>-<uuid>/` containing `databases/`,
per-service `telemetry/`, service logs and readiness files, `run.json`, combined
`trace.json`, and `result.json`. Runs never reuse databases. The runner stops all
child processes before returning, including on failure. Interrupting the runner
also stops its services. Generated files are ignored by Git.

The runner exits **0 when the verdict matches the scenario**, **1 on an unexpected
verdict**, or **2 on an execution/input error**. An expected invalid scenario thus
exits 0. To use the verifier's original verdict exit codes, run:

```sh
./bin/porv verify --protocol examples/checkout/protocol.yaml \
  --trace .demo-runs/<run-directory>/trace.json --format json
```

## Evidence contract

Every business event is a dedicated point span emitted **after its SQLite
transaction commits**. It represents the completed action, not the beginning of
an HTTP request. Responses carry event IDs, and callers pass their known causal
predecessors into subsequent operations using `porv.predecessors`. All events
carry `order.id`. No timestamp comparison establishes order.

The telemetry module directly produces the supported OTLP JSON shape; it is a
small explicit exporter, not automatic OpenTelemetry SDK instrumentation.
The runner awaits the full checkout request, then exports and seals all four
services against further writes. Only successful collection from every service
allows `porv.complete: true`, provided no events were deliberately dropped. Each
export reports the demo-specific `porv.droppedEvents` count, which the runner sums;
any loss forces `porv.complete: false` in the combined trace. This assertion is scoped to this controlled,
single-order demo and its explicitly instrumented business actions and edges.

On execution failure, the runner saves an incomplete trace and `error.txt` and
does not report an application verdict. A commit and telemetry recording are not
atomic; crash recovery, retries, outbox delivery,
and production instrumentation are follow-up work.

Run `go test ./...` and `go vet ./...` to check the demo and verifier. Integration
tests run all seven scenarios, check causal relationships and persisted state,
and check stock rollback and interruption cleanup. Use `./bin/evaluate` for
repeated scenario checks and offline scaling measurements; see the
[evaluation harness](evaluation.md).
