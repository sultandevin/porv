package workflow

import (
	"encoding/binary"
	"sort"
	"time"
)

type Verdict string

const (
	Compatible   Verdict = "compatible"
	Incompatible Verdict = "incompatible"
	Inconclusive Verdict = "inconclusive"
)

// Limits bound one search. The first limit reached stops it with an
// inconclusive verdict, never with a rejection.
type Limits struct {
	MaxConfigs int
	Timeout    time.Duration
}

// DefaultLimits are the prospective targets in Bab III: 10 s or 10^6
// configurations per workflow.
var DefaultLimits = Limits{MaxConfigs: 1_000_000, Timeout: 10 * time.Second}

type Result struct {
	Verdict        Verdict  `json:"verdict"`
	Reason         string   `json:"reason"`
	Witness        []string `json:"witness,omitempty"`
	Configurations int      `json:"configurations"`
	LocalService   string   `json:"localService,omitempty"`
}

// poset is the minimal input of the search core.
type poset struct {
	preds  [][]int
	labels []int
}

type searcher struct {
	p         poset
	d         *DFA
	lim       Limits
	deadline  time.Time
	succ      [][]int
	remaining []int
	set       Bitset
	path      []int
	small     map[uint64]struct{} // n <= 58: set bits | state << 58
	large     map[string]struct{}
	configs   int
	cutoff    string
}

func (s *searcher) seen(q int) bool {
	if s.small != nil {
		k := s.set[0] | uint64(q)<<58
		if _, ok := s.small[k]; ok {
			return true
		}
		s.small[k] = struct{}{}
		return false
	}
	b := make([]byte, 8*len(s.set)+4)
	for i, w := range s.set {
		binary.LittleEndian.PutUint64(b[8*i:], w)
	}
	binary.LittleEndian.PutUint32(b[8*len(s.set):], uint32(q))
	k := string(b)
	if _, ok := s.large[k]; ok {
		return true
	}
	s.large[k] = struct{}{}
	return false
}

func (s *searcher) dfs(q int) bool {
	if s.seen(q) {
		return false
	}
	s.configs++
	if s.configs > s.lim.MaxConfigs {
		s.cutoff = "resource: configuration limit"
		return false
	}
	if s.configs&4095 == 0 && s.lim.Timeout > 0 && time.Now().After(s.deadline) {
		s.cutoff = "resource: time limit"
		return false
	}
	n := len(s.p.labels)
	if len(s.path) == n {
		return s.d.Accepting[q]
	}
	for v := 0; v < n; v++ {
		if s.set.Has(v) || s.remaining[v] != 0 {
			continue
		}
		q2 := s.d.Step(q, s.p.labels[v])
		if q2 < 0 {
			continue
		}
		s.set.Set(v)
		for _, w := range s.succ[v] {
			s.remaining[w]--
		}
		s.path = append(s.path, v)
		if s.dfs(q2) {
			return true
		}
		if s.cutoff != "" {
			return false
		}
		s.path = s.path[:len(s.path)-1]
		for _, w := range s.succ[v] {
			s.remaining[w]++
		}
		s.set.Clear(v)
	}
	return false
}

// search explores configurations (S, q) depth-first in ascending node order,
// memoizing dead ends. It returns the first accepted linear extension found.
func search(p poset, d *DFA, lim Limits) (found bool, witness []int, configs int, cutoff string) {
	n := len(p.labels)
	s := &searcher{p: p, d: d, lim: lim, set: NewBitset(n), remaining: make([]int, n), succ: make([][]int, n)}
	if lim.MaxConfigs <= 0 {
		s.lim.MaxConfigs = int(^uint(0) >> 1)
	}
	s.deadline = time.Now().Add(lim.Timeout)
	for v, ps := range p.preds {
		s.remaining[v] = len(ps)
		for _, u := range ps {
			s.succ[u] = append(s.succ[u], v)
		}
	}
	if n <= 58 && len(d.States) < 32 {
		s.small = map[uint64]struct{}{}
		if n == 0 {
			s.set = Bitset{0}
		}
	} else {
		s.large = map[string]struct{}{}
	}
	ok := s.dfs(d.Initial)
	if ok {
		return true, append([]int{}, s.path...), s.configs, ""
	}
	return false, nil, s.configs, s.cutoff
}

func fullPoset(o *Observation) poset {
	p := poset{preds: make([][]int, len(o.Nodes)), labels: make([]int, len(o.Nodes))}
	for v, n := range o.Nodes {
		p.preds[v] = n.Preds
		p.labels[v] = n.Symbol
	}
	return p
}

// Projections caches Proj(P, Σ_ℓ) per owning service.
type Projections map[string]*DFA

func NewProjections(d *DFA) Projections {
	owned := map[string]map[int]bool{}
	for a, svc := range d.Owner {
		if owned[svc] == nil {
			owned[svc] = map[int]bool{}
		}
		owned[svc][a] = true
	}
	p := Projections{}
	for svc, keep := range owned {
		p[svc] = d.Project(keep)
	}
	return p
}

// Options select the main verifier's variants.
type Options struct {
	Limits      Limits
	LocalCheck  bool
	Projections Projections // required when LocalCheck is set
}

// localCheck runs the semi-centralized local step: each service's business
// events, ordered by induced reachability, must have an order accepted by the
// projected DFA. A rejection is sound for the global question.
func localCheck(o *Observation, d *DFA, proj Projections, reach []Bitset, lim Limits) (service string, configs int) {
	services := make([]string, 0, len(proj))
	for s := range proj {
		services = append(services, s)
	}
	sort.Strings(services)
	for _, svc := range services {
		pd := proj[svc]
		members := []int{}
		for v, n := range o.Nodes {
			if n.Symbol != Epsilon && d.Owner[n.Symbol] == svc {
				members = append(members, v)
			}
		}
		p := poset{preds: make([][]int, len(members)), labels: make([]int, len(members))}
		for i, v := range members {
			p.labels[i] = o.Nodes[v].Symbol
			for j, u := range members {
				if reach[u].Has(v) {
					p.preds[i] = append(p.preds[i], j)
				}
			}
		}
		found, _, c, cutoff := search(p, pd, lim)
		configs += c
		if !found && cutoff == "" {
			return svc, configs
		}
	}
	return "", configs
}

// Check is the main verifier: existential conformance with an optional local
// per-service check first.
func Check(o *Observation, d *DFA, opt Options) Result {
	if reason := o.Gate(); reason != "" {
		return Result{Verdict: Inconclusive, Reason: reason}
	}
	configs := 0
	if opt.LocalCheck {
		proj := opt.Projections
		if proj == nil {
			proj = NewProjections(d)
		}
		svc, c := localCheck(o, d, proj, o.Reach(), opt.Limits)
		configs += c
		if svc != "" {
			return Result{
				Verdict:        Incompatible,
				Reason:         "local: no order of " + svc + " events is accepted by its projection",
				Configurations: configs,
				LocalService:   svc,
			}
		}
	}
	found, w, c, cutoff := search(fullPoset(o), d, opt.Limits)
	configs += c
	switch {
	case found:
		ids := make([]string, len(w))
		for i, v := range w {
			ids[i] = o.Nodes[v].ID
		}
		return Result{Verdict: Compatible, Reason: "witness found", Witness: ids, Configurations: configs}
	case cutoff != "":
		return Result{Verdict: Inconclusive, Reason: cutoff, Configurations: configs}
	default:
		return Result{
			Verdict:        Incompatible,
			Reason:         "exhaustive: no causally compatible order is accepted",
			Configurations: configs,
		}
	}
}
