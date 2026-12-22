package workflow

// The oracles below label observations without the memoized search under
// evaluation. EnumerateOrders is the small-graph oracle required by Bab III;
// CountExtensions is a forward dynamic program over order ideals used to label
// and classify larger synthetic graphs.

// EnumerateOrders walks every linear extension with no memoization and counts
// how many are accepted. complete is false when maxOrders was reached first.
func EnumerateOrders(o *Observation, d *DFA, maxOrders int64) (accepted, total int64, complete bool) {
	n := len(o.Nodes)
	used := make([]bool, n)
	word := make([]int, 0, n)
	var walk func() bool
	walk = func() bool {
		if len(word) == n {
			total++
			if d.Accepts(word) {
				accepted++
			}
			return total < maxOrders
		}
		for v := 0; v < n; v++ {
			if used[v] {
				continue
			}
			ready := true
			for _, u := range o.Nodes[v].Preds {
				ready = ready && used[u]
			}
			if !ready {
				continue
			}
			used[v] = true
			word = append(word, o.Nodes[v].Symbol)
			ok := walk()
			word = word[:len(word)-1]
			used[v] = false
			if !ok {
				return false
			}
		}
		return true
	}
	complete = walk()
	return accepted, total, complete
}

// CountExtensions counts all linear extensions and the accepted ones by a
// breadth-first dynamic program over order ideals. Counts are float64, exact
// below 2^53, which covers every main-profile cell (n <= 20).
func CountExtensions(o *Observation, d *DFA) (accepted, total float64, finalStates []float64) {
	n := len(o.Nodes)
	nq := len(d.States)
	type entry struct {
		set    Bitset
		counts []float64 // per DFA state
		paths  float64   // all extensions of this prefix, ignoring the DFA
	}
	key := func(b Bitset) string {
		s := make([]byte, 8*len(b))
		for i, w := range b {
			for j := 0; j < 8; j++ {
				s[8*i+j] = byte(w >> (8 * j))
			}
		}
		return string(s)
	}
	start := entry{set: NewBitset(n), counts: make([]float64, nq), paths: 1}
	start.counts[d.Initial] = 1
	level := map[string]*entry{key(start.set): &start}
	for size := 0; size < n; size++ {
		next := map[string]*entry{}
		for _, e := range level {
			for v := 0; v < n; v++ {
				if e.set.Has(v) {
					continue
				}
				ready := true
				for _, u := range o.Nodes[v].Preds {
					ready = ready && e.set.Has(u)
				}
				if !ready {
					continue
				}
				s := e.set.Clone()
				s.Set(v)
				k := key(s)
				t := next[k]
				if t == nil {
					t = &entry{set: s, counts: make([]float64, nq)}
					next[k] = t
				}
				t.paths += e.paths
				for q, c := range e.counts {
					if c == 0 {
						continue
					}
					if q2 := d.Step(q, o.Nodes[v].Symbol); q2 >= 0 {
						t.counts[q2] += c
					}
				}
			}
		}
		level = next
	}
	finalStates = make([]float64, nq)
	for _, e := range level {
		total += e.paths
		for q, c := range e.counts {
			finalStates[q] += c
			if d.Accepting[q] {
				accepted += c
			}
		}
	}
	return accepted, total, finalStates
}
