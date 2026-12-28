package cli_test

import (
	"path/filepath"
	"strings"
	"testing"

	"porv/internal/cli"
	protocols "porv/internal/protocol"
	traces "porv/internal/trace"
	"porv/internal/verification"
)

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

func TestFormatResults(t *testing.T) {
	p := protocol(t)
	files, err := filepath.Glob("../../examples/checkout/traces/*.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		t.Run(filepath.Base(file), func(t *testing.T) {
			name := strings.TrimSuffix(filepath.Base(file), ".json")
			r := verification.Verify(p, fixture(t, name))
			equal(t, cli.FormatResult(r, "json"), string(mustRead(t, "../../testdata/results/"+filepath.Base(file))))
		})
	}
	r := verification.Verify(p, fixture(t, "invalid-missing-payment"))
	equal(t, cli.FormatResult(r, "text"), string(mustRead(t, "../../testdata/ordering.txt")))
	equal(t, cli.FormatResult(r, "json"), string(mustRead(t, "../../testdata/ordering.json")))
}
