package evaluation

import (
	"bytes"
	"context"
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

	"porv/internal/checkout"
	"porv/internal/cli"
	traces "porv/internal/trace"
	"porv/internal/verification"
)

type Options struct {
	Repeats int    `json:"repeats"`
	Sizes   []int  `json:"sizes"`
	Output  string `json:"output"`
}

func DefaultOptions() Options { return Options{3, []int{1, 10, 100, 1000}, ".evaluation-runs"} }
func (o Options) Validate() error {
	if o.Repeats < 1 || o.Repeats > 100 || len(o.Sizes) < 1 || len(o.Sizes) > 20 || o.Output == "" {
		return fmt.Errorf("Invalid evaluation settings")
	}
	for _, n := range o.Sizes {
		if n < 1 || n > 10000 {
			return fmt.Errorf("Size must be between 1 and 10000")
		}
	}
	return nil
}

type Environment struct {
	Go         string `json:"go"`
	Platform   string `json:"platform"`
	Arch       string `json:"arch"`
	RecordedAt string `json:"recordedAt"`
}
type AccuracyRun struct {
	Scenario  string              `json:"scenario"`
	Repeat    int                 `json:"repeat"`
	Expected  verification.Status `json:"expected"`
	Actual    verification.Status `json:"actual"`
	Matched   bool                `json:"matched"`
	ElapsedMS float64             `json:"elapsedMs"`
	Directory string              `json:"directory"`
}
type Sample struct {
	Measurement
	Scenario string `json:"scenario"`
	Copies   int    `json:"copies"`
	Repeat   int    `json:"repeat"`
	Matched  bool   `json:"matched"`
}
type Accuracy struct {
	Matched  int           `json:"matched"`
	Total    int           `json:"total"`
	Fraction float64       `json:"fraction"`
	Runs     []AccuracyRun `json:"runs"`
}
type Report struct {
	Environment Environment `json:"environment"`
	Config      Options     `json:"config"`
	Accuracy    Accuracy    `json:"accuracy"`
	Scaling     []Sample    `json:"scaling"`
	Passed      bool        `json:"passed"`
}
type Result struct {
	Directory string
	Report    Report
}

func Median(values []float64) (float64, error) {
	if len(values) == 0 {
		return 0, fmt.Errorf("Median requires samples")
	}
	s := append([]float64{}, values...)
	sort.Float64s(s)
	i := len(s) / 2
	if len(s)%2 == 1 {
		return s[i], nil
	}
	return (s[i-1] + s[i]) / 2, nil
}

func uniqueSizes(s []int) []int {
	seen := map[int]bool{}
	out := []int{}
	for _, n := range s {
		if !seen[n] {
			out = append(out, n)
			seen[n] = true
		}
	}
	return out
}

