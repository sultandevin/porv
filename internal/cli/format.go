package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"porv/internal/verification"
)

func JSON(value any, pretty bool) ([]byte, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if pretty {
		e.SetIndent("", "  ")
	}
	err := e.Encode(value)
	return b.Bytes(), err
}

func FormatResult(r verification.VerificationResult, format string) string {
	if format == "json" {
		b, _ := JSON(r, true)
		return string(b)
	}
	lines := []string{strings.ToUpper(string(r.Status)) + "  " + r.Protocol}
	for _, s := range r.Issues {
		lines = append(lines, "Evidence: "+s)
	}
	for _, w := range r.Workflows {
		lines = append(lines, "", strings.ToUpper(string(w.Status))+"  "+r.CorrelationAttribute+"="+w.CorrelationKey)
		for _, s := range w.Issues {
			lines = append(lines, "Evidence: "+s)
		}
		describe := func(ids []string) {
			for _, id := range ids {
				for _, e := range w.Events {
					if e.ID == id {
						lines = append(lines, fmt.Sprintf("  %s  %s  %s", id, e.Type, e.Service))
						break
					}
				}
			}
		}
		for _, v := range w.Violations {
			lines = append(lines, "Rule: "+v.RuleID, "Reason: "+v.Message, "Relevant events:")
			describe(v.WitnessEventIDs)
			if v.RelatedUnorderedEventIDs != nil && len(*v.RelatedUnorderedEventIDs) > 0 {
				lines = append(lines, "Related but unordered:")
				describe(*v.RelatedUnorderedEventIDs)
			}
			if v.RelatedLaterEventIDs != nil && len(*v.RelatedLaterEventIDs) > 0 {
				lines = append(lines, "Related but causally later:")
				describe(*v.RelatedLaterEventIDs)
			}
		}
	}
	return strings.Join(lines, "\n") + "\n"
}
