package workflow

import "sort"

// Multitrace is the Weil-Kennedy centralized comparator: the same search with
// every cross-service edge removed, so only local execution order remains.
func Multitrace(o *Observation, d *DFA, lim Limits) Result {
	if reason := o.Gate(); reason != "" {
		return Result{Verdict: Inconclusive, Reason: reason}
	}
	local := *o
	local.Nodes = make([]Node, len(o.Nodes))
	for v, n := range o.Nodes {
		n.Preds = nil
		for _, u := range o.Nodes[v].Preds {
			if o.Nodes[u].Service == n.Service {
				n.Preds = append(n.Preds, u)
			}
		}
		local.Nodes[v] = n
	}
	return Check(&local, d, Options{Limits: lim})
}

func wordResult(o *Observation, d *DFA, order []int, reason string) Result {
	word := []int{}
	ids := []string{}
	for _, v := range order {
		if o.Nodes[v].Symbol != Epsilon {
			word = append(word, o.Nodes[v].Symbol)
		}
		ids = append(ids, o.Nodes[v].ID)
	}
	if d.Accepts(word) {
		return Result{Verdict: Compatible, Reason: reason, Witness: ids}
	}
	return Result{Verdict: Incompatible, Reason: reason + "; the single order is rejected"}
}

// Topological runs one deterministic topological order (Kahn, smallest ID
// first) on the same causal graph and does not try alternatives.
func Topological(o *Observation, d *DFA) Result {
	if reason := o.Gate(); reason != "" {
		return Result{Verdict: Inconclusive, Reason: reason}
	}
	return wordResult(o, d, o.TopoOrder(), "deterministic topological order")
}

func business(o *Observation) []int {
	out := []int{}
	for v, n := range o.Nodes {
		if n.Symbol != Epsilon {
			out = append(out, v)
		}
	}
	return out
}

// Timestamp sorts business events by physical timestamp (ties by ID) and runs
// that one word. It ignores the causal graph and never repairs the order.
func Timestamp(o *Observation, d *DFA) Result {
	if reason := o.Gate(); reason != "" {
		return Result{Verdict: Inconclusive, Reason: reason}
	}
	ev := business(o)
	for _, v := range ev {
		if !o.Nodes[v].HasTime {
			return Result{Verdict: Inconclusive, Reason: "timestamp missing on " + o.Nodes[v].ID}
		}
	}
	sort.SliceStable(ev, func(i, j int) bool {
		a, b := o.Nodes[ev[i]], o.Nodes[ev[j]]
		if a.Time != b.Time {
			return a.Time < b.Time
		}
		return a.ID < b.ID
	})
	r := wordResult(o, d, ev, "raw timestamp order")
	if contradicts(o, ev) {
		r.Reason += "; contradicts a recorded causal edge"
	}
	return r
}

func contradicts(o *Observation, order []int) bool {
	reach := o.Reach()
	pos := make([]int, len(o.Nodes))
	for i := range pos {
		pos[i] = -1
	}
	for i, v := range order {
		pos[v] = i
	}
	for _, u := range order {
		for _, v := range order {
			if reach[u].Has(v) && pos[u] > pos[v] {
				return true
			}
		}
	}
	return false
}

// Interval is the conservative timestamp comparator. Each business event e has
// interval [t_e - k·ε_e, t_e + k·ε_e]; it decides only when the intervals fix
// one total order, otherwise it abstains.
func Interval(o *Observation, d *DFA, bound func(Node) (int64, bool), k float64) Result {
	if reason := o.Gate(); reason != "" {
		return Result{Verdict: Inconclusive, Reason: reason}
	}
	ev := business(o)
	eps := make([]float64, len(o.Nodes))
	for _, v := range ev {
		n := o.Nodes[v]
		b, ok := bound(n)
		if !n.HasTime || !ok {
			return Result{Verdict: Inconclusive, Reason: "interval: timestamp or clock bound missing on " + n.ID}
		}
		eps[v] = k * float64(b)
	}
	sort.SliceStable(ev, func(i, j int) bool {
		a, b := o.Nodes[ev[i]], o.Nodes[ev[j]]
		if a.Time != b.Time {
			return a.Time < b.Time
		}
		return a.ID < b.ID
	})
	for i := 0; i+1 < len(ev); i++ {
		a, b := ev[i], ev[i+1]
		if !(float64(o.Nodes[a].Time)+eps[a] < float64(o.Nodes[b].Time)-eps[b]) {
			return Result{
				Verdict: Inconclusive,
				Reason:  "interval: order of " + o.Nodes[a].ID + " and " + o.Nodes[b].ID + " is ambiguous",
			}
		}
	}
	return wordResult(o, d, ev, "interval timestamp order")
}
