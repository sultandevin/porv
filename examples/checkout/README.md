# Checkout examples

From the repository root:

```sh
./bin/porv verify --protocol examples/checkout/protocol.yaml --trace examples/checkout/traces/valid-concurrent.json
./bin/porv verify --protocol examples/checkout/protocol.yaml --trace examples/checkout/traces/valid-otlp.json --format json
```

| Trace | Expected status | Case |
| --- | --- | --- |
| valid-payment-first | valid | Payment timestamp earlier than stock |
| valid-stock-first | valid | Independent branches reversed in time |
| valid-concurrent | valid | Unordered payment and stock branches |
| valid-clock-skew | valid | Shipping timestamp earlier than prerequisites |
| valid-otlp | valid | OTLP parent edges and annotated causal links |
| invalid-missing-payment | invalid | Payment exists but has no causal path to shipping |
| invalid-missing-stock | invalid | Stock exists but has no causal path to shipping |
| invalid-duplicate-shipment | invalid | Two shipments |
| inconclusive-missing-correlation | inconclusive | Payment lacks order.id |
| inconclusive-cycle | inconclusive | Contradictory causal references |
| inconclusive-missing-telemetry | inconclusive | Incomplete export and unresolved reference |

Files are in `traces/` and have the `.json` extension. These are hand-authored fixtures, not captures from running services. Complete fixtures explicitly assert all workflow events and causal edges are recorded. Changing only timestamps cannot change classification. The OTLP fixture models business actions as dedicated span starts, with producer-start-to-consumer-start link assertions.
