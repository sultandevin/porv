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
	"strings"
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
	run := corpusRun{m: m, dec: dec, tim: tim, cells: cells, log: log}
	for _, n := range m.N {
		for _, w := range m.W {
			for _, class := range m.Classes {
				c := cell{name: fmt.Sprintf("n%02d-w%d-%s", n, w, class), n: n, w: w, class: class}
				if err := run.cell(c); err != nil {
					return err
				}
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

// cell is one (n, w, class) combination of the main profile.
type cell struct {
	name  string
	n, w  int
	class string
}

// corpusRun holds what every cell of one Corpus call shares.
type corpusRun struct {
	m               Manifest
	dec, tim, cells *writer
	log             func(string)
}

// cell generates and evaluates every unit of one cell.
func (r corpusRun) cell(c cell) error {
	if c.w > c.n || c.w == 1 && c.class == synth.ClassMixed {
		reason := "width exceeds n or width one has a single extension"
		return r.cells.row(c.name, c.n, c.w, c.class, "inapplicable", reason, 0)
	}
	generated := 0
	for unit := 0; unit < r.m.Units; unit++ {
		seed := r.m.Seed + int64(10_000_000*c.n+1_000_000*c.w+100_000*classIndex(c.class)+unit)
		cs, err := synth.Generate(
			synth.Spec{N: c.n, W: c.w, States: r.m.States, Class: c.class, Density: r.m.Density, Seed: seed},
			r.m.MaxTries,
		)
		if err != nil {
			r.log(fmt.Sprintf("%s unit %d: %v", c.name, unit, err))
			continue
		}
		generated++
		untimed := workflow.UntimedStrategies(cs.Obs, cs.DFA, workflow.NewProjections(cs.DFA), r.m.limits())
		if err := r.decide(c, unit, cs, seed, untimed); err != nil {
			return err
		}
		if err := r.time(c, unit, cs, seed, untimed); err != nil {
			return err
		}
	}
	status := "ok"
	if generated < r.m.Units {
		status = "short"
	}
	r.log(fmt.Sprintf("%s: %d/%d units", c.name, generated, r.m.Units))
	return r.cells.row(c.name, c.n, c.w, c.class, status, "", generated)
}

// decide writes the E2 rows of one unit: one decision per untimed strategy,
// then one per timed strategy and clock offset.
func (r corpusRun) decide(c cell, unit int, cs *synth.Case, seed int64, untimed []workflow.Strategy) error {
	write := func(offset any, strategies []workflow.Strategy) error {
		for _, s := range strategies {
			res := s.Run()
			if err := r.dec.row(
				c.name, unit, c.n, c.w, r.m.States, c.class, cs.Label, cs.Accepted, cs.Total,
				offset, s.Name, s.K, res.Verdict, res.Reason, res.Configurations,
			); err != nil {
				return err
			}
		}
		return nil
	}
	if err := write("", untimed); err != nil {
		return err
	}
	for i, offset := range r.m.Clock.Offsets {
		if err := write(offset, r.timed(cs, offset, seed*31+int64(i), r.m.K)); err != nil {
			return err
		}
	}
	return nil
}

// time writes the E3 rows of one unit, on its zero-offset clock variant.
func (r corpusRun) time(c cell, unit int, cs *synth.Case, seed int64, untimed []workflow.Strategy) error {
	for _, s := range append(untimed, r.timed(cs, 0, seed*31, []float64{1})...) {
		res, times := measure(s.Run, r.m.Timing.Warmup, r.m.Timing.Reps)
		if err := r.tim.row(
			c.name, unit, c.n, c.w, r.m.States, c.class, s.Name, res.Verdict, res.Configurations,
			q(times, 0.5), q(times, 0.25), q(times, 0.75), times[0], times[len(times)-1], len(times),
		); err != nil {
			return err
		}
	}
	return nil
}

// timed stamps the case with a clock variant and returns the strategies that
// read those timestamps. Run them before stamping the same case again.
func (r corpusRun) timed(cs *synth.Case, offset, seed int64, ks []float64) []workflow.Strategy {
	clock := synth.Clock{MeanGap: r.m.Clock.MeanGap, Offset: offset, Resolution: r.m.Clock.Resolution}
	bounds := clock.Apply(cs, seed)
	bound := func(n workflow.Node) (int64, bool) { b, ok := bounds[n.Service]; return b, ok }
	return workflow.TimedStrategies(cs.Obs, cs.DFA, bound, ks)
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
	for line := range strings.Lines(string(b)) {
		if key, value, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(key) == "model name" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
