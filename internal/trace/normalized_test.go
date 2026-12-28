package trace_test

import (
	"os"
	"reflect"
	"testing"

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

func TestNormalizedValidation(t *testing.T) {
	for _, s := range []string{`{"events":null}`, `{"events":[],"complete":null}`, `{"events":[],"extra":1}`, `{"events":[]} {}`, `{"events":[{"id":"a","type":"x","traceId":"t","spanId":"s","predecessors":null}]}`, `{"events":[{"id":"a","type":"x","traceId":"t","spanId":"s","correlation":{"x":1}}]}`} {
		if _, err := traces.ParseTrace([]byte(s)); err == nil {
			t.Fatalf("accepted %s", s)
		}
	}
}
