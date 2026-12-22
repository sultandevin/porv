// Package workflow implements existential workflow conformance: whether at
// least one linear extension of a causal partial order is accepted by a
// developer-defined DFA (proposal Bab III), plus the comparators and the
// independent oracles used to evaluate it.
package workflow

import (
	"fmt"
	"io"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

// SymbolDef maps one model symbol to a business event type and the service
// that owns it (its location in the sense of Weil-Kennedy et al.).
type SymbolDef struct {
	Event   string `yaml:"event"`
	Service string `yaml:"service"`
}

// Model is the YAML workflow specification (Listing 3.1).
type Model struct {
	Name        string               `yaml:"name"`
	Correlation string               `yaml:"correlation"`
	Initial     string               `yaml:"initial"`
	Accepting   []string             `yaml:"accepting"`
	Events      map[string]SymbolDef `yaml:"events"`
	Transitions [][3]string          `yaml:"transitions"`
}

// Epsilon labels context events that do not change the model state.
const Epsilon = -1

// DFA is a compiled, possibly partial, deterministic automaton. Symbols and
// states are dense integers; Delta[q][a] is -1 when undefined.
type DFA struct {
	States    []string
	Symbols   []string // symbol names, sorted
	Owner     []string // owning service per symbol
	EventType []string // business event type per symbol
	Initial   int
	Accepting []bool
	Delta     [][]int
}

// ParseModel reads and validates a workflow model.
func ParseModel(source string) (Model, error) {
	var m Model
	d := yaml.NewDecoder(strings.NewReader(source))
	d.KnownFields(true)
	if err := d.Decode(&m); err != nil {
		return m, fmt.Errorf("Model YAML: %w", err)
	}
	var extra yaml.Node
	if err := d.Decode(&extra); err != io.EOF {
		return m, fmt.Errorf("Model YAML: expected one document")
	}
	if m.Name == "" || m.Correlation == "" || m.Initial == "" {
		return m, fmt.Errorf("Model requires name, correlation and initial")
	}
	if len(m.Events) == 0 {
		return m, fmt.Errorf("Model requires events")
	}
	types := map[string]string{}
	for sym, def := range m.Events {
		if sym == "" || def.Event == "" || def.Service == "" {
			return m, fmt.Errorf("Symbol %q needs event and service", sym)
		}
		if other, ok := types[def.Event]; ok {
			return m, fmt.Errorf("Event type %s mapped to both %s and %s", def.Event, other, sym)
		}
		types[def.Event] = sym
	}
	if _, err := m.Compile(); err != nil {
		return m, err
	}
	return m, nil
}

// Compile turns a model into a DFA. Duplicate (state, symbol) pairs are
// rejected so the automaton stays deterministic.
func (m Model) Compile() (*DFA, error) {
	symbols := make([]string, 0, len(m.Events))
	for s := range m.Events {
		symbols = append(symbols, s)
	}
	sort.Strings(symbols)
	symIndex := map[string]int{}
	d := &DFA{Symbols: symbols}
	for i, s := range symbols {
		symIndex[s] = i
		d.Owner = append(d.Owner, m.Events[s].Service)
		d.EventType = append(d.EventType, m.Events[s].Event)
	}
	stateIndex := map[string]int{}
	state := func(name string) int {
		if i, ok := stateIndex[name]; ok {
			return i
		}
		stateIndex[name] = len(d.States)
		d.States = append(d.States, name)
		row := make([]int, len(symbols))
		for i := range row {
			row[i] = -1
		}
		d.Delta = append(d.Delta, row)
		return stateIndex[name]
	}
	d.Initial = state(m.Initial)
	for _, t := range m.Transitions {
		if t[0] == "" || t[1] == "" || t[2] == "" {
			return nil, fmt.Errorf("Transition needs [from, symbol, to]")
		}
		a, ok := symIndex[t[1]]
		if !ok {
			return nil, fmt.Errorf("Unknown symbol in transition: %s", t[1])
		}
		from, to := state(t[0]), state(t[2])
		if d.Delta[from][a] != -1 && d.Delta[from][a] != to {
			return nil, fmt.Errorf("Nondeterministic transition from %s on %s", t[0], t[1])
		}
		d.Delta[from][a] = to
	}
	accepting := map[string]bool{}
	for _, s := range m.Accepting {
		state(s)
		accepting[s] = true
	}
	if len(accepting) == 0 {
		return nil, fmt.Errorf("Model requires accepting states")
	}
	d.Accepting = make([]bool, len(d.States))
	for s := range accepting {
		d.Accepting[stateIndex[s]] = true
	}
	return d, nil
}

// SymbolOf returns the symbol index for a business event type, or Epsilon.
func (d *DFA) SymbolOf(eventType string) int {
	for i, t := range d.EventType {
		if t == eventType {
			return i
		}
	}
	return Epsilon
}

// Step applies a symbol; Epsilon leaves the state unchanged.
func (d *DFA) Step(q, a int) int {
	if a == Epsilon {
		return q
	}
	return d.Delta[q][a]
}

// Accepts runs one word.
func (d *DFA) Accepts(word []int) bool {
	q := d.Initial
	for _, a := range word {
		if q = d.Step(q, a); q < 0 {
			return false
		}
	}
	return d.Accepting[q]
}

// Project builds a DFA for Proj(P, keep): symbols outside keep become silent
// moves, and the resulting NFA is determinized by subset construction. The
// projected DFA keeps the original symbol indexing; symbols outside keep have
// no transitions and must not be fed to it.
func (d *DFA) Project(keep map[int]bool) *DFA {
	closure := func(set []bool) []bool {
		out := append([]bool{}, set...)
		stack := []int{}
		for q, in := range out {
			if in {
				stack = append(stack, q)
			}
		}
		for len(stack) > 0 {
			q := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			for a, to := range d.Delta[q] {
				if to >= 0 && !keep[a] && !out[to] {
					out[to] = true
					stack = append(stack, to)
				}
			}
		}
		return out
	}
	key := func(set []bool) string {
		b := make([]byte, len(set))
		for i, in := range set {
			if in {
				b[i] = '1'
			} else {
				b[i] = '0'
			}
		}
		return string(b)
	}
	p := &DFA{Symbols: d.Symbols, Owner: d.Owner, EventType: d.EventType}
	index := map[string]int{}
	sets := [][]bool{}
	add := func(set []bool) int {
		k := key(set)
		if i, ok := index[k]; ok {
			return i
		}
		index[k] = len(sets)
		sets = append(sets, set)
		p.States = append(p.States, k)
		acc := false
		for q, in := range set {
			acc = acc || in && d.Accepting[q]
		}
		p.Accepting = append(p.Accepting, acc)
		row := make([]int, len(d.Symbols))
		for i := range row {
			row[i] = -1
		}
		p.Delta = append(p.Delta, row)
		return index[k]
	}
	start := make([]bool, len(d.States))
	start[d.Initial] = true
	p.Initial = add(closure(start))
	for i := 0; i < len(sets); i++ {
		for a := range d.Symbols {
			if !keep[a] {
				continue
			}
			next := make([]bool, len(d.States))
			any := false
			for q, in := range sets[i] {
				if in && d.Delta[q][a] >= 0 {
					next[d.Delta[q][a]] = true
					any = true
				}
			}
			if any {
				p.Delta[i][a] = add(closure(next))
			}
		}
	}
	return p
}
