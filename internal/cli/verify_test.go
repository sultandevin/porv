package cli_test

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"

	"porv/internal/cli"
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
			os.Exit(cli.Run(os.Args[i+1:], os.Stdout, os.Stderr))
		}
	}
	os.Exit(m.Run())
}

func cliProcess(args ...string) (int, string, string) {
	command := exec.Command(os.Args[0], append([]string{"--"}, args...)...)
	var out, stderr bytes.Buffer
	command.Stdout = &out
	command.Stderr = &stderr
	err := command.Run()
	code := 0
	if err != nil {
		if e, ok := err.(*exec.ExitError); ok {
			code = e.ExitCode()
		} else {
			code = -1
		}
	}
	return code, out.String(), stderr.String()
}

func TestCLISubprocess(t *testing.T) {
	for name, code := range map[string]int{"valid-otlp": 0, "invalid-missing-payment": 1, "inconclusive-cycle": 3} {
		t.Run(name, func(t *testing.T) {
			actual, out, stderr := cliProcess(
				"verify",
				"--protocol",
				"../../examples/checkout/protocol.yaml",
				"--trace",
				"../../examples/checkout/traces/"+name+".json",
				"--format",
				"json",
			)
			equal(t, actual, code)
			equal(t, stderr, "")
			var r verification.VerificationResult
			if err := json.Unmarshal([]byte(out), &r); err != nil {
				t.Fatal(err)
			}
			equal(t, string(r.Status), strings.Split(name, "-")[0])
		})
	}
	t.Run("text and help", func(t *testing.T) {
		code, out, stderr := cliProcess(
			"verify",
			"--protocol",
			"../../examples/checkout/protocol.yaml",
			"--trace",
			"../../examples/checkout/traces/valid-concurrent.json",
		)
		equal(t, code, 0)
		equal(t, stderr, "")
		equal(t, out, "VALID  checkout\n\nVALID  order.id=ORD-123\n")
		code, _, _ = cliProcess("--help")
		equal(t, code, 0)
	})
	t.Run("input errors", func(t *testing.T) {
		for _, args := range [][]string{{}, {"verify", "--wat", "x"}, {"verify", "--format", "xml"}, {"verify", "--trace", "a", "--trace", "b"}} {
			code, _, _ := cliProcess(args...)
			equal(t, code, 2)
		}
		code, out, stderr := cliProcess(
			"verify",
			"--protocol",
			"missing.yaml",
			"--trace",
			"missing.json",
			"--format",
			"json",
		)
		equal(t, code, 2)
		equal(t, out, "")
		var errorOutput map[string]any
		if err := json.Unmarshal([]byte(stderr), &errorOutput); err != nil {
			t.Fatal(err)
		}
		equal(t, errorOutput["status"], "input_error")
	})
}
