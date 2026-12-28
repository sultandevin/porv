// Package synth generates labeled synthetic workflow observations with a
// controlled poset width and acceptance class (experiments E1 to E3).
package synth

import (
	"fmt"
	"math"
	"math/rand"
	"sort"

	"porv/internal/workflow"
)

// Acceptance classes of a complete observation with respect to its model.
const (
	ClassAll   = "all"   // every linear extension is accepted (swap-invariant, compatible)
	ClassNone  = "none"  // no linear extension is accepted (incompatible)
	ClassMixed = "mixed" // some accepted, some rejected (compatible; search can matter)
)

type Spec struct {
	N, W, States int
	Class        string
	Density      float64 // expected cross-chain edges per node; 0 means 1.0
	Seed         int64
}

type Case struct {
	Spec     Spec
	Obs      *workflow.Observation
	DFA      *workflow.DFA
	Width    int
	Accepted float64
	Total    float64
	Label    workflow.Verdict
	Order    []int // the simulated execution order (a linear extension)
	Tries    int
}

// graph builds W service chains of total size N with random forward
// cross-chain edges. IDs are a random permutation so candidate order is not
// the generation order.
func graph(r *rand.Rand, n, w int, density float64) (*workflow.Observation, []int) {
	lengths := make([]int, w)
	for i := range lengths {
		lengths[i] = 1
	}
	for i := w; i < n; i++ {
		lengths[r.Intn(w)]++
	}
	// Random interleaving gives each node a global rank.
	labels := []int{}
	for c, l := range lengths {
		for i := 0; i < l; i++ {
			labels = append(labels, c)
		}
	}
	r.Shuffle(len(labels), func(i, j int) { labels[i], labels[j] = labels[j], labels[i] })
	perm := r.Perm(n) // rank -> node index
	ids := make([]string, n)
	for rank := 0; rank < n; rank++ {
		ids[perm[rank]] = fmt.Sprintf("e%03d", perm[rank])
	}
	o := &workflow.Observation{Key: "w", Complete: true, Nodes: make([]workflow.Node, n)}
	last := make([]int, w)
	for i := range last {
		last[i] = -1
	}
	chainOf := make([]int, n)
	p := density / float64(max(1, n-1))
	for rank := 0; rank < n; rank++ {
		v := perm[rank]
		c := labels[rank]
		chainOf[v] = c
		node := workflow.Node{ID: ids[v], Service: fmt.Sprintf("s%d", c), Symbol: 0}
		if last[c] >= 0 {
			node.Preds = append(node.Preds, last[c])
		}
		for earlier := 0; earlier < rank; earlier++ {
			u := perm[earlier]
			if chainOf[u] != c && r.Float64() < p {
				node.Preds = append(node.Preds, u)
			}
		}
		sort.Ints(node.Preds)
		last[c] = v
		o.Nodes[v] = node
	}
	return o, perm
}

// randomDFA is total over two symbols per service; accepting states are
// assigned afterwards to reach the requested class.
func randomDFA(r *rand.Rand, w, states int) *workflow.DFA {
	d := &workflow.DFA{}
	for c := 0; c < w; c++ {
		for _, x := range []string{"a", "b"} {
			d.Symbols = append(d.Symbols, fmt.Sprintf("%s%d", x, c))
			d.Owner = append(d.Owner, fmt.Sprintf("s%d", c))
			d.EventType = append(d.EventType, fmt.Sprintf("%s%d", x, c))
		}
	}
	for q := 0; q < states; q++ {
		d.States = append(d.States, fmt.Sprintf("q%d", q))
		row := make([]int, len(d.Symbols))
		for a := range row {
			row[a] = r.Intn(states)
		}
		d.Delta = append(d.Delta, row)
	}
	d.Accepting = make([]bool, states)
	return d
}

