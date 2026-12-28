package verification

import (
	traces "porv/internal/trace"
)

func orderingViolation(
	graph *CausalGraph,
	prerequisites []traces.Event,
	dependent traces.Event,
	ruleID, message string,
) Violation {
	unordered, later := []string{}, []string{}
	for _, e := range prerequisites {
		if graph.Reaches(dependent.ID, e.ID) {
			later = append(later, e.ID)
		} else if e.ID != dependent.ID {
			unordered = append(unordered, e.ID)
		}
	}
	sortStrings(unordered)
	sortStrings(later)
	return Violation{ruleID, "ordering", message, graph.ShortestBackwardPath(dependent.ID), &unordered, &later}
}
