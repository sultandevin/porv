package evaluation_test

import (
	"encoding/json"
	"testing"

	"porv/internal/evaluation"
	traces "porv/internal/trace"
	"porv/internal/verification"
)

func TestScaling(t *testing.T) {
	p := protocol(t)
	for _, name := range []string{"valid-concurrent", "invalid-missing-stock", "inconclusive-missing-telemetry"} {
		t.Run(name, func(t *testing.T) {
			original := fixture(t, name)
			snapshot, _ := json.Marshal(original)
			scaled, err := evaluation.ScaleTrace(original, 5)
			if err != nil {
				t.Fatal(err)
			}
			ids := map[string]bool{}
			for _, e := range scaled.Events {
				ids[e.ID] = true
			}
			equal(t, len(ids), len(original.Events)*5)
			result := verification.Verify(p, scaled)
			equal(t, result.Status, verification.Verify(p, original).Status)
			equal(t, len(result.Workflows), 5)
			for _, w := range result.Workflows {
				equal(t, w.Status, result.Status)
			}
			after, _ := json.Marshal(original)
			equal(t, string(after), string(snapshot))
		})
	}
	if _, err := evaluation.ScaleTrace(traces.Trace{}, 0); err == nil {
		t.Fatal("accepted zero copies")
	}
}