// Generate draws graphs and models until both the verified width and the
// acceptance class match the spec, up to maxTries attempts.
func Generate(s Spec, maxTries int) (*Case, error) {
	if s.W < 1 || s.N < s.W || s.States < 1 {
		return nil, fmt.Errorf("infeasible spec %+v", s)
	}
	if s.W == 1 && s.Class == ClassMixed {
		return nil, fmt.Errorf("width-one graphs have one extension; mixed is inapplicable")
	}
	density := s.Density
	if density == 0 {
		density = 1.0
	}
	r := rand.New(rand.NewSource(s.Seed))
	for try := 1; try <= maxTries; try++ {
		o, perm := graph(r, s.N, s.W, density)
		if o.Width() != s.W {
			// Too many cross edges collapse the width; retry sparser.
			density *= 0.97
			continue
		}
		d := randomDFA(r, s.W, s.States)
		for v := range o.Nodes {
			c := 0
			fmt.Sscanf(o.Nodes[v].Service, "s%d", &c)
			o.Nodes[v].Symbol = 2*c + r.Intn(2)
		}
		_, total, final := workflow.CountExtensions(o, d)
		reached, unreached := []int{}, []int{}
		for q, cnt := range final {
			if cnt > 0 {
				reached = append(reached, q)
			} else {
				unreached = append(unreached, q)
			}
		}
		var accept []int
		switch s.Class {
		case ClassAll:
			accept = reached
		case ClassNone:
			if len(unreached) == 0 {
				continue
			}
			accept = pick(r, unreached)
		case ClassMixed:
			if len(reached) < 2 {
				continue
			}
			r.Shuffle(len(reached), func(i, j int) { reached[i], reached[j] = reached[j], reached[i] })
			accept = reached[:1+r.Intn(len(reached)-1)]
		default:
			return nil, fmt.Errorf("unknown class %q", s.Class)
		}
		for _, q := range accept {
			d.Accepting[q] = true
		}
		accepted, total2, _ := workflow.CountExtensions(o, d)
		if total2 != total || math.IsNaN(accepted) {
			return nil, fmt.Errorf("inconsistent extension count")
		}
		label := workflow.Compatible
		if accepted == 0 {
			label = workflow.Incompatible
		}
		return &Case{
			Spec:     s,
			Obs:      o,
			DFA:      d,
			Width:    s.W,
			Accepted: accepted,
			Total:    total,
			Label:    label,
			Order:    append([]int{}, perm...),
			Tries:    try,
		}, nil
	}
	return nil, fmt.Errorf("no graph with width %d and class %s after %d tries", s.W, s.Class, maxTries)
}

func pick(r *rand.Rand, xs []int) []int {
	ys := append([]int{}, xs...)
	r.Shuffle(len(ys), func(i, j int) { ys[i], ys[j] = ys[j], ys[i] })
	return ys[:1+r.Intn(len(ys))]
}

// Clock assigns timestamps by simulating the execution order with
// exponential gaps (mean meanGap units) and a fixed offset per service.
// Service s0 is the reference clock. Bounds are |offset| + resolution.
type Clock struct {
	MeanGap    float64
	Offset     int64 // magnitude of the per-service shift; sign is random
	Resolution int64
}

func (c Clock) Apply(cs *Case, seed int64) map[string]int64 {
	r := rand.New(rand.NewSource(seed))
	offsets := map[string]int64{}
	bounds := map[string]int64{}
	now := 0.0
	for _, v := range cs.Order {
		now += r.ExpFloat64() * c.MeanGap
		n := &cs.Obs.Nodes[v]
		off, ok := offsets[n.Service]
		if !ok {
			if n.Service != "s0" && c.Offset != 0 {
				off = c.Offset
				if r.Intn(2) == 0 {
					off = -off
				}
			}
			offsets[n.Service] = off
			bounds[n.Service] = abs(off) + c.Resolution
		}
		jitter := int64(0)
		if c.Resolution > 0 {
			jitter = r.Int63n(2*c.Resolution+1) - c.Resolution
		}
		n.Time = int64(now) + off + jitter
		n.HasTime = true
	}
	return bounds
}

func abs(x int64) int64 {
	if x < 0 {
		return -x
	}
	return x
}
