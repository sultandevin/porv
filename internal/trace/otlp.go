package trace

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

var (
	hexID        = regexp.MustCompile(`^[0-9a-fA-F]+$`)
	digits       = regexp.MustCompile(`^\d+$`)
	signedDigits = regexp.MustCompile(`^-?\d+$`)
)

func otlpID(v any, length int) string {
	s := str(v, false)
	if len(s) != length || !hexID.MatchString(s) || strings.Trim(s, "0") == "" {
		fail("Invalid OTLP ID")
	}
	return strings.ToLower(s)
}

func timestamp(m map[string]any, k string) any {
	v, ok := m[k]
	if !ok {
		return nil
	}
	s := str(v, false)
	if !digits.MatchString(s) {
		fail("Invalid nanosecond timestamp")
	}
	return s
}
func dropped(m map[string]any, k string) bool { v, ok := m[k]; return ok && integer(v, false) > 0 }
func anyValue(v any) any {
	m := object(v)
	if len(m) != 1 {
		fail("OTLP AnyValue must contain exactly one value field")
	}
	for k, v := range m {
		switch k {
		case "stringValue", "bytesValue":
			return str(v, false)
		case "boolValue":
			return boolean(v)
		case "intValue":
			if s, ok := v.(string); ok {
				if !signedDigits.MatchString(s) {
					fail("Malformed OTLP intValue")
				}
				return s
			}
			f := number(v)
			if math.Trunc(f) != f || math.Abs(f) > 9007199254740991 {
				fail("Malformed OTLP intValue")
			}
			if f == 0 {
				return "0"
			}
			return strconv.FormatFloat(f, 'f', 0, 64)
		case "doubleValue":
			number(v)
			return v
		case "arrayValue":
			out := []any{}
			for _, x := range optArray(object(v), "values") {
				out = append(out, anyValue(x))
			}
			return out
		case "kvlistValue":
			return attributes(object(v), "values")
		default:
			fail("Unsupported or malformed OTLP AnyValue: %s", k)
		}
	}
	return nil
}

func attributes(m map[string]any, key string) map[string]any {
	out := map[string]any{}
	for _, v := range optArray(m, key) {
		entry := object(v)
		k := str(entry["key"], false)
		if _, ok := out[k]; ok {
			fail("Duplicate OTLP attribute: %s", k)
		}
		out[k] = anyValue(entry["value"])
	}
	return out
}

func merge(a, b map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}

func correlation(a map[string]any) map[string]string {
	out := map[string]string{}
	for k, v := range a {
		if s, ok := scalarString(v); ok {
			out[k] = s
		}
	}
	return out
}

func explicit(a map[string]any) []string {
	out := []string{}
	if v, ok := a["porv.predecessors"]; ok {
		for _, v := range array(v) {
			out = append(out, str(v, true))
		}
	}
	return out
}

func semanticType(name string, a map[string]any) string {
	for _, k := range []string{"event.type", "app.event.name"} {
		if v, ok := a[k]; ok && v != nil {
			return str(v, true)
		}
	}
	return name
}

func adaptOTLP(m map[string]any) Trace {
	t := Trace{Events: []Event{}, Issues: []string{}}
	if v, ok := m["porv"]; ok {
		t.Complete = boolean(object(v)["complete"])
	}
	for _, v := range array(m["resourceSpans"]) {
		resource := object(v)
		ra := map[string]any{}
		if v, ok := resource["resource"]; ok {
			r := object(v)
			ra = attributes(r, "attributes")
			if dropped(r, "droppedAttributesCount") {
				t.Issues = append(t.Issues, "OTLP resource reports dropped attributes")
			}
		}
		for _, v := range optArray(resource, "scopeSpans") {
			scope := object(v)
			for _, v := range optArray(scope, "spans") {
				span := object(v)
				traceID := otlpID(span["traceId"], 32)
				spanID := otlpID(span["spanId"], 16)
				id := traceID + ":" + spanID
				name := str(span["name"], true)
				start := timestamp(span, "startTimeUnixNano")
				timestamp(span, "endTimeUnixNano")
				sa := attributes(span, "attributes")
				merged := merge(ra, sa)
				predecessors := explicit(sa)
				var parent any
				if v, ok := span["parentSpanId"]; ok {
					parent = str(v, false)
					if parent != "" && parent != "0000000000000000" {
						parent = otlpID(v, 16)
						predecessors = append(predecessors, traceID+":"+parent.(string))
					}
				}
				links := optArray(span, "links")
				for _, v := range links {
					link := object(v)
					lt := otlpID(link["traceId"], 32)
					ls := otlpID(link["spanId"], 16)
					la := attributes(link, "attributes")
					if la["porv.causal"] == true {
						predecessors = append(predecessors, lt+":"+ls)
					} else {
						t.Issues = append(t.Issues, fmt.Sprintf("Span %s has a link without porv.causal=true; link direction is not asserted", id))
					}
					if dropped(link, "droppedAttributesCount") {
						t.Issues = append(t.Issues, fmt.Sprintf("Span %s reports dropped link attributes", id))
					}
				}
				// Validate every counter even when an earlier counter is nonzero.
				da, de, dl := dropped(
					span,
					"droppedAttributesCount",
				), dropped(
					span,
					"droppedEventsCount",
				), dropped(
					span,
					"droppedLinksCount",
				)
				if da || de || dl {
					t.Issues = append(t.Issues, fmt.Sprintf("Span %s reports dropped telemetry", id))
				}
				service := "unknown"
				if s, ok := ra["service.name"].(string); ok {
					service = s
				}
				a := merge(merged, map[string]any{"otel.links": links})
				if parent != nil {
					a["otel.parentSpanId"] = parent
				}
				t.Events = append(
					t.Events,
					Event{
						id,
						semanticType(name, merged),
						service,
						traceID,
						spanID,
						correlation(merged),
						a,
						start,
						predecessors,
					},
				)
				previous := id
				for i, v := range optArray(span, "events") {
					event := object(v)
					name := str(event["name"], true)
					ts := timestamp(event, "timeUnixNano")
					ea := attributes(event, "attributes")
					combined := merge(merged, ea)
					eid := fmt.Sprintf("%s:event:%d", id, i)
					if dropped(event, "droppedAttributesCount") {
						t.Issues = append(t.Issues, fmt.Sprintf("Event %s reports dropped attributes", eid))
					}
					t.Events = append(
						t.Events,
						Event{
							eid,
							semanticType(name, ea),
							service,
							traceID,
							spanID,
							correlation(combined),
							combined,
							ts,
							append([]string{previous}, explicit(ea)...),
						},
					)
					previous = eid
				}
			}
		}
	}
	assertUnique(t.Events)
	return t
}
