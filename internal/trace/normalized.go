package trace

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
)

type inputError struct{ message string }

func (e inputError) Error() string    { return e.message }
func fail(format string, args ...any) { panic(inputError{fmt.Sprintf(format, args...)}) }
func recoverInput(err *error) {
	if r := recover(); r != nil {
		if e, ok := r.(inputError); ok {
			*err = e
		} else {
			panic(r)
		}
	}
}

func object(v any) map[string]any {
	m, ok := v.(map[string]any)
	if !ok || m == nil {
		fail("Expected object")
	}
	return m
}

func array(v any) []any {
	a, ok := v.([]any)
	if !ok {
		fail("Expected array")
	}
	return a
}

func optArray(m map[string]any, k string) []any {
	v, ok := m[k]
	if !ok {
		return []any{}
	}
	return array(v)
}

func str(v any, nonempty bool) string {
	s, ok := v.(string)
	if !ok || nonempty && s == "" {
		fail("Expected %sstring", map[bool]string{true: "nonempty ", false: ""}[nonempty])
	}
	return s
}

func optionalString(m map[string]any, k, def string) string {
	v, ok := m[k]
	if !ok {
		return def
	}
	return str(v, false)
}

func boolean(v any) bool {
	b, ok := v.(bool)
	if !ok {
		fail("Expected boolean")
	}
	return b
}

func strict(m map[string]any, keys ...string) {
	allowed := map[string]bool{}
	for _, k := range keys {
		allowed[k] = true
	}
	for k := range m {
		if !allowed[k] {
			fail("Unknown field: %s", k)
		}
	}
}

func number(v any) float64 {
	n, ok := v.(json.Number)
	if !ok {
		fail("Expected number")
	}
	f, err := n.Float64()
	if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
		fail("Expected finite number")
	}
	return f
}

func integer(v any, safe bool) int64 {
	f := number(v)
	if f < 0 || math.Trunc(f) != f || safe && f > 9007199254740991 || f >= math.MaxInt64 {
		fail("Expected nonnegative integer")
	}
	return int64(f)
}

func decodeJSON(data []byte) (any, error) {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("Expected one JSON object")
	}
	return v, nil
}

func parseEvent(value any) Event {
	m := object(value)
	strict(m, "id", "type", "service", "traceId", "spanId", "correlation", "attributes", "timestamp", "predecessors")
	e := Event{
		ID:           str(m["id"], true),
		Type:         str(m["type"], true),
		Service:      optionalString(m, "service", "unknown"),
		TraceID:      str(m["traceId"], true),
		SpanID:       str(m["spanId"], true),
		Correlation:  map[string]string{},
		Attributes:   map[string]any{},
		Predecessors: []string{},
	}
	if v, ok := m["correlation"]; ok {
		for k, v := range object(v) {
			e.Correlation[k] = str(v, false)
		}
	}
	if v, ok := m["attributes"]; ok {
		e.Attributes = object(v)
	}
	if v, ok := m["timestamp"]; ok {
		switch v.(type) {
		case string:
		case json.Number:
			number(v)
		default:
			fail("Invalid timestamp")
		}
		e.Timestamp = v
	}
	for _, v := range optArray(m, "predecessors") {
		e.Predecessors = append(e.Predecessors, str(v, true))
	}
	return e
}

func assertUnique(events []Event) {
	seen := map[string]bool{}
	for _, e := range events {
		if seen[e.ID] {
			fail("Duplicate event ID: %s", e.ID)
		}
		seen[e.ID] = true
	}
}

func normalized(m map[string]any, allowIssues bool) Trace {
	if allowIssues {
		strict(m, "events", "complete", "issues")
	} else {
		strict(m, "events", "complete")
	}
	t := Trace{Events: []Event{}, Issues: []string{}}
	if v, ok := m["complete"]; ok {
		t.Complete = boolean(v)
	}
	for _, v := range array(m["events"]) {
		t.Events = append(t.Events, parseEvent(v))
	}
	assertUnique(t.Events)
	if allowIssues {
		for _, v := range optArray(m, "issues") {
			t.Issues = append(t.Issues, str(v, false))
		}
	}
	return t
}

func ParseTrace(data []byte) (t Trace, err error) {
	defer recoverInput(&err)
	v, err := decodeJSON(data)
	if err != nil {
		return t, err
	}
	m := object(v)
	if _, ok := m["events"]; ok {
		return normalized(m, false), nil
	}
	return adaptOTLP(m), nil
}

// ParseBenchmarkTrace accepts the normalized trace plus adapter evidence issues.
func ParseBenchmarkTrace(data []byte) (t Trace, err error) {
	defer recoverInput(&err)
	v, err := decodeJSON(data)
	if err != nil {
		return t, err
	}
	return normalized(object(v), true), nil
}

func scalarString(v any) (string, bool) {
	switch v := v.(type) {
	case string:
		return v, true
	case bool:
		return strconv.FormatBool(v), true
	case json.Number:
		f, err := v.Float64()
		if err != nil {
			return "", false
		}
		if f == 0 {
			return "0", true
		}
		if math.Abs(f) >= 1e-6 && math.Abs(f) < 1e21 {
			return strconv.FormatFloat(f, 'f', -1, 64), true
		}
		s := strconv.FormatFloat(f, 'e', -1, 64)
		parts := strings.Split(s, "e")
		exponent, _ := strconv.Atoi(parts[1])
		sign := ""
		if exponent >= 0 {
			sign = "+"
		}
		return parts[0] + "e" + sign + strconv.Itoa(exponent), true
	default:
		return "", false
	}
}
