package verification_test

import (
	"path/filepath"
	"strings"
	"testing"

	traces "porv/internal/trace"
	"porv/internal/verification"
)

func TestFixtureConformance(t *testing.T) {
	p := protocol(t)
	files, err := filepath.Glob("../../examples/checkout/traces/*.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		t.Run(filepath.Base(file), func(t *testing.T) {
			name := strings.TrimSuffix(filepath.Base(file), ".json")
			r := verification.Verify(p, fixture(t, name))
			equal(t, string(r.Status), strings.Split(name, "-")[0])
		})
	}
}

func TestEvidenceRules(t *testing.T) {
	p := protocol(t)
	t.Run("every dependent", func(t *testing.T) {
		trace := fixture(t, "valid-concurrent")
		e := trace.Events[3]
		e.ID = "e5"
		e.Predecessors = []string{}
		trace.Events = append(trace.Events, e)
		r := verification.Verify(p, trace)
		count := 0
		for _, v := range r.Workflows[0].Violations {
			if v.Kind == "ordering" {
				count++
			}
		}
		equal(t, count, 2)
	})
	t.Run("cross-workflow references", func(t *testing.T) {
		trace := fixture(t, "valid-concurrent")
		trace.Events[1].Correlation["order.id"] = "OTHER"
		equal(t, verification.Verify(p, trace).Status, verification.Inconclusive)
	})
	t.Run("incomplete duplicate proves violation", func(t *testing.T) {
		trace := fixture(t, "invalid-duplicate-shipment")
		trace.Complete = false
		equal(t, verification.Verify(p, trace).Status, verification.Invalid)
	})
	t.Run("absence needs completeness", func(t *testing.T) {
		trace := fixture(t, "invalid-missing-payment")
		out := []traces.Event{}
		for _, e := range trace.Events {
			if e.ID != "e2" {
				out = append(out, e)
			}
		}
		trace.Events = out
		equal(t, verification.Verify(p, trace).Status, verification.Invalid)
		trace.Complete = false
		equal(t, verification.Verify(p, trace).Status, verification.Inconclusive)
	})
	t.Run("empty export", func(t *testing.T) {
		equal(t, verification.Verify(p, traces.Trace{Complete: true}).Status, verification.Inconclusive)
	})
	t.Run("cycle cannot justify failure", func(t *testing.T) {
		equal(t, len(verification.Verify(p, fixture(t, "inconclusive-cycle")).Workflows[0].Violations), 0)
	})
	t.Run("event and rule permutation", func(t *testing.T) {
		trace := fixture(t, "invalid-missing-payment")
		original := verification.Verify(p, trace)
		for i, j := 0, len(trace.Events)-1; i < j; i, j = i+1, j-1 {
			trace.Events[i], trace.Events[j] = trace.Events[j], trace.Events[i]
		}
		for i, j := 0, len(p.Rules)-1; i < j; i, j = i+1, j-1 {
			p.Rules[i], p.Rules[j] = p.Rules[j], p.Rules[i]
		}
		equal(t, verification.Verify(p, trace), original)
	})
}
