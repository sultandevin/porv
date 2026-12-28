package trace_test

import (
	"encoding/json"
	"strings"
	"testing"

	protocols "porv/internal/protocol"
	traces "porv/internal/trace"
	"porv/internal/verification"
)

func exampleProtocol(t *testing.T) string {
	t.Helper()
	return string(mustRead(t, "../../examples/checkout/protocol.yaml"))
}

func protocol(t *testing.T) protocols.Protocol {
	t.Helper()
	p, e := protocols.ParseProtocol(exampleProtocol(t))
	if e != nil {
		t.Fatal(e)
	}
	return p
}

func rawFixture(t *testing.T) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(mustRead(t, "../../examples/checkout/traces/valid-otlp.json"), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func spans(m map[string]any) []any {
	return m["resourceSpans"].([]any)[0].(map[string]any)["scopeSpans"].([]any)[0].(map[string]any)["spans"].([]any)
}

func parseRaw(t *testing.T, m any) traces.Trace {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	trace, err := traces.ParseTrace(b)
	if err != nil {
		t.Fatal(err)
	}
	return trace
}

func TestOTLPAdapter(t *testing.T) {
	p := protocol(t)
	t.Run("parents annotated links concurrency", func(t *testing.T) {
		trace := parseRaw(t, rawFixture(t))
		g := verification.NewCausalGraph(trace.Events)
		equal(t, g.Reaches(trace.Events[1].ID, trace.Events[3].ID), true)
		equal(t, g.Reaches(trace.Events[1].ID, trace.Events[2].ID), false)
	})
	t.Run("unknown link semantics", func(t *testing.T) {
		m := rawFixture(t)
		spans(m)[3].(map[string]any)["links"].([]any)[0].(map[string]any)["attributes"] = []any{}
		equal(t, verification.Verify(p, parseRaw(t, m)).Status, verification.Inconclusive)
	})
	t.Run("dropped events", func(t *testing.T) {
		m := rawFixture(t)
		spans(m)[0].(map[string]any)["droppedEventsCount"] = 1
		equal(t, verification.Verify(p, parseRaw(t, m)).Status, verification.Inconclusive)
	})
	t.Run("missing completeness", func(t *testing.T) {
		m := rawFixture(t)
		delete(m, "porv")
		equal(t, verification.Verify(p, parseRaw(t, m)).Status, verification.Inconclusive)
	})
	t.Run("span events inherit correlation and keep order and precision", func(t *testing.T) {
		m := rawFixture(t)
		s := spans(m)[0].(map[string]any)
		s["attributes"] = append(
			s["attributes"].([]any),
			map[string]any{"key": "event.type", "value": map[string]any{"stringValue": "order.created"}},
		)
		s["events"] = []any{
			map[string]any{"name": "payment.succeeded", "timeUnixNano": "9999999999999999999"},
			map[string]any{"name": "stock.reserved", "timeUnixNano": "1"},
		}
		trace := parseRaw(t, m)
		first, second := trace.Events[1], trace.Events[2]
		equal(t, first.Type, "payment.succeeded")
		equal(t, first.Correlation["order.id"], "ORD-123")
		equal(t, first.Timestamp, "9999999999999999999")
		equal(t, second.Predecessors[0], first.ID)
	})
	t.Run("explicit span event references", func(t *testing.T) {
		m := rawFixture(t)
		s := spans(m)[0].(map[string]any)
		s["events"] = []any{map[string]any{"name": "published"}}
		id := s["traceId"].(string) + ":" + s["spanId"].(string) + ":event:0"
		last := spans(m)[3].(map[string]any)
		last["attributes"] = append(
			last["attributes"].([]any),
			map[string]any{
				"key": "porv.predecessors",
				"value": map[string]any{
					"arrayValue": map[string]any{"values": []any{map[string]any{"stringValue": id}}},
				},
			},
		)
		trace := parseRaw(t, m)
		found := false
		for _, p := range trace.Events[len(trace.Events)-1].Predecessors {
			found = found || p == id
		}
		equal(t, found, true)
	})
	t.Run("cross-trace uppercase links", func(t *testing.T) {
		m := rawFixture(t)
		ss := spans(m)
		s := ss[1].(map[string]any)
		s["traceId"] = "abcdefabcdefabcdefabcdefabcdefab"
		delete(s, "parentSpanId")
		ss[3].(map[string]any)["links"].([]any)[0].(map[string]any)["traceId"] = strings.ToUpper(s["traceId"].(string))
		equal(t, verification.Verify(p, parseRaw(t, m)).Status, verification.Valid)
	})
	t.Run("late parent events cannot order children", func(t *testing.T) {
		m := rawFixture(t)
		spans(m)[0].(map[string]any)["events"] = []any{map[string]any{"name": "late-parent-event"}}
		trace := parseRaw(t, m)
		equal(t, verification.NewCausalGraph(trace.Events).Reaches(trace.Events[1].ID, trace.Events[2].ID), false)
	})
	t.Run("malformed exports attributes duplicate IDs", func(t *testing.T) {
		cases := []any{
			map[string]any{},
			[]any{},
			map[string]any{"resourceSpans": "bad"},
			map[string]any{"events": []any{map[string]any{"id": "a"}}},
		}
		bad := rawFixture(t)
		spans(bad)[0].(map[string]any)["traceId"] = "bad"
		cases = append(cases, bad)
		duplicate := rawFixture(t)
		scope := duplicate["resourceSpans"].([]any)[0].(map[string]any)["scopeSpans"].([]any)[0].(map[string]any)
		scope["spans"] = append(spans(duplicate), spans(duplicate)[0])
		cases = append(cases, duplicate)
		attr := rawFixture(t)
		spans(attr)[0].(map[string]any)["attributes"] = []any{
			map[string]any{"key": "order.id", "value": map[string]any{"stringValue": 123}},
		}
		cases = append(cases, attr)
		e := map[string]any{"id": "a", "type": "x", "traceId": "t", "spanId": "s"}
		cases = append(cases, map[string]any{"events": []any{e, e}})
		for _, m := range cases {
			b, _ := json.Marshal(m)
			if _, err := traces.ParseTrace(b); err == nil {
				t.Fatalf("accepted malformed export: %s", b)
			}
		}
	})
}

func TestOTLPZeroCorrelation(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value map[string]any
		want  string
	}{
		{"integer negative zero", map[string]any{"intValue": json.Number("-0")}, "0"},
		{"integer zero", map[string]any{"intValue": json.Number("0")}, "0"},
		{"double negative zero", map[string]any{"doubleValue": json.Number("-0")}, "0"},
		{"string negative zero", map[string]any{"intValue": "-0"}, "-0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := rawFixture(t)
			for i, raw := range spans(m) {
				for _, attribute := range raw.(map[string]any)["attributes"].([]any) {
					entry := attribute.(map[string]any)
					if entry["key"] == "order.id" {
						entry["value"] = tc.value
						if i == 0 {
							entry["value"] = map[string]any{"stringValue": tc.want}
						}
					}
				}
			}
			trace := parseRaw(t, m)
			for _, event := range trace.Events {
				equal(t, event.Correlation["order.id"], tc.want)
			}
			result := verification.Verify(protocol(t), trace)
			equal(t, len(result.Workflows), 1)
			equal(t, result.Status, verification.Valid)
		})
	}
}
