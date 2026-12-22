package evaluation

import (
	"fmt"

	traces "porv/internal/trace"
)

func ScaleTrace(t traces.Trace, copies int) (traces.Trace, error) {
	if copies < 1 {
		return traces.Trace{}, fmt.Errorf("Copies must be positive")
	}
	out := traces.Trace{Events: []traces.Event{}, Complete: t.Complete, Issues: append([]string{}, t.Issues...)}
	for i := 0; i < copies; i++ {
		prefix := fmt.Sprintf("%d/", i)
		for _, e := range t.Events {
			e.ID = prefix + e.ID
			e.TraceID = prefix + e.TraceID
			e.SpanID = prefix + e.SpanID
			c := map[string]string{}
			for k, v := range e.Correlation {
				if v != "" {
					v = prefix + v
				}
				c[k] = v
			}
			e.Correlation = c
			ps := []string{}
			for _, id := range e.Predecessors {
				ps = append(ps, prefix+id)
			}
			e.Predecessors = ps
			out.Events = append(out.Events, e)
		}
	}
	return out, nil
}
