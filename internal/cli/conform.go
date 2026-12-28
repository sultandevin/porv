package cli

import (
	"fmt"
	"io"
	"os"
	"strings"

	traces "porv/internal/trace"
	"porv/internal/workflow"
)

const ConformUsage = "Usage: porv conform --model <workflow.yaml> --trace <trace.json> [--strategy existential|multitrace|topological|timestamp|interval] [--bound-ns N] [--k K] [--no-local] [--format text|json]"

type conformOutput struct {
	Status    workflow.Verdict  `json:"status"`
	Model     string            `json:"model"`
	Strategy  string            `json:"strategy"`
	Workflows []conformWorkflow `json:"workflows"`
}
type conformWorkflow struct {
	CorrelationKey string `json:"correlationKey"`
	Events         int    `json:"events"`
	workflow.Result
}

// Conform checks each workflow of a trace against a DFA model. Exit codes:
// 0 all compatible, 1 any incompatible, 3 otherwise inconclusive, 2 input error.
func Conform(args []string, out, stderr io.Writer) int {
	options := map[string]string{"--strategy": "existential", "--format": "text", "--bound-ns": "", "--k": "1"}
	local := true
	fail := func(err error) int {
		fmt.Fprintln(stderr, "INPUT ERROR: "+err.Error())
		return 2
	}
	for i := 0; i < len(args); i++ {
		switch a := args[i]; a {
		case "--help", "-h":
			fmt.Fprintln(out, ConformUsage)
			return 0
		case "--no-local":
			local = false
		case "--model", "--trace", "--strategy", "--format", "--bound-ns", "--k":
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "--") {
				return fail(fmt.Errorf("missing value for %s. %s", a, ConformUsage))
			}
			options[a] = args[i+1]
			i++
		default:
			return fail(fmt.Errorf("unknown option %s. %s", a, ConformUsage))
		}
	}
	if options["--model"] == "" || options["--trace"] == "" {
		return fail(fmt.Errorf("%s", ConformUsage))
	}
	src, err := os.ReadFile(options["--model"])
	if err != nil {
		return fail(err)
	}
	m, err := workflow.ParseModel(string(src))
	if err != nil {
		return fail(err)
	}
	d, _ := m.Compile()
	data, err := os.ReadFile(options["--trace"])
	if err != nil {
		return fail(err)
	}
	t, err := traces.ParseTrace(data)
	if err != nil {
		return fail(err)
	}
	strategy := options["--strategy"]
	var bound int64
	var k float64
	if strategy == "interval" {
		if _, err := fmt.Sscan(options["--bound-ns"], &bound); err != nil || bound < 0 {
			return fail(
				fmt.Errorf("interval needs --bound-ns, a nonnegative clock-error bound in the trace's time unit"),
			)
		}
		if _, err := fmt.Sscan(options["--k"], &k); err != nil || k < 0 {
			return fail(fmt.Errorf("--k must be a nonnegative number"))
		}
	}
	proj := workflow.NewProjections(d)
	res := conformOutput{Model: m.Name, Strategy: strategy, Workflows: []conformWorkflow{}}
	for _, o := range workflow.FromTrace(d, m.Correlation, t) {
		o := o
		var r workflow.Result
		switch strategy {
		case "existential":
			r = workflow.Check(
				&o,
				d,
				workflow.Options{Limits: workflow.DefaultLimits, LocalCheck: local, Projections: proj},
			)
		case "multitrace":
			r = workflow.Multitrace(&o, d, workflow.DefaultLimits)
		case "topological":
			r = workflow.Topological(&o, d)
		case "timestamp":
			r = workflow.Timestamp(&o, d)
		case "interval":
			r = workflow.Interval(&o, d, func(workflow.Node) (int64, bool) { return bound, true }, k)
		default:
			return fail(fmt.Errorf("unknown strategy %s", strategy))
		}
		res.Workflows = append(res.Workflows, conformWorkflow{o.Key, len(o.Nodes), r})
	}
	res.Status = workflow.Compatible
	if len(res.Workflows) == 0 {
		res.Status = workflow.Inconclusive
	}
	for _, w := range res.Workflows {
		if w.Verdict == workflow.Incompatible {
			res.Status = workflow.Incompatible
		} else if w.Verdict == workflow.Inconclusive && res.Status != workflow.Incompatible {
			res.Status = workflow.Inconclusive
		}
	}
	if options["--format"] == "json" {
		b, _ := JSON(res, true)
		out.Write(b)
	} else {
		fmt.Fprintf(out, "%s (%s, model %s)\n", strings.ToUpper(string(res.Status)), strategy, m.Name)
		for _, w := range res.Workflows {
			fmt.Fprintf(out, "- %s=%s: %s, %s", m.Correlation, w.CorrelationKey, w.Verdict, w.Reason)
			if len(w.Witness) > 0 {
				fmt.Fprintf(out, " [%s]", strings.Join(w.Witness, " "))
			}
			fmt.Fprintln(out)
		}
	}
	return map[workflow.Verdict]int{workflow.Compatible: 0, workflow.Incompatible: 1, workflow.Inconclusive: 3}[res.Status]
}
