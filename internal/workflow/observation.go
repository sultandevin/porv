package workflow

import (
	"encoding/json"
	"fmt"
	"math/bits"
	"sort"
	"strconv"

	traces "porv/internal/trace"
)

// Node is one normalized event in a workflow graph.
type Node struct {
	ID      string
	Service string
	Symbol  int   // model symbol index, or Epsilon for context events
	Time    int64 // timestamp in the trace's own unit (ns for OTLP)
	HasTime bool
	Preds   []int
}

// Observation is the causal graph G_w of one workflow plus its evidence gate.
// Nodes are sorted by ID so candidate order, witnesses and the deterministic
// topological comparator do not depend on export order.
type Observation struct {
	Key      string
	Nodes    []Node
	Complete bool
	Issues   []string
}

// Bitset is a fixed-size set of node indexes.
type Bitset []uint64

func NewBitset(n int) Bitset    { return make(Bitset, (n+63)/64) }
func (b Bitset) Has(i int) bool { return b[i/64]&(1<<(uint(i)%64)) != 0 }
func (b Bitset) Set(i int)      { b[i/64] |= 1 << (uint(i) % 64) }
func (b Bitset) Clear(i int)    { b[i/64] &^= 1 << (uint(i) % 64) }
func (b Bitset) Clone() Bitset  { return append(Bitset{}, b...) }
func (b Bitset) Or(o Bitset) {
	for i := range b {
		b[i] |= o[i]
	}
}

func (b Bitset) Count() (n int) {
	for _, w := range b {
		n += bits.OnesCount64(w)
	}
	return
}

// Succ returns successor lists.
func (o *Observation) Succ() [][]int {
	s := make([][]int, len(o.Nodes))
	for v, n := range o.Nodes {
		for _, p := range n.Preds {
			s[p] = append(s[p], v)
		}
	}
	return s
}

// TopoOrder returns a topological order (Kahn, smallest index first) or nil if
// the graph has a cycle.
func (o *Observation) TopoOrder() []int {
	n := len(o.Nodes)
	indeg := make([]int, n)
	for v := range o.Nodes {
		indeg[v] = len(o.Nodes[v].Preds)
	}
	succ := o.Succ()
	ready := []int{}
	for v := 0; v < n; v++ {
		if indeg[v] == 0 {
			ready = append(ready, v)
		}
	}
	order := make([]int, 0, n)
	for len(ready) > 0 {
		sort.Ints(ready)
		v := ready[0]
		ready = ready[1:]
		order = append(order, v)
		for _, w := range succ[v] {
			if indeg[w]--; indeg[w] == 0 {
				ready = append(ready, w)
			}
		}
	}
	if len(order) != n {
		return nil
	}
	return order
}

// Reach returns the strict reachability relation: reach[u].Has(v) iff u ≺ v.
// It returns nil for cyclic graphs.
func (o *Observation) Reach() []Bitset {
	order := o.TopoOrder()
	if order == nil {
		return nil
	}
	n := len(o.Nodes)
	reach := make([]Bitset, n)
	succ := o.Succ()
	for i := n - 1; i >= 0; i-- {
		u := order[i]
		reach[u] = NewBitset(n)
		for _, w := range succ[u] {
			reach[u].Set(w)
			reach[u].Or(reach[w])
		}
	}
	return reach
}

// Width is the size of the largest antichain of the reachability poset,
// computed as n minus a maximum matching in the comparability bipartite graph
// (Dilworth/Fulkerson). Returns -1 for cyclic graphs.
func (o *Observation) Width() int {
	reach := o.Reach()
	if reach == nil {
		return -1
	}
	n := len(o.Nodes)
	matchR := make([]int, n)
	for i := range matchR {
		matchR[i] = -1
	}
	var try func(u int, seen []bool) bool
	try = func(u int, seen []bool) bool {
		for v := 0; v < n; v++ {
			if reach[u].Has(v) && !seen[v] {
				seen[v] = true
				if matchR[v] < 0 || try(matchR[v], seen) {
					matchR[v] = u
					return true
				}
			}
		}
		return false
	}
	matching := 0
	for u := 0; u < n; u++ {
		if try(u, make([]bool, n)) {
			matching++
		}
	}
	return n - matching
}

// Gate returns a reason when the evidence does not allow a decision.
func (o *Observation) Gate() string {
	if len(o.Issues) > 0 {
		return "evidence: " + o.Issues[0]
	}
	if !o.Complete {
		return "evidence: completeness not established"
	}
	if o.TopoOrder() == nil {
		return "evidence: causal graph has a cycle"
	}
	return ""
}

func parseTime(v any) (int64, bool) {
	switch v := v.(type) {
	case string:
		t, err := strconv.ParseInt(v, 10, 64)
		return t, err == nil
	case json.Number:
		t, err := v.Int64()
		if err != nil {
			f, ferr := v.Float64()
			return int64(f), ferr == nil
		}
		return t, true
	case float64:
		return int64(v), true
	case int64:
		return v, true
	}
	return 0, false
}

// FromTrace groups normalized trace events into one observation per value of
// the model's correlation attribute. Events without the attribute are dropped
// unless they are business events, which makes every workflow inconclusive.
func FromTrace(d *DFA, correlation string, t traces.Trace) []Observation {
	groups := map[string][]traces.Event{}
	global := append([]string{}, t.Issues...)
	for _, e := range t.Events {
		key := e.Correlation[correlation]
		if key == "" {
			if d.SymbolOf(e.Type) != Epsilon {
				global = append(global, fmt.Sprintf("business event %s lacks %s", e.ID, correlation))
			}
			continue
		}
		groups[key] = append(groups[key], e)
	}
	keys := []string{}
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := []Observation{}
	for _, k := range keys {
		events := groups[k]
		sort.Slice(events, func(i, j int) bool { return events[i].ID < events[j].ID })
		index := map[string]int{}
		for i, e := range events {
			index[e.ID] = i
		}
		o := Observation{Key: k, Complete: t.Complete, Issues: append([]string{}, global...)}
		for _, e := range events {
			n := Node{ID: e.ID, Service: e.Service, Symbol: d.SymbolOf(e.Type)}
			n.Time, n.HasTime = parseTime(e.Timestamp)
			seen := map[int]bool{}
			for _, p := range e.Predecessors {
				i, ok := index[p]
				if !ok {
					o.Issues = append(o.Issues, fmt.Sprintf("unresolved reference %s -> %s", p, e.ID))
					continue
				}
				if !seen[i] {
					seen[i] = true
					n.Preds = append(n.Preds, i)
				}
			}
			sort.Ints(n.Preds)
			o.Nodes = append(o.Nodes, n)
		}
		sort.Strings(o.Issues)
		out = append(out, o)
	}
	return out
}
