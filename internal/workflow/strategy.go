package workflow

import "strconv"

// Strategy is one way to decide conformance, under the name used in the
// experiment CSV files.
type Strategy struct {
	Name string
	K    string // interval multiplier; empty for every other strategy
	Run  func() Result
}

// UntimedStrategies returns the strategies that ignore timestamps.
func UntimedStrategies(o *Observation, d *DFA, proj Projections, lim Limits) []Strategy {
	return []Strategy{
		{Name: "existential", Run: func() Result {
			return Check(o, d, Options{Limits: lim, LocalCheck: true, Projections: proj})
		}},
		{Name: "existential_nolocal", Run: func() Result { return Check(o, d, Options{Limits: lim}) }},
		{Name: "multitrace", Run: func() Result { return Multitrace(o, d, lim) }},
		{Name: "topological", Run: func() Result { return Topological(o, d) }},
	}
}

// TimedStrategies returns the strategies that read timestamps: the raw
// timestamp order, then one interval comparator per multiplier in ks.
func TimedStrategies(o *Observation, d *DFA, bound func(Node) (int64, bool), ks []float64) []Strategy {
	out := []Strategy{{Name: "timestamp", Run: func() Result { return Timestamp(o, d) }}}
	for _, k := range ks {
		out = append(out, Strategy{
			Name: "interval",
			K:    strconv.FormatFloat(k, 'f', -1, 64),
			Run:  func() Result { return Interval(o, d, bound, k) },
		})
	}
	return out
}
