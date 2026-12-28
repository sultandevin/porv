package verification

import (
	"fmt"
	"sort"

	protocols "porv/internal/protocol"
	traces "porv/internal/trace"
)

type Status string

const (
	Valid        Status = "valid"
	Invalid      Status = "invalid"
	Inconclusive Status = "inconclusive"
)

type Violation struct {
	RuleID                   string    `json:"ruleId"`
	Kind                     string    `json:"kind"`
	Message                  string    `json:"message"`
	WitnessEventIDs          []string  `json:"witnessEventIds"`
	RelatedUnorderedEventIDs *[]string `json:"relatedUnorderedEventIds,omitempty"`
	RelatedLaterEventIDs     *[]string `json:"relatedLaterEventIds,omitempty"`
}
type EventSummary struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Service string `json:"service"`
}
type WorkflowResult struct {
	CorrelationKey string         `json:"correlationKey"`
	Status         Status         `json:"status"`
	Issues         []string       `json:"issues"`
	Violations     []Violation    `json:"violations"`
	Events         []EventSummary `json:"events"`
}
type VerificationResult struct {
	Status               Status           `json:"status"`
	Protocol             string           `json:"protocol"`
	CorrelationAttribute string           `json:"correlationAttribute"`
	Issues               []string         `json:"issues"`
	Workflows            []WorkflowResult `json:"workflows"`
}

func Verify(p protocols.Protocol, t traces.Trace) VerificationResult {
	attribute := p.Correlation.Attribute
	relevant := map[string]bool{}
	groups := map[string][]traces.Event{}
	issues := append([]string{}, t.Issues...)
	for _, e := range p.Events {
		relevant[e.Match.Name] = true
	}
	for _, e := range t.Events {
		key := e.Correlation[attribute]
		if key == "" {
			if relevant[e.Type] {
				issues = append(
					issues,
					fmt.Sprintf("Relevant event %s lacks correlation attribute %s", e.ID, attribute),
				)
			}
			continue
		}
		groups[key] = append(groups[key], e)
	}
	keys := []string{}
	for k := range groups {
		keys = append(keys, k)
	}
	sortStrings(keys)
	rules := append([]protocols.Rule{}, p.Rules...)
	sort.Slice(rules, func(i, j int) bool { return Less(rules[i].ID, rules[j].ID) })
	workflows := []WorkflowResult{}
	for _, key := range keys {
		events := groups[key]
		sort.Slice(events, func(i, j int) bool { return Less(events[i].ID, events[j].ID) })
		matched := false
		for _, e := range events {
			matched = matched || relevant[e.Type]
		}
		if !matched {
			continue
		}
		graph := NewCausalGraph(events)
		local := append([]string{}, graph.Issues...)
		violations := []Violation{}
		cycle := graph.HasCycle()
		if cycle {
			local = append(local, "Causal graph contains a cycle")
		}
		trustworthy := !cycle && len(local) == 0 && len(issues) == 0
		match := func(alias string) []traces.Event {
			out := []traces.Event{}
			for _, e := range events {
				if e.Type == p.Events[alias].Match.Name {
					out = append(out, e)
				}
			}
			return out
		}
		for _, rule := range rules {
			if rule.Before != "" {
				if !trustworthy {
					continue
				}
				prerequisites := match(rule.Before)
				for _, dependent := range match(rule.After) {
					found := false
					for _, e := range prerequisites {
						if graph.Reaches(e.ID, dependent.ID) {
							found = true
							break
						}
					}
					if found {
						continue
					}
					message := fmt.Sprintf(
						"%s (%s) has no causal predecessor matching %s",
						dependent.Type,
						dependent.ID,
						p.Events[rule.Before].Match.Name,
					)
					if !t.Complete {
						local = append(local, message+"; causal evidence is not declared complete")
						continue
					}
					violations = append(
						violations,
						orderingViolation(graph, prerequisites, dependent, rule.ID, message),
					)
				}
			} else {
				matches := match(rule.Event)
				limit := *rule.MaxOccurrences
				if int64(len(matches)) > limit {
					ids := []string{}
					for _, e := range matches[:int(limit)+1] {
						ids = append(ids, e.ID)
					}
					violations = append(violations, Violation{RuleID: rule.ID, Kind: "occurrence", Message: fmt.Sprintf("%s occurred %d times; maximum is %d", p.Events[rule.Event].Match.Name, len(matches), limit), WitnessEventIDs: ids})
				} else if !t.Complete {
					local = append(local, fmt.Sprintf("Rule %s: an incomplete export cannot prove the maximum occurrence bound", rule.ID))
				}
			}
		}
		used := map[string]bool{}
		for _, v := range violations {
			for _, id := range v.WitnessEventIDs {
				used[id] = true
			}
			for _, ids := range []*[]string{v.RelatedUnorderedEventIDs, v.RelatedLaterEventIDs} {
				if ids != nil {
					for _, id := range *ids {
						used[id] = true
					}
				}
			}
		}
		summaries := []EventSummary{}
		for _, e := range events {
			if used[e.ID] {
				summaries = append(summaries, EventSummary{e.ID, e.Type, e.Service})
			}
		}
		status := Valid
		if len(violations) > 0 {
			status = Invalid
		} else if len(local) > 0 || len(issues) > 0 {
			status = Inconclusive
		}
		workflows = append(workflows, WorkflowResult{key, status, uniqueSorted(local), violations, summaries})
	}
	if len(workflows) == 0 {
		issues = append(issues, "No correlated protocol events found")
	}
	status := Valid
	if len(issues) > 0 {
		status = Inconclusive
	}
	for _, w := range workflows {
		if w.Status == Invalid {
			status = Invalid
			break
		}
		if w.Status == Inconclusive {
			status = Inconclusive
		}
	}
	return VerificationResult{status, p.Name, attribute, uniqueSorted(issues), workflows}
}
