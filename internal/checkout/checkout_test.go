package checkout_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"porv/internal/checkout"
	protocols "porv/internal/protocol"
	traces "porv/internal/trace"
	"porv/internal/verification"
)

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	return b
}

func equal(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestMain(m *testing.M) {
	for i, arg := range os.Args {
		if arg == "--" {
			ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			code := helper(ctx, os.Args[i+1:])
			cancel()
			os.Exit(code)
		}
	}
	os.Exit(m.Run())
}

func helper(ctx context.Context, args []string) int {
	if handled, err := checkout.ServiceCommand(ctx, args); handled {
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		return 0
	}
	if len(args) == 2 && args[0] == "_demo" {
		_, err := checkout.Run(ctx, "healthy", args[1], testLaunch())
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		return 0
	}
	return 2
}

func testLaunch() checkout.Launch {
	path, _ := os.Executable()
	return checkout.Launch{Executable: path, Prefix: []string{"--"}}
}

func TestDemoScenarios(t *testing.T) {
	for _, scenario := range checkout.Scenarios {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			run, err := checkout.Run(ctx, scenario, t.TempDir(), testLaunch())
			if err != nil {
				t.Fatal(err)
			}
			equal(t, run.Result.Status, checkout.Expected(scenario))
			ids := []string{}
			for _, w := range run.Result.Workflows {
				for _, v := range w.Violations {
					ids = append(ids, v.RuleID)
				}
			}
			want := []string{}
			switch scenario {
			case "early-shipping":
				want = []string{"payment_before_shipping"}
			case "duplicate-shipping":
				want = []string{"ship_at_most_once"}
			case "missing-stock":
				want = []string{"stock_before_shipping"}
			}
			equal(t, ids, want)
			trace, err := traces.ParseTrace(mustRead(t, filepath.Join(run.Directory, "trace.json")))
			if err != nil {
				t.Fatal(err)
			}
			equal(t, trace.Complete, scenario != "dropped-telemetry")
			equal(t, trace.Issues, []string{})
			g := verification.NewCausalGraph(trace.Events)
			var paid, stock, shipped *traces.Event
			for i := range trace.Events {
				e := &trace.Events[i]
				switch e.Type {
				case "payment.succeeded":
					paid = e
				case "stock.reserved":
					stock = e
				case "order.shipped":
					if shipped == nil {
						shipped = e
					}
				}
			}
			if shipped == nil {
				t.Fatal("missing shipping event")
			}
			switch scenario {
			case "dropped-telemetry":
				if paid != nil {
					t.Fatal("payment event was not dropped")
				}
				found := false
				for _, w := range run.Result.Workflows {
					for _, issue := range w.Issues {
						found = found || strings.Contains(issue, "Unresolved")
					}
				}
				equal(t, found, true)
			case "missing-stock":
				if stock != nil || paid == nil {
					t.Fatal("unexpected business events")
				}
				equal(t, g.Reaches(paid.ID, shipped.ID), true)
			case "early-shipping":
				if paid == nil || stock == nil {
					t.Fatal("missing business events")
				}
				equal(t, g.Reaches(shipped.ID, paid.ID), true)
			default:
				if paid == nil || stock == nil {
					t.Fatal("missing business events")
				}
				equal(t, g.Reaches(paid.ID, stock.ID), false)
				equal(t, g.Reaches(stock.ID, paid.ID), false)
				equal(t, g.Reaches(paid.ID, shipped.ID), true)
				equal(t, g.Reaches(stock.ID, shipped.ID), true)
				if scenario == "clock-skew" {
					p, _ := strconv.ParseInt(paid.Timestamp.(string), 10, 64)
					s, _ := strconv.ParseInt(stock.Timestamp.(string), 10, 64)
					sh, _ := strconv.ParseInt(shipped.Timestamp.(string), 10, 64)
					equal(t, p > sh, true)
					equal(t, s > sh, true)
				}
			}
			queries := map[string]map[string]int{
				"checkout": {"SELECT count(*) FROM orders WHERE status = 'completed'": 1},
				"payment":  {"SELECT count(*) FROM payments WHERE status = 'succeeded'": 1},
				"stock":    {"SELECT count(*) FROM reservations": 1, "SELECT available FROM inventory": 9},
				"shipping": {"SELECT count(*) FROM shipments": 1},
			}
			if scenario == "missing-stock" {
				queries["stock"]["SELECT count(*) FROM reservations"] = 0
				queries["stock"]["SELECT available FROM inventory"] = 10
			}
			if scenario == "duplicate-shipping" {
				queries["shipping"]["SELECT count(*) FROM shipments"] = 2
			}
			for service, qs := range queries {
				db, err := sql.Open("sqlite3", filepath.Join(run.Directory, "databases", service+".sqlite")+"?mode=ro")
				if err != nil {
					t.Fatal(err)
				}
				for q, want := range qs {
					var got int
					if err = db.QueryRow(q).Scan(&got); err != nil {
						db.Close()
						t.Fatal(err)
					}
					equal(t, got, want)
				}
				db.Close()
			}
		})
	}
}

func TestInterruption(t *testing.T) {
	root := t.TempDir()
	command := testLaunch().Command("_demo", root)
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()
	defer func() { command.Process.Kill() }()
	deadline := time.Now().Add(10 * time.Second)
	readyPath := ""
	for readyPath == "" {
		files, _ := filepath.Glob(filepath.Join(root, "*", "checkout.ready.json"))
		if len(files) > 0 {
			readyPath = files[0]
			break
		}
		select {
		case err := <-done:
			t.Fatalf("demo exited before readiness: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("demo did not become ready")
		}
		time.Sleep(time.Millisecond)
	}
	if err := command.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("demo did not stop")
	}
	dir := filepath.Dir(readyPath)
	trace, err := traces.ParseTrace(mustRead(t, filepath.Join(dir, "trace.json")))
	if err != nil {
		t.Fatal(err)
	}
	equal(t, trace.Complete, false)
	if _, err = os.Stat(filepath.Join(dir, "result.json")); !os.IsNotExist(err) {
		t.Fatal("interrupted run wrote result")
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.ready.json"))
	client := http.Client{Timeout: time.Second}
	for _, path := range files {
		var ready checkout.Ready
		if err = json.Unmarshal(mustRead(t, path), &ready); err != nil {
			t.Fatal(err)
		}
		response, err := client.Get(ready.URL)
		if err == nil {
			response.Body.Close()
			t.Fatal("service still running: " + ready.URL)
		}
	}
}

func exampleProtocol(t *testing.T) string {
	t.Helper()
	return string(mustRead(t, "../../examples/checkout/protocol.yaml"))
}

func TestEmbeddedProtocol(t *testing.T) {
	got, err := checkout.Protocol()
	if err != nil {
		t.Fatal(err)
	}
	want, err := protocols.ParseProtocol(exampleProtocol(t))
	if err != nil {
		t.Fatal(err)
	}
	equal(t, got, want)
}
