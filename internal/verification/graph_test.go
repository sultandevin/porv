package verification_test

import (
	"fmt"
	"os"
	"reflect"
	"testing"

	protocols "porv/internal/protocol"
	traces "porv/internal/trace"
	"porv/internal/verification"
)

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	return b
}

func equal(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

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

func fixture(t *testing.T, name string) traces.Trace {
	t.Helper()
	trace, e := traces.ParseTrace(mustRead(t, "../../examples/checkout/traces/"+name+".json"))
	if e != nil {
		t.Fatal(e)
	}
	return trace
}

func event(id string, parents ...string) traces.Event {
	return traces.Event{
		ID:           id,
		Type:         "intermediate",
		Service:      "s",
		TraceID:      "t",
		SpanID:       id,
		Correlation:  map[string]string{"order.id": "o"},
		Attributes:   map[string]any{},
		Predecessors: parents,
	}
}

func TestGraph(t *testing.T) {
	t.Run("reachability and shortest lexical path", func(t *testing.T) {
		g := verification.NewCausalGraph(
			[]traces.Event{event("a"), event("b", "a"), event("c", "a"), event("d", "c", "b")},
		)
		equal(t, g.Reaches("a", "d"), true)
		equal(t, g.Reaches("b", "c"), false)
		equal(t, g.Reaches("a", "a"), false)
		equal(t, g.HasCycle(), false)
		equal(t, g.ShortestBackwardPath("d"), []string{"a", "b", "d"})
	})
	t.Run("cycles self-loops missing references", func(t *testing.T) {
		equal(t, verification.NewCausalGraph([]traces.Event{event("a", "b"), event("b", "a")}).HasCycle(), true)
		equal(t, verification.NewCausalGraph([]traces.Event{event("a", "a")}).HasCycle(), true)
		equal(t, len(verification.NewCausalGraph([]traces.Event{event("a", "missing")}).Issues), 1)
	})
	t.Run("seeded DAGs against independent transitive closure", func(t *testing.T) {
		seed := uint32(147)
		random := func() float64 { seed = seed*1664525 + 1013904223; return float64(seed) / 4294967296 }
		for trial := 0; trial < 10; trial++ {
			const n = 35
			matrix := [n][n]bool{}
			events := []traces.Event{}
			for j := 0; j < n; j++ {
				parents := []string{}
				for i := 0; i < j; i++ {
					matrix[i][j] = random() < 0.12
					if matrix[i][j] {
						parents = append(parents, fmt.Sprint(i))
					}
				}
				events = append(events, event(fmt.Sprint(j), parents...))
			}
			for k := 0; k < n; k++ {
				for i := 0; i < n; i++ {
					for j := 0; j < n; j++ {
						matrix[i][j] = matrix[i][j] || matrix[i][k] && matrix[k][j]
					}
				}
			}
			g := verification.NewCausalGraph(events)
			equal(t, g.HasCycle(), false)
			for i := 0; i < n; i++ {
				for j := 0; j < n; j++ {
					equal(t, g.Reaches(fmt.Sprint(i), fmt.Sprint(j)), matrix[i][j])
				}
			}
		}
	})
	t.Run("12000-event chain", func(t *testing.T) {
		events := []traces.Event{event("0")}
		for i := 1; i < 12000; i++ {
			events = append(events, event(fmt.Sprint(i), fmt.Sprint(i-1)))
		}
		g := verification.NewCausalGraph(events)
		equal(t, g.HasCycle(), false)
		equal(t, g.Reaches("0", "11999"), true)
		equal(t, len(g.ShortestBackwardPath("11999")), 12000)
	})
	t.Run("UTF16 ordering", func(t *testing.T) { equal(t, verification.Less("😀", "\ue000"), true) })
}
