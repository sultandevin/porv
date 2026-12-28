package shop

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"porv/internal/checkout"
)

// RunResult is one fresh execution: its directory, merged OTLP export with the
// completeness assertion, and ledger.
type RunResult struct {
	Dir      string
	Scenario string
	OrderID  string
	Trace    checkout.Export
	Ledger   []LedgerEntry
	Complete bool
	Reason   string
}

// ServiceCommand handles the private subprocess entrypoint.
func ServiceCommand(ctx context.Context, args []string) (bool, error) {
	if len(args) == 0 || args[0] != "_service" {
		return false, nil
	}
	if len(args) != 4 {
		return true, fmt.Errorf("invalid service arguments")
	}
	urls := Endpoints{}
	if err := json.Unmarshal([]byte(args[3]), &urls); err != nil {
		return true, err
	}
	return true, Serve(ctx, args[1], args[2], urls)
}

// Run starts the four services with fresh stores, executes one order, seals
// every service, and reconciles the ledger against the export.
// DefaultLatencyMs is the processing delay range each service draws from.
var DefaultLatencyMs = [2]int{5, 20}

func Run(ctx context.Context, scenario, output string, launch checkout.Launch) (res RunResult, err error) {
	return RunWithLatency(ctx, scenario, output, launch, DefaultLatencyMs)
}

// RunWithLatency is Run with an explicit [min, max] service delay in ms.
func RunWithLatency(
	ctx context.Context,
	scenario, output string,
	launch checkout.Launch,
	latency [2]int,
) (res RunResult, err error) {
	if _, ok := Find(scenario); !ok {
		return res, fmt.Errorf("unknown scenario %s", scenario)
	}
	dir, err := filepath.Abs(filepath.Join(output, scenario+"-"+checkout.RandomID()))
	if err != nil {
		return res, err
	}
	for _, sub := range []string{"databases", "telemetry", "ledger"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			return res, err
		}
	}
	res.Dir, res.Scenario = dir, scenario
	type proc struct {
		cmd  interface{ Wait() error }
		kill func()
		done chan error
	}
	procs := []*proc{}
	defer func() {
		for _, p := range procs {
			p.kill()
		}
		for _, p := range procs {
			select {
			case <-p.done:
			case <-time.After(2 * time.Second):
			}
		}
		if err != nil {
			_ = os.WriteFile(filepath.Join(dir, "error.txt"), []byte(err.Error()), 0o644)
		}
	}()
	urls := Endpoints{}
	for _, name := range Services {
		deps := Endpoints{}
		if name == "order" {
			deps = urls
		}
		data, _ := json.Marshal(deps)
		cmd := launch.Command("_service", name, dir, string(data))
		logf, e := os.Create(filepath.Join(dir, name+".log"))
		if e != nil {
			return res, e
		}
		cmd.Stderr = logf
		if err = cmd.Start(); err != nil {
			return res, err
		}
		p := &proc{cmd: cmd, done: make(chan error, 1)}
		p.kill = func() { _ = cmd.Process.Signal(syscall.SIGTERM) }
		go func() { p.done <- cmd.Wait(); logf.Close() }()
		procs = append(procs, p)
		deadline := time.Now().Add(10 * time.Second)
		for {
			if b, e := os.ReadFile(filepath.Join(dir, name+".ready.json")); e == nil {
				var ready struct{ URL string }
				if e = json.Unmarshal(b, &ready); e != nil {
					return res, e
				}
				urls[name] = ready.URL
				break
			}
			if time.Now().After(deadline) {
				return res, fmt.Errorf("%s did not start", name)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	res.OrderID = checkout.RandomID()
	in := Operation{
		OrderID:      res.OrderID,
		TraceID:      strings.ReplaceAll(checkout.RandomID(), "-", ""),
		Predecessors: []string{},
		Scenario:     scenario,
		LatencyMs:    latency,
	}
	if _, err = post(ctx, urls["order"], in); err != nil {
		return res, err
	}
	res.Trace = checkout.Export{ResourceSpans: []checkout.ResourceSpans{}}
	exported := map[string]bool{}
	for _, name := range Services {
		resp, e := http.Get(urls[name] + "/export")
		if e != nil {
			return res, e
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 {
			return res, fmt.Errorf("%s refused to seal: %s", name, body)
		}
		var ex checkout.Export
		if e = json.Unmarshal(body, &ex); e != nil {
			return res, e
		}
		res.Trace.Porv.DroppedEvents += ex.Porv.DroppedEvents
		res.Trace.ResourceSpans = append(res.Trace.ResourceSpans, ex.ResourceSpans...)
		for _, rs := range ex.ResourceSpans {
			for _, sc := range rs.ScopeSpans {
				for _, sp := range sc.Spans {
					exported[sp.TraceID+":"+sp.SpanID] = true
				}
			}
		}
	}
	for _, name := range Services {
		f, e := os.Open(filepath.Join(dir, "ledger", name+".jsonl"))
		if e != nil {
			return res, e
		}
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			var le LedgerEntry
			if e = json.Unmarshal(sc.Bytes(), &le); e != nil {
				f.Close()
				return res, e
			}
			res.Ledger = append(res.Ledger, le)
		}
		f.Close()
	}
	// Reconciliation: every committed action must be in the export and the
	// exporters must report no loss. Otherwise completeness is not asserted.
	res.Complete = res.Trace.Porv.DroppedEvents == 0
	if !res.Complete {
		res.Reason = fmt.Sprintf("%d events dropped at export", res.Trace.Porv.DroppedEvents)
	}
	for _, le := range res.Ledger {
		if !exported[le.EventID] {
			res.Complete = false
			res.Reason = "ledger action " + le.Action + " missing from export"
		}
	}
	res.Trace.Porv.Complete = res.Complete
	if err = checkout.WriteJSON(filepath.Join(dir, "trace.json"), res.Trace); err != nil {
		return res, err
	}
	err = checkout.WriteJSON(
		filepath.Join(dir, "run.json"),
		map[string]any{
			"latencyMs": latency,
			"scenario":  scenario,
			"orderId":   res.OrderID,
			"complete":  res.Complete,
			"reason":    res.Reason,
			"ledger":    res.Ledger,
		},
	)
	return res, err
}
