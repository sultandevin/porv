package protocol_test

import (
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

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

func TestYAMLCoreScalars(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  int64
	}{
		{"010", 10},
		{"012", 12},
		{"009", 9},
		{"+010", 10},
		{"0o10", 8},
		{"0x10", 16},
		{"1e1", 10},
		{"!!int 010", 10},
		{"!!float 010", 10},
		{"&limit 010", 10},
	} {
		t.Run(tc.value, func(t *testing.T) {
			p, err := protocols.ParseProtocol(
				strings.ReplaceAll(exampleProtocol(t), "max_occurrences: 1", "max_occurrences: "+tc.value),
			)
			if err != nil {
				t.Fatal(err)
			}
			equal(t, *p.Rules[2].MaxOccurrences, tc.want)
		})
	}
	for _, value := range []string{"0b10", "1_0", "-0o10", "0X10", "'010'"} {
		t.Run("reject "+value, func(t *testing.T) {
			if _, err := protocols.ParseProtocol(strings.ReplaceAll(exampleProtocol(t), "max_occurrences: 1", "max_occurrences: "+value)); err == nil {
				t.Fatal("accepted a string as an occurrence bound")
			}
		})
	}
}

func TestYAMLScalarVerdicts(t *testing.T) {
	source := `name: &day 2026-10-05
correlation: {attribute: order.id}
events:
  day: {match: {name: *day}}
rules:
  - {id: bound, event: day, max_occurrences: &limit 010}
  - {id: aliased_bound, event: day, max_occurrences: *limit}
`
	p, err := protocols.ParseProtocol(source)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, p.Name, "2026-10-05")
	equal(t, p.Events["day"].Match.Name, "2026-10-05")
	equal(t, *p.Rules[1].MaxOccurrences, int64(10))
	trace := traces.Trace{Complete: true}
	for i := 0; i < 9; i++ {
		trace.Events = append(
			trace.Events,
			traces.Event{ID: fmt.Sprint(i), Type: "2026-10-05", Correlation: map[string]string{"order.id": "one"}},
		)
	}
	equal(t, verification.Verify(p, trace).Status, verification.Valid)
	zero := int64(0)
	p.Rules[0].MaxOccurrences = &zero
	equal(t, verification.Verify(p, trace).Status, verification.Invalid)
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

func TestProtocolValidation(t *testing.T) {
	source := exampleProtocol(t)
	cases := []string{
		strings.ReplaceAll(source, "before: payment_succeeded", "before: nonexistent"),
		strings.ReplaceAll(source, "id: stock_before_shipping", "id: payment_before_shipping"),
		strings.ReplaceAll(source, "max_occurrences: 1", "max_occurrences: -1"),
		strings.ReplaceAll(source, "max_occurrences: 1", "max_occurrences: 1\n    typo: true"),
		source + "\nname: duplicate",
		"name: [",
		strings.ReplaceAll(source, "max_occurrences: 1", "max_occurrences: 9007199254740992"),
		strings.ReplaceAll(source, "max_occurrences: 1", "max_occurrences: null"),
		strings.ReplaceAll(source, "max_occurrences: 1", "max_occurrences: 0.5"),
		"name: &a [*a]",
	}
	for i, s := range cases {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			if _, err := protocols.ParseProtocol(s); err == nil {
				t.Fatal("accepted invalid protocol")
			}
		})
	}
	t.Run("zero bound", func(t *testing.T) {
		p, err := protocols.ParseProtocol(strings.ReplaceAll(source, "max_occurrences: 1", "max_occurrences: 0"))
		if err != nil {
			t.Fatal(err)
		}
		equal(t, *p.Rules[2].MaxOccurrences, int64(0))
	})
}
