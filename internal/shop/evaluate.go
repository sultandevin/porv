package shop

import (
	"context"
	_ "embed"
	"encoding/csv"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"

	"porv/internal/checkout"
	"porv/internal/cli"
	protocols "porv/internal/protocol"
	traces "porv/internal/trace"
	"porv/internal/verification"
	"porv/internal/workflow"
)

//go:embed model.yaml
var modelSource string

//go:embed prerequisite.yaml
var prerequisiteSource string

func Model() (workflow.Model, *workflow.DFA, error) {
	m, err := workflow.ParseModel(modelSource)
	if err != nil {
		return m, nil, err
	}
	d, err := m.Compile()
	return m, d, err
}

// BatchConfig drives E4.
type BatchConfig struct {
	Scenarios  []string
	Runs       int
	Output     string
	Offsets    []int64 // clock shifts in ns applied offline to payment (+), shipping (-), notification (+)
	Resolution int64   // ns added to every clock bound
	K          []float64
	LatencyMs  [2]int
}

var shiftSign = map[string]int64{"order": 0, "payment": 1, "shipping": -1, "notification": 1}

func shifted(t traces.Trace, offset int64) traces.Trace {
	out := t
	out.Events = make([]traces.Event, len(t.Events))
	for i, e := range t.Events {
		if s, ok := e.Timestamp.(string); ok && offset != 0 {
			if v, err := strconv.ParseInt(s, 10, 64); err == nil {
				e.Timestamp = strconv.FormatInt(v+shiftSign[e.Service]*offset, 10)
			}
		}
		out.Events[i] = e
	}
	return out
}

// defects derives the S9 variants from a complete S2 trace.
func defects(t traces.Trace) map[string]traces.Trace {
	out := map[string]traces.Trace{}
	byType := map[string]int{}
	for i, e := range t.Events {
		byType[e.Type] = i
	}
	copyTrace := func() traces.Trace {
		c := t
		c.Events = make([]traces.Event, len(t.Events))
		for i, e := range t.Events {
			e.Correlation = map[string]string{}
			for k, v := range t.Events[i].Correlation {
				e.Correlation[k] = v
			}
			e.Predecessors = append([]string{}, t.Events[i].Predecessors...)
			c.Events[i] = e
		}
		return c
	}
	c := copyTrace()
	delete(c.Events[byType["shipping.started"]].Correlation, "order.id")
	out["s9-missing-correlation"] = c
	c = copyTrace()
	i := byType["notification.sent"]
	c.Events[i].Predecessors = append(c.Events[i].Predecessors, c.Events[i].TraceID+":ffffffffffffffff")
	out["s9-broken-reference"] = c
	c = copyTrace()
	j := byType["order.created"]
	c.Events[j].Predecessors = append(c.Events[j].Predecessors, c.Events[byType["notification.sent"]].ID)
	out["s9-cycle"] = c
	return out
}

func observationLabel(o *workflow.Observation, d *workflow.DFA) string {
	if o.Gate() != "" {
		return "inconclusive"
	}
	a, _, ok := workflow.EnumerateOrders(o, d, 10_000_000)
	if !ok {
		return "unlabeled"
	}
	if a > 0 {
		return "compatible"
	}
	return "incompatible"
}

