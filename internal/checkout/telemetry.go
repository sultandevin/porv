package checkout

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
)

func RandomID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	b[6] = (b[6] & 15) | 64
	b[8] = (b[8] & 63) | 128
	s := hex.EncodeToString(b[:])
	return s[:8] + "-" + s[8:12] + "-" + s[12:16] + "-" + s[16:20] + "-" + s[20:]
}

type Attribute struct {
	Key   string         `json:"key"`
	Value map[string]any `json:"value"`
}
type Span struct {
	TraceID    string      `json:"traceId"`
	SpanID     string      `json:"spanId"`
	Name       string      `json:"name"`
	Start      string      `json:"startTimeUnixNano"`
	End        string      `json:"endTimeUnixNano"`
	Attributes []Attribute `json:"attributes"`
}
type Scope struct {
	Spans []Span `json:"spans"`
}
type Resource struct {
	Attributes []Attribute `json:"attributes"`
}
type ResourceSpans struct {
	Resource   Resource `json:"resource"`
	ScopeSpans []Scope  `json:"scopeSpans"`
}
type Export struct {
	Porv struct {
		Complete      bool `json:"complete"`
		DroppedEvents int  `json:"droppedEvents"`
	} `json:"porv"`
	ResourceSpans []ResourceSpans `json:"resourceSpans"`
}
type Telemetry struct {
	Service string
	spans   []Span
	dropped map[string]bool
}

func (t *Telemetry) Record(name string, input Operation) string {
	spanID := strings.ReplaceAll(RandomID(), "-", "")[:16]
	offset := int64(0)
	if input.Scenario == "clock-skew" {
		offset = map[string]int64{"payment": 300000, "stock": 120000, "shipping": -300000}[t.Service]
	}
	timestamp := fmt.Sprint((time.Now().UnixMilli() + offset) * 1000000)
	values := []map[string]string{}
	for _, s := range input.Predecessors {
		values = append(values, map[string]string{"stringValue": s})
	}
	t.spans = append(
		t.spans,
		Span{
			input.TraceID,
			spanID,
			name,
			timestamp,
			timestamp,
			[]Attribute{
				{"order.id", map[string]any{"stringValue": input.OrderID}},
				{"porv.predecessors", map[string]any{"arrayValue": map[string]any{"values": values}}},
			},
		},
	)
	if input.Scenario == "dropped-telemetry" && name == "payment.succeeded" {
		if t.dropped == nil {
			t.dropped = map[string]bool{}
		}
		t.dropped[spanID] = true
	}
	return input.TraceID + ":" + spanID
}

func (t *Telemetry) Export() Export {
	spans := []Span{}
	for _, s := range t.spans {
		if !t.dropped[s.SpanID] {
			spans = append(spans, s)
		}
	}
	e := Export{
		ResourceSpans: []ResourceSpans{
			{Resource{[]Attribute{{"service.name", map[string]any{"stringValue": t.Service}}}}, []Scope{{spans}}},
		},
	}
	e.Porv.DroppedEvents = len(t.dropped)
	return e
}
