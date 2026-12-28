package shop

import (
	"context"
	_ "embed"
	"encoding/csv"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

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

// variant is one offline version of a recorded trace.
type variant struct {
	name   string
	offset int64
	trace  traces.Trace
	expect string
}

// variants derives the clock shifts (S3) of a run and, for a complete S2 run,
// its evidence defects (S9).
func variants(sc Scenario, complete bool, t traces.Trace, offsets []int64) []variant {
	out := []variant{}
	for _, off := range offsets {
		label := "base"
		if off != 0 {
			label = "s3-clock-shift"
		}
		out = append(out, variant{label, off, shifted(t, off), sc.Expect})
	}
	if sc.Name == "s2-concurrent" && complete {
		ds := defects(t)
		for _, name := range slices.Sorted(maps.Keys(ds)) {
			out = append(out, variant{name, 0, ds[name], "inconclusive"})
		}
	}
	return out
}

// Batch runs every scenario Runs times with fresh processes and writes e4.csv:
// one row per (run, variant, strategy).
func Batch(ctx context.Context, cfg BatchConfig, launch checkout.Launch, log func(string)) error {
	_, d, err := Model()
	if err != nil {
		return err
	}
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
	b := batch{cfg: cfg, dfa: d, proj: workflow.NewProjections(d), prereq: prereq, w: csv.NewWriter(f)}
	if err := b.w.Write([]string{
		"scenario", "family", "unit", "run_dir", "variant", "offset_ns", "app_fault", "app_fault_design",
		"app_reasons", "observation_label", "expected_label", "strategy", "k", "verdict", "reason",
	}); err != nil {
		return err
	}
	for _, name := range cfg.Scenarios {
		sc, ok := Find(name)
		if !ok {
			return fmt.Errorf("unknown scenario %s", name)
		}
		succeeded := 0
		for unit := 0; unit < cfg.Runs; unit++ {
			res, err := RunWithLatency(ctx, name, filepath.Join(cfg.Output, "runs"), launch, cfg.LatencyMs)
			if err != nil {
				log(fmt.Sprintf("%s run %d failed (recorded as an execution failure): %v", name, unit, err))
				err = b.recordFailure(sc, unit, res.Dir, err)
			} else {
				succeeded++
				err = b.evaluate(sc, unit, res)
			}
			if err != nil {
				return err
			}
			// Flush per run so a failed write stops the batch.
			b.w.Flush()
			if err := b.w.Error(); err != nil {
				return err
			}
		}
		log(fmt.Sprintf("%s: %d/%d runs", name, succeeded, cfg.Runs))
	}
	return f.Close()
}

// batch holds what every run of one Batch call shares.
type batch struct {
	cfg    BatchConfig
	dfa    *workflow.DFA
	proj   workflow.Projections
	prereq protocols.Protocol
	w      *csv.Writer
}

func (b batch) recordFailure(sc Scenario, unit int, dir string, cause error) error {
	return b.w.Write([]string{
		sc.Name, sc.Family, strconv.Itoa(unit), dir, "base", "0", "", strconv.FormatBool(sc.AppFault),
		"", "", sc.Expect, "execution", "", "failed", cause.Error(),
	})
}

// evaluate writes the rows of one successful run: every strategy on every
// variant of its trace.
func (b batch) evaluate(sc Scenario, unit int, res RunResult) error {
	fault, reasons := AppFacts(append([]LedgerEntry{}, res.Ledger...))
	data, err := cli.JSON(res.Trace, false)
	if err != nil {
		return err
	}
	t, err := traces.ParseTrace(data)
	if err != nil {
		return err
	}
	for _, v := range variants(sc, res.Complete, t, b.cfg.Offsets) {
		o := b.observe(v.trace, res.OrderID)
		label := observationLabel(o, b.dfa)
		for _, s := range b.strategies(o, v) {
			r := s.Run()
			if err := b.w.Write([]string{
				sc.Name, sc.Family, strconv.Itoa(unit), res.Dir, v.name, strconv.FormatInt(v.offset, 10),
				strconv.FormatBool(fault), strconv.FormatBool(sc.AppFault), strings.Join(reasons, "; "),
				label, v.expect, s.Name, s.K, string(r.Verdict), r.Reason,
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

// observe returns the observation of one order.
func (b batch) observe(t traces.Trace, orderID string) *workflow.Observation {
	for _, o := range workflow.FromTrace(b.dfa, "order.id", t) {
		if o.Key == orderID {
			return &o
		}
	}
	// The defect removed the only correlated business events.
	return &workflow.Observation{Key: orderID, Complete: false, Issues: []string{"no correlated events"}}
}

// strategies lists every E4 strategy for one variant: the shared ones plus the
// prerequisite rules.
func (b batch) strategies(o *workflow.Observation, v variant) []workflow.Strategy {
	bound := func(n workflow.Node) (int64, bool) {
		sign, ok := shiftSign[n.Service]
		if !ok {
			return 0, false
		}
		shift := sign * v.offset
		return max(shift, -shift) + b.cfg.Resolution, true
	}
	out := workflow.UntimedStrategies(o, b.dfa, b.proj, workflow.DefaultLimits)
	out = append(out, workflow.TimedStrategies(o, b.dfa, bound, b.cfg.K)...)
	return append(out, workflow.Strategy{
		Name: "prerequisite",
		Run:  func() workflow.Result { return prerequisiteResult(b.prereq, v.trace) },
	})
}

func prerequisiteResult(p protocols.Protocol, t traces.Trace) workflow.Result {
	status := verification.Verify(p, t).Status
	verdicts := map[verification.Status]workflow.Verdict{
		verification.Valid:        workflow.Compatible,
		verification.Invalid:      workflow.Incompatible,
		verification.Inconclusive: workflow.Inconclusive,
	}
	return workflow.Result{Verdict: verdicts[status], Reason: "prerequisite rules: " + string(status)}
}
