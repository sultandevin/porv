package evaluation_test

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"porv/internal/checkout"
	"porv/internal/cli"
	"porv/internal/evaluation"
	protocols "porv/internal/protocol"
	traces "porv/internal/trace"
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

func exampleProtocol(t *testing.T) string {
	t.Helper()
	return string(mustRead(t, "../../examples/checkout/protocol.yaml"))
}

func protocol(t *testing.T) protocols.Protocol {
	t.Helper()
	p, e := protocols.ParseProtocol(exampleProtocol(t))
	if e != nil {
		t.Fatal(e)
	}
	return p
}

func fixture(t *testing.T, name string) traces.Trace {
	t.Helper()
	trace, e := traces.ParseTrace(mustRead(t, "../../examples/checkout/traces/"+name+".json"))
	if e != nil {
		t.Fatal(e)
	}
	return trace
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
	if len(args) == 2 && args[0] == "_worker" {
		m, err := evaluation.Measure(args[1])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		b, _ := cli.JSON(m, false)
		os.Stdout.Write(b)
		return 0
	}
	return 2
}

func testLaunch() checkout.Launch {
	path, _ := os.Executable()
	return checkout.Launch{Executable: path, Prefix: []string{"--"}}
}

func TestEvaluation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	result, err := evaluation.Evaluate(
		ctx,
		evaluation.Options{Repeats: 1, Sizes: []int{1, 2}, Output: t.TempDir()},
		testLaunch(),
	)
	if err != nil {
		t.Fatal(err)
	}
	r := result.Report
	equal(t, r.Passed, true)
	equal(t, r.Accuracy.Total, 7)
	equal(t, r.Accuracy.Matched, 7)
	equal(t, len(r.Scaling), 14)
	for _, s := range r.Scaling {
		if err = s.Measurement.Validate(); err != nil {
			t.Fatal(err)
		}
		if s.Events <= 0 || s.RSSAfterBytes == 0 {
			t.Fatal("missing measurement")
		}
		equal(t, s.Workflows, s.Copies)
	}
	csv := string(mustRead(t, filepath.Join(result.Directory, "samples.csv")))
	equal(t, len(strings.Split(strings.TrimSpace(csv), "\n")), 15)
	md := string(mustRead(t, filepath.Join(result.Directory, "report.md")))
	if !strings.Contains(md, "7/7 matched") {
		t.Fatal("missing summary")
	}
	mustRead(t, filepath.Join(result.Directory, "report.json"))
}

func TestInvalidEvaluationSettings(t *testing.T) {
	for _, options := range []evaluation.Options{{Repeats: 0, Sizes: []int{1}, Output: t.TempDir()}, {Repeats: 1, Sizes: []int{0}, Output: t.TempDir()}, {Repeats: 1, Sizes: []int{}, Output: t.TempDir()}} {
		if _, err := evaluation.Evaluate(context.Background(), options, testLaunch()); err == nil {
			t.Fatal("accepted invalid settings")
		}
		files, _ := os.ReadDir(options.Output)
		equal(t, len(files), 0)
	}
}

func TestMedian(t *testing.T) {
	for _, v := range []struct {
		in  []float64
		out float64
	}{{[]float64{3, 1, 2}, 2}, {[]float64{4, 1, 3, 2}, 2.5}} {
		got, err := evaluation.Median(v.in)
		if err != nil {
			t.Fatal(err)
		}
		equal(t, got, v.out)
	}
	if _, err := evaluation.Median(nil); err == nil {
		t.Fatal("accepted empty samples")
	}
}
