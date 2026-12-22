package verification_test

import (
	"testing"

	"porv/internal/verification"
)

func TestCounterexamples(t *testing.T) {
	p := protocol(t)
	t.Run("ordering slice", func(t *testing.T) {
		r := verification.Verify(p, fixture(t, "invalid-missing-payment"))
		v := r.Workflows[0].Violations[0]
		equal(t, v.WitnessEventIDs, []string{"e1", "e3", "e4"})
		equal(t, *v.RelatedUnorderedEventIDs, []string{"e2"})

	})
	t.Run("occurrence only limit plus one", func(t *testing.T) {
		r := verification.Verify(p, fixture(t, "invalid-duplicate-shipment"))
		equal(t, r.Workflows[0].Violations[0].WitnessEventIDs, []string{"e4", "e5"})
	})
	t.Run("later prerequisites", func(t *testing.T) {
		trace := fixture(t, "invalid-missing-payment")
		trace.Events[1].Predecessors = []string{"e4"}
		v := verification.Verify(p, trace).Workflows[0].Violations[0]
		equal(t, *v.RelatedUnorderedEventIDs, []string{})
		equal(t, *v.RelatedLaterEventIDs, []string{"e2"})
	})
}
