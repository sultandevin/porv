package protocol

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"
)

var decimalScalar = regexp.MustCompile(`^[-+]?[0-9]+$`)

var coreNumberScalar = regexp.MustCompile(
	`^(0o[0-7]+|0x[0-9a-fA-F]+|[-+]?(\.[0-9]+|[0-9]+\.[0-9]*|[0-9]+)([eE][-+]?[0-9]+)?|[-+]?\.(inf|Inf|INF)|\.(nan|NaN|NAN))$`,
)

// yaml.v3 also recognizes YAML 1.1 scalars. Preserve the original parser's
// YAML 1.2 core semantics before decoding, including nodes reached by aliases.
func normalizeScalar(n *yaml.Node) {
	if n.Kind != yaml.ScalarNode {
		return
	}
	if n.Tag == "!!int" || n.Tag == "!!float" {
		if decimalScalar.MatchString(n.Value) {
			negative := strings.HasPrefix(n.Value, "-")
			value := strings.TrimLeft(strings.TrimLeft(n.Value, "+-"), "0")
			if value == "" {
				value = "0"
			} else if negative {
				value = "-" + value
			}
			n.Value = value
		} else if n.Style&yaml.TaggedStyle == 0 && !coreNumberScalar.MatchString(n.Value) {
			n.Tag = "!!str"
		}
	} else if n.Tag == "!!timestamp" && n.Style&yaml.TaggedStyle == 0 {
		n.Tag = "!!str"
	}
}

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

func str(v any, nonempty bool) string {
	s, ok := v.(string)
	if !ok || nonempty && s == "" {
		fail("Expected %sstring", map[bool]string{true: "nonempty ", false: ""}[nonempty])
	}
	return s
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

func ParseProtocol(source string) (p Protocol, err error) {
	defer recoverInput(&err)
	var node yaml.Node
	d := yaml.NewDecoder(strings.NewReader(source))
	if e := d.Decode(&node); e != nil {
		return p, fmt.Errorf("Protocol YAML: %w", e)
	}
	var extra yaml.Node
	if e := d.Decode(&extra); e != io.EOF {
		return p, fmt.Errorf("Protocol YAML: expected one document")
	}
	// Reject cyclic aliases and bound alias expansion before decoding.
	aliases := 0
	stack := map[*yaml.Node]bool{}
	visits := 0
	var walk func(*yaml.Node)
	walk = func(n *yaml.Node) {
		visits++
		if visits > 100000 {
			fail("Protocol YAML: excessive expansion")
		}
		if stack[n] {
			fail("Protocol YAML: cyclic alias")
		}
		stack[n] = true
		defer delete(stack, n)
		normalizeScalar(n)
		if n.Kind == yaml.AliasNode {
			aliases++
			if aliases > 50 {
				fail("Protocol YAML: excessive aliases")
			}
			walk(n.Alias)
		}
		for _, c := range n.Content {
			walk(c)
		}
	}
	walk(&node)
	var raw any
	if e := node.Decode(&raw); e != nil {
		return p, fmt.Errorf("Protocol YAML: %w", e)
	}
	b, e := json.Marshal(raw)
	if e != nil {
		return p, fmt.Errorf("Protocol YAML: %w", e)
	}
	v, e := decodeJSON(b)
	if e != nil {
		return p, e
	}
	m := object(v)
	strict(m, "name", "correlation", "events", "rules")
	p.Name = str(m["name"], true)
	c := object(m["correlation"])
	strict(c, "attribute")
	p.Correlation.Attribute = str(c["attribute"], true)
	p.Events = map[string]EventMatch{}
	for alias, value := range object(m["events"]) {
		if alias == "" {
			fail("Empty event alias")
		}
		e := object(value)
		strict(e, "match")
		match := object(e["match"])
		strict(match, "name")
		em := EventMatch{}
		em.Match.Name = str(match["name"], true)
		p.Events[alias] = em
	}
	p.Rules = []Rule{}
	ids := map[string]bool{}
	rules := array(m["rules"])
	if len(rules) == 0 {
		fail("Protocol requires rules")
	}
	for _, value := range rules {
		m := object(value)
		r := Rule{ID: str(m["id"], true)}
		if ids[r.ID] {
			fail("Duplicate rule ID: %s", r.ID)
		}
		ids[r.ID] = true
		check := func(alias string) {
			if _, ok := p.Events[alias]; !ok {
				fail("Unknown event alias: %s", alias)
			}
		}
		if _, ok := m["before"]; ok {
			strict(m, "id", "before", "after")
			r.Before = str(m["before"], true)
			r.After = str(m["after"], true)
			check(r.Before)
			check(r.After)
		} else {
			strict(m, "id", "event", "max_occurrences")
			r.Event = str(m["event"], true)
			n := integer(m["max_occurrences"], true)
			r.MaxOccurrences = &n
			check(r.Event)
		}
		p.Rules = append(p.Rules, r)
	}
	return p, nil
}
