package trace

type Event struct {
	ID           string            `json:"id"`
	Type         string            `json:"type"`
	Service      string            `json:"service"`
	TraceID      string            `json:"traceId"`
	SpanID       string            `json:"spanId"`
	Correlation  map[string]string `json:"correlation"`
	Attributes   map[string]any    `json:"attributes"`
	Timestamp    any               `json:"timestamp,omitempty"`
	Predecessors []string          `json:"predecessors"`
}
type Trace struct {
	Events   []Event  `json:"events"`
	Complete bool     `json:"complete"`
	Issues   []string `json:"issues"`
}