func Evaluate(ctx context.Context, options Options, launch checkout.Launch) (result Result, err error) {
	if err = options.Validate(); err != nil {
		return result, err
	}
	root, err := filepath.Abs(options.Output)
	if err != nil {
		return result, err
	}
	dir := filepath.Join(root, checkout.RandomID())
	if err = os.MkdirAll(filepath.Join(dir, "corpus"), 0o755); err != nil {
		return result, err
	}
	result.Directory = dir
	r := Report{
		Environment: Environment{
			runtime.Version(),
			runtime.GOOS,
			runtime.GOARCH,
			time.Now().UTC().Format(time.RFC3339Nano),
		},
		Config:   options,
		Accuracy: Accuracy{Runs: []AccuracyRun{}},
		Scaling:  []Sample{},
		Passed:   true,
	}
	defer func() {
		if err != nil {
			_ = checkout.WriteJSON(filepath.Join(dir, "failure.json"), struct {
				Error    string        `json:"error"`
				Accuracy []AccuracyRun `json:"accuracy"`
				Samples  []Sample      `json:"samples"`
			}{err.Error(), r.Accuracy.Runs, r.Scaling})
		}
	}()
	if err = checkout.WriteJSON(filepath.Join(dir, "config.json"), struct {
		Options
		Environment Environment `json:"environment"`
	}{options, r.Environment}); err != nil {
		return result, err
	}
	for _, scenario := range checkout.Scenarios {
		var source string
		for repeat := 1; repeat <= options.Repeats; repeat++ {
			start := time.Now()
			run, e := checkout.Run(ctx, scenario, filepath.Join(dir, "runs"), launch)
			if e != nil {
				return result, e
			}
			matched := run.Result.Status == checkout.Expected(scenario)
			r.Accuracy.Runs = append(
				r.Accuracy.Runs,
				AccuracyRun{
					scenario,
					repeat,
					checkout.Expected(scenario),
					run.Result.Status,
					matched,
					float64(time.Since(start)) / float64(time.Millisecond),
					run.Directory,
				},
			)
			if source == "" {
				source = filepath.Join(run.Directory, "trace.json")
			}
		}
		data, e := os.ReadFile(source)
		if e != nil {
			return result, e
		}
		trace, e := traces.ParseTrace(data)
		if e != nil {
			return result, e
		}
		for _, copies := range uniqueSizes(options.Sizes) {
			scaled, e := ScaleTrace(trace, copies)
			if e != nil {
				return result, e
			}
			path := filepath.Join(dir, "corpus", fmt.Sprintf("%s-%d.json", scenario, copies))
			if e = checkout.WriteJSON(path, scaled); e != nil {
				return result, e
			}
			for repeat := 1; repeat <= options.Repeats; repeat++ {
				if e = ctx.Err(); e != nil {
					return result, e
				}
				workerCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
				command := launch.Command("_worker", path)
				var out, stderr bytes.Buffer
				command.Stdout = &out
				command.Stderr = &stderr
				if e = command.Start(); e != nil {
					cancel()
					return result, e
				}
				done := make(chan error, 1)
				go func() { done <- command.Wait() }()
				select {
				case e = <-done:
				case <-workerCtx.Done():
					_ = command.Process.Kill()
					<-done
					e = workerCtx.Err()
				}
				cancel()
				if e != nil {
					return result, fmt.Errorf("Benchmark worker failed: %w: %s", e, stderr.String())
				}
				var m Measurement
				if e = json.Unmarshal(out.Bytes(), &m); e != nil {
					return result, e
				}
				if e = m.Validate(); e != nil {
					return result, e
				}
				r.Scaling = append(
					r.Scaling,
					Sample{
						m,
						scenario,
						copies,
						repeat,
						m.Status == checkout.Expected(scenario) && m.Workflows == copies,
					},
				)
			}
		}
	}
	r.Accuracy.Total = len(r.Accuracy.Runs)
	for _, row := range r.Accuracy.Runs {
		if row.Matched {
			r.Accuracy.Matched++
		} else {
			r.Passed = false
		}
	}
	r.Accuracy.Fraction = float64(r.Accuracy.Matched) / float64(r.Accuracy.Total)
	for _, row := range r.Scaling {
		r.Passed = r.Passed && row.Matched
	}
	if err = checkout.WriteJSON(filepath.Join(dir, "report.json"), r); err != nil {
		return result, err
	}
	if err = writeCSV(filepath.Join(dir, "samples.csv"), r.Scaling); err != nil {
		return result, err
	}
	if err = os.WriteFile(filepath.Join(dir, "report.md"), []byte(markdown(r)), 0o644); err != nil {
		return result, err
	}
	result.Report = r
	return result, nil
}

func writeCSV(path string, samples []Sample) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	w := csv.NewWriter(f)
	if err = w.Write([]string{"scenario", "copies", "repeat", "events", "workflows", "status", "matched", "verifyMs", "rssBeforeBytes", "rssAfterBytes", "heapBeforeBytes", "heapAfterBytes", "explanationBytes"}); err != nil {
		return err
	}
	for _, s := range samples {
		row := []string{
			s.Scenario,
			strconv.Itoa(s.Copies),
			strconv.Itoa(s.Repeat),
			strconv.Itoa(s.Events),
			strconv.Itoa(s.Workflows),
			string(s.Status),
			strconv.FormatBool(s.Matched),
			strconv.FormatFloat(s.VerifyMS, 'f', -1, 64),
			fmt.Sprint(s.RSSBeforeBytes),
			fmt.Sprint(s.RSSAfterBytes),
			fmt.Sprint(s.HeapBeforeBytes),
			fmt.Sprint(s.HeapAfterBytes),
			strconv.Itoa(s.ExplanationBytes),
		}
		if err = w.Write(row); err != nil {
			return err
		}
	}
	w.Flush()
	return w.Error()
}

