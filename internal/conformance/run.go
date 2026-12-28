// Package conformance runs the synthetic conformance experiments: the
// small-graph correctness suite (E1), paired strategy decisions (E2) and
// width-controlled scaling (E3). It writes raw CSV for the analysis scripts.
package conformance

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"time"

	"porv/internal/synth"
	"porv/internal/workflow"
)

type Manifest struct {
	Version  string    `json:"version"`
	Seed     int64     `json:"seed"`
	Units    int       `json:"units"`
	N        []int     `json:"n"`
	W        []int     `json:"w"`
	States   int       `json:"states"`
	Classes  []string  `json:"classes"`
	Density  float64   `json:"density"`
	MaxTries int       `json:"maxTries"`
	Clock    ClockSpec `json:"clock"`
	K        []float64 `json:"intervalK"`
	Limits   struct {
		MaxConfigs int `json:"maxConfigs"`
		TimeoutMs  int `json:"timeoutMs"`
	} `json:"limits"`
	Timing struct {
		Warmup int `json:"warmup"`
		Reps   int `json:"reps"`
	} `json:"timing"`
	Suite struct {
		NMax         int `json:"nMax"`
		SeedsPerCell int `json:"seedsPerCell"`
		States       int `json:"states"`
	} `json:"suite"`
}

type ClockSpec struct {
	MeanGap    float64 `json:"meanGap"`
	Resolution int64   `json:"resolution"`
	Offsets    []int64 `json:"offsets"`
	Unit       string  `json:"unit"`
}

func LoadManifest(path string) (Manifest, error) {
	var m Manifest
	b, err := os.ReadFile(path)
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return m, fmt.Errorf("manifest: %w", err)
	}
	if m.Units < 1 || m.States < 1 || len(m.N) == 0 || len(m.W) == 0 || len(m.Classes) == 0 {
		return m, fmt.Errorf("manifest: units, states, n, w and classes are required")
	}
	if m.MaxTries == 0 {
		m.MaxTries = 5000
	}
	return m, nil
}

func (m Manifest) limits() workflow.Limits {
	return workflow.Limits{
		MaxConfigs: m.Limits.MaxConfigs,
		Timeout:    time.Duration(m.Limits.TimeoutMs) * time.Millisecond,
	}
}

type writer struct {
	f *os.File
	w *csv.Writer
}

func newWriter(dir, name string, header []string) (*writer, error) {
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		return nil, err
	}
	w := csv.NewWriter(f)
	return &writer{f, w}, w.Write(header)
}

func (w *writer) row(v ...any) error {
	s := make([]string, len(v))
	for i, x := range v {
		s[i] = fmt.Sprint(x)
	}
	return w.w.Write(s)
}

func (w *writer) close() error {
	w.w.Flush()
	if err := w.w.Error(); err != nil {
		return err
	}
	return w.f.Close()
}

// Suite is E1: on every small graph, the memoized search (with and without
// the local check) must agree with independent enumeration, and both oracles
// must agree with each other. It returns the number of disagreements.
func Suite(m Manifest, dir string, log func(string)) (int, error) {
	out, err := newWriter(
		dir,
		"suite.csv",
		[]string{
			"n",
			"w",
			"class",
			"seed",
			"accepted_orders",
			"total_orders",
			"oracle",
			"search",
			"search_local",
			"dp_agrees",
			"agree",
		},
	)
	if err != nil {
		return 0, err
	}
	states := m.Suite.States
	if states == 0 {
		states = m.States
	}
	bad, total, skipped := 0, 0, 0
	for n := 1; n <= m.Suite.NMax; n++ {
		for _, w := range []int{1, 2, 3, 4} {
			if w > n {
				continue
			}
			for _, class := range []string{synth.ClassAll, synth.ClassNone, synth.ClassMixed} {
				for i := 0; i < m.Suite.SeedsPerCell; i++ {
					seed := m.Seed + int64(1_000_000*n+10_000*w+100*classIndex(class)+i)
					c, err := synth.Generate(
						synth.Spec{N: n, W: w, States: states, Class: class, Seed: seed},
						m.MaxTries,
					)
					if err != nil {
						skipped++
						continue
					}
					a, t, complete := workflow.EnumerateOrders(c.Obs, c.DFA, 50_000_000)
					if !complete {
						skipped++
						continue
					}
					oracle := workflow.Incompatible
					if a > 0 {
						oracle = workflow.Compatible
					}
					lim := workflow.Limits{MaxConfigs: 0, Timeout: 0}
					plain := workflow.Check(c.Obs, c.DFA, workflow.Options{Limits: lim})
					local := workflow.Check(c.Obs, c.DFA, workflow.Options{Limits: lim, LocalCheck: true})
					dp := float64(a) == c.Accepted && float64(t) == c.Total
					agree := plain.Verdict == oracle && local.Verdict == oracle && dp
					if !agree {
						bad++
					}
					total++
					if err := out.row(n, w, class, seed, a, t, oracle, plain.Verdict, local.Verdict, dp, agree); err != nil {
						return bad, err
					}
				}
			}
		}
	}
	log(fmt.Sprintf("suite: %d graphs, %d disagreements, %d skipped (infeasible cell or seed)", total, bad, skipped))
	return bad, out.close()
}