// Batch runs every scenario Runs times with fresh processes and writes e4.csv:
// one row per (run, variant, strategy).
func Batch(ctx context.Context, cfg BatchConfig, launch checkout.Launch, log func(string)) error {
	_, d, err := Model()
	if err != nil {
		return err
	}
	proj := workflow.NewProjections(d)
	prereq, err := protocols.ParseProtocol(prerequisiteSource)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(cfg.Output, 0o755); err != nil {
		return err
	}
	f, err := os.Create(filepath.Join(cfg.Output, "e4.csv"))
	if err != nil {
		return err
	}
	defer f.Close()
	w := csv.NewWriter(f)
	defer w.Flush()
	w.Write(
		[]string{
			"scenario",
			"family",
			"unit",
			"run_dir",
			"variant",
			"offset_ns",
			"app_fault",
			"app_fault_design",
			"app_reasons",
			"observation_label",
			"expected_label",
			"strategy",
			"k",
			"verdict",
			"reason",
		},
	)
	for _, name := range cfg.Scenarios {
		sc, ok := Find(name)
		if !ok {
			return fmt.Errorf("unknown scenario %s", name)
		}
		ok2 := 0
		for unit := 0; unit < cfg.Runs; unit++ {
			res, err := RunWithLatency(ctx, name, filepath.Join(cfg.Output, "runs"), launch, cfg.LatencyMs)
			if err != nil {
				log(fmt.Sprintf("%s run %d failed (recorded as an execution failure): %v", name, unit, err))
				w.Write(
					[]string{
						name,
						sc.Family,
						strconv.Itoa(unit),
						res.Dir,
						"base",
						"0",
						"",
						strconv.FormatBool(sc.AppFault),
						"",
						"",
						sc.Expect,
						"execution",
						"",
						"failed",
						err.Error(),
					},
				)
				continue
			}
			ok2++
			fault, reasons := AppFacts(append([]LedgerEntry{}, res.Ledger...))
			data, _ := cli.JSON(res.Trace, false)
			t, err := traces.ParseTrace(data)
			if err != nil {
				return err
			}
			variants := []struct {
				name   string
				offset int64
				t      traces.Trace
				expect string
			}{}
			for _, off := range cfg.Offsets {
				label := "base"
				if off != 0 {
					label = "s3-clock-shift"
				}
				variants = append(variants, struct {
					name   string
					offset int64
					t      traces.Trace
					expect string
				}{label, off, shifted(t, off), sc.Expect})
			}
			if name == "s2-concurrent" && res.Complete {
				keys := []string{}
				ds := defects(t)
				for k := range ds {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				for _, k := range keys {
					variants = append(variants, struct {
						name   string
						offset int64
						t      traces.Trace
						expect string
					}{k, 0, ds[k], "inconclusive"})
				}
			}
			for _, v := range variants {
				obs := workflow.FromTrace(d, "order.id", v.t)
				var o *workflow.Observation
				for i := range obs {
					if obs[i].Key == res.OrderID {
						o = &obs[i]
					}
				}
				if o == nil {
					// The defect removed the only correlated business events.
					o = &workflow.Observation{
						Key:      res.OrderID,
						Complete: false,
						Issues:   []string{"no correlated events"},
					}
				}
				label := observationLabel(o, d)
				bound := func(n workflow.Node) (int64, bool) {
					s, ok := shiftSign[n.Service]
					if !ok {
						return 0, false
					}
					return abs(s*v.offset) + cfg.Resolution, true
				}
				row := func(strategy, k string, r workflow.Result) {
					w.Write(
						[]string{
							name,
							sc.Family,
							strconv.Itoa(unit),
							res.Dir,
							v.name,
							strconv.FormatInt(v.offset, 10),
							strconv.FormatBool(fault),
							strconv.FormatBool(sc.AppFault),
							joinReasons(reasons),
							label,
							v.expect,
							strategy,
							k,
							string(r.Verdict),
							r.Reason,
						},
					)
				}
				row(
					"existential",
					"",
					workflow.Check(
						o,
						d,
						workflow.Options{Limits: workflow.DefaultLimits, LocalCheck: true, Projections: proj},
					),
				)
				row("existential_nolocal", "", workflow.Check(o, d, workflow.Options{Limits: workflow.DefaultLimits}))
				row("multitrace", "", workflow.Multitrace(o, d, workflow.DefaultLimits))
				row("topological", "", workflow.Topological(o, d))
				row("timestamp", "", workflow.Timestamp(o, d))
				for _, k := range cfg.K {
					row("interval", strconv.FormatFloat(k, 'f', -1, 64), workflow.Interval(o, d, bound, k))
				}
				pr := verification.Verify(prereq, v.t)
				verdict := map[verification.Status]workflow.Verdict{verification.Valid: workflow.Compatible, verification.Invalid: workflow.Incompatible, verification.Inconclusive: workflow.Inconclusive}[pr.Status]
				row(
					"prerequisite",
					"",
					workflow.Result{Verdict: verdict, Reason: "prerequisite rules: " + string(pr.Status)},
				)
			}
		}
		log(fmt.Sprintf("%s: %d/%d runs", name, ok2, cfg.Runs))
	}
	return nil
}

func abs(x int64) int64 {
	if x < 0 {
		return -x
	}
	return x
}

func joinReasons(r []string) string {
	s := ""
	for i, x := range r {
		if i > 0 {
			s += "; "
		}
		s += x
	}
	return s
}