func markdown(r Report) string {
	matched := 0
	for _, s := range r.Scaling {
		if s.Matched {
			matched++
		}
	}
	lines := []string{
		"# Checkout evaluation",
		"",
		fmt.Sprintf(
			"Real scenario verdicts: **%d/%d matched**. Scaling checks: **%d/%d matched**.",
			r.Accuracy.Matched,
			r.Accuracy.Total,
			matched,
			len(r.Scaling),
		),
		"",
		fmt.Sprintf(
			"Go %s; %s/%s; %s.",
			r.Environment.Go,
			r.Environment.Platform,
			r.Environment.Arch,
			r.Environment.RecordedAt,
		),
		"",
		"Each scaling sample uses a fresh process and independent copies of one recorded workflow. Times cover verification only. Memory values are process snapshots, not peak usage or verifier-only allocations. This is a small cold-process benchmark, not a distributed load test or a general accuracy estimate.",
		"",
		"| Scenario | Workflows | Events | Median verify ms | Min–max ms | Median RSS after MiB |",
		"| --- | ---: | ---: | ---: | ---: | ---: |",
	}
	for _, scenario := range checkout.Scenarios {
		for _, copies := range uniqueSizes(r.Config.Sizes) {
			times, memory := []float64{}, []float64{}
			events := 0
			for _, s := range r.Scaling {
				if s.Scenario == scenario && s.Copies == copies {
					times = append(times, s.VerifyMS)
					memory = append(memory, float64(s.RSSAfterBytes))
					events = s.Events
				}
			}
			median, _ := Median(times)
			rss, _ := Median(memory)
			sort.Float64s(times)
			lines = append(
				lines,
				fmt.Sprintf(
					"| %s | %d | %d | %.3f | %.3f–%.3f | %.2f |",
					scenario,
					copies,
					events,
					median,
					times[0],
					times[len(times)-1],
					rss/1024/1024,
				),
			)
		}
	}
	return strings.Join(lines, "\n") + "\n"
}

func Command(ctx context.Context, args []string) int {
	if handled, err := checkout.ServiceCommand(ctx, args); handled {
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		return 0
	}
	if len(args) > 0 && args[0] == "_worker" {
		if len(args) != 2 {
			return 2
		}
		m, err := Measure(args[1])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		b, _ := cli.JSON(m, false)
		os.Stdout.Write(b)
		return 0
	}
	if len(args) == 1 && args[0] == "--help" {
		fmt.Println("Usage: evaluate [--repeats 3] [--sizes 1,10,100,1000] [--output directory]")
		return 0
	}
	options := DefaultOptions()
	seen := map[string]bool{}
	for i := 0; i < len(args); i += 2 {
		if i+1 >= len(args) || seen[args[i]] {
			fmt.Fprintln(os.Stderr, "Invalid or duplicate argument; use --help")
			return 2
		}
		seen[args[i]] = true
		value := args[i+1]
		var err error
		switch args[i] {
		case "--repeats":
			options.Repeats, err = strconv.Atoi(value)
		case "--sizes":
			options.Sizes = []int{}
			for _, s := range strings.Split(value, ",") {
				var n int
				n, err = strconv.Atoi(s)
				if err != nil {
					break
				}
				options.Sizes = append(options.Sizes, n)
			}
		case "--output":
			options.Output = value
		default:
			err = fmt.Errorf("Unknown option: %s", args[i])
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
	}
	result, err := Evaluate(ctx, options, checkout.DefaultLaunch())
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	fmt.Printf(
		"%d/%d scenario verdicts matched. Report: %s/report.md\n",
		result.Report.Accuracy.Matched,
		result.Report.Accuracy.Total,
		result.Directory,
	)
	if !result.Report.Passed {
		return 1
	}
	return 0
}