func classIndex(c string) int {
	switch c {
	case synth.ClassAll:
		return 0
	case synth.ClassNone:
		return 1
	}
	return 2
}

// Corpus runs E2 (decisions) and E3 (timing) on the main profile.
func Corpus(m Manifest, dir string, log func(string)) error {
	dec, err := newWriter(
		dir,
		"decisions.csv",
		[]string{
			"cell",
			"unit",
			"n",
			"w",
			"states",
			"class",
			"label",
			"accepted_orders",
			"total_orders",
			"offset",
			"strategy",
			"k",
			"verdict",
			"reason",
			"configurations",
		},
	)
	if err != nil {
		return err
	}
	tim, err := newWriter(
		dir,
		"timing.csv",
		[]string{
			"cell",
			"unit",
			"n",
			"w",
			"states",
			"class",
			"strategy",
			"verdict",
			"configurations",
			"median_ns",
			"p25_ns",
			"p75_ns",
			"min_ns",
			"max_ns",
			"reps",
		},
	)
	if err != nil {
		return err
	}
	cells, err := newWriter(dir, "cells.csv", []string{"cell", "n", "w", "class", "status", "reason", "generated"})
	if err != nil {
		return err
	}
	lim := m.limits()
	for _, n := range m.N {
		for _, w := range m.W {
			for _, class := range m.Classes {
				cell := fmt.Sprintf("n%02d-w%d-%s", n, w, class)
				if w > n || w == 1 && class == synth.ClassMixed {
					cells.row(
						cell,
						n,
						w,
						class,
						"inapplicable",
						"width exceeds n or width one has a single extension",
						0,
					)
					continue
				}
				generated := 0
				for unit := 0; unit < m.Units; unit++ {
					seed := m.Seed + int64(
						n,
					)*10_000_000 + int64(
						w,
					)*1_000_000 + int64(
						classIndex(class),
					)*100_000 + int64(
						unit,
					)
					c, err := synth.Generate(
						synth.Spec{N: n, W: w, States: m.States, Class: class, Density: m.Density, Seed: seed},
						m.MaxTries,
					)
					if err != nil {
						log(fmt.Sprintf("%s unit %d: %v", cell, unit, err))
						continue
					}
					generated++
					proj := workflow.NewProjections(c.DFA)
					base := []any{cell, unit, n, w, m.States, class, c.Label, c.Accepted, c.Total}
					// Timestamp-independent strategies: one decision per unit.
					main := workflow.Check(
						c.Obs,
						c.DFA,
						workflow.Options{Limits: lim, LocalCheck: true, Projections: proj},
					)
					noLocal := workflow.Check(c.Obs, c.DFA, workflow.Options{Limits: lim})
					mt := workflow.Multitrace(c.Obs, c.DFA, lim)
					topo := workflow.Topological(c.Obs, c.DFA)
					for _, r := range []struct {
						name string
						res  workflow.Result
					}{{"existential", main}, {"existential_nolocal", noLocal}, {"multitrace", mt}, {"topological", topo}} {
						dec.row(append(base, "", r.name, "", r.res.Verdict, r.res.Reason, r.res.Configurations)...)
					}
					// Timestamp strategies: one derived variant per clock offset.
					for oi, off := range m.Clock.Offsets {
						clock := synth.Clock{MeanGap: m.Clock.MeanGap, Offset: off, Resolution: m.Clock.Resolution}
						bounds := clock.Apply(c, seed*31+int64(oi))
						ts := workflow.Timestamp(c.Obs, c.DFA)
						dec.row(append(base, off, "timestamp", "", ts.Verdict, ts.Reason, 0)...)
						for _, k := range m.K {
							iv := workflow.Interval(
								c.Obs,
								c.DFA,
								func(nd workflow.Node) (int64, bool) { b, ok := bounds[nd.Service]; return b, ok },
								k,
							)
							dec.row(append(base, off, "interval", k, iv.Verdict, iv.Reason, 0)...)
						}
					}
					// E3 timing on the zero-offset variant.
					clock := synth.Clock{MeanGap: m.Clock.MeanGap, Resolution: m.Clock.Resolution}
					bounds := clock.Apply(c, seed*31)
					for _, s := range strategies(c, proj, lim, bounds) {
						r, times := measure(s.run, m.Timing.Warmup, m.Timing.Reps)
						tim.row(
							cell,
							unit,
							n,
							w,
							m.States,
							class,
							s.name,
							r.Verdict,
							r.Configurations,
							q(times, 0.5),
							q(times, 0.25),
							q(times, 0.75),
							times[0],
							times[len(times)-1],
							len(times),
						)
					}
				}
				status := "ok"
				if generated < m.Units {
					status = "short"
				}
				cells.row(cell, n, w, class, status, "", generated)
				log(fmt.Sprintf("%s: %d/%d units", cell, generated, m.Units))
			}
		}
	}
	for _, w := range []*writer{dec, tim, cells} {
		if err := w.close(); err != nil {
			return err
		}
	}
	return nil
}

type strategy struct {
	name string
	run  func() workflow.Result
}

func strategies(c *synth.Case, proj workflow.Projections, lim workflow.Limits, bounds map[string]int64) []strategy {
	bound := func(nd workflow.Node) (int64, bool) { b, ok := bounds[nd.Service]; return b, ok }
	return []strategy{
		{"existential", func() workflow.Result {
			return workflow.Check(c.Obs, c.DFA, workflow.Options{Limits: lim, LocalCheck: true, Projections: proj})
		}},
		{
			"existential_nolocal",
			func() workflow.Result { return workflow.Check(c.Obs, c.DFA, workflow.Options{Limits: lim}) },
		},
		{"multitrace", func() workflow.Result { return workflow.Multitrace(c.Obs, c.DFA, lim) }},
		{"topological", func() workflow.Result { return workflow.Topological(c.Obs, c.DFA) }},
		{"timestamp", func() workflow.Result { return workflow.Timestamp(c.Obs, c.DFA) }},
		{"interval", func() workflow.Result { return workflow.Interval(c.Obs, c.DFA, bound, 1) }},
	}
}

func measure(run func() workflow.Result, warmup, reps int) (workflow.Result, []int64) {
	for i := 0; i < warmup; i++ {
		run()
	}
	if reps < 1 {
		reps = 1
	}
	times := make([]int64, reps)
	var r workflow.Result
	for i := range times {
		start := time.Now()
		r = run()
		times[i] = time.Since(start).Nanoseconds()
	}
	sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
	return r, times
}

func q(sorted []int64, p float64) int64 {
	i := int(p * float64(len(sorted)-1))
	return sorted[i]
}

// Environment records what the freeze sequence needs about the machine.
func Environment(dir string) error {
	env := map[string]string{
		"go":       runtime.Version(),
		"goos":     runtime.GOOS,
		"goarch":   runtime.GOARCH,
		"numCPU":   strconv.Itoa(runtime.NumCPU()),
		"started":  time.Now().UTC().Format(time.RFC3339),
		"cpuModel": cpuModel(),
	}
	b, _ := json.MarshalIndent(env, "", "  ")
	return os.WriteFile(filepath.Join(dir, "environment.json"), append(b, '\n'), 0o644)
}

func cpuModel() string {
	b, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return ""
	}
	for _, line := range splitLines(string(b)) {
		if len(line) > 10 && line[:10] == "model name" {
			for i := range line {
				if line[i] == ':' {
					return trim(line[i+1:])
				}
			}
		}
	}
	return ""
}

func splitLines(s string) []string {
	out, start := []string{}, 0
	for i := range s {
		if s[i] == '\n' {
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return out
}

func trim(s string) string {
	for len(s) > 0 && (s[0] == ' ' || s[0] == '\t') {
		s = s[1:]
	}
	return s
}
