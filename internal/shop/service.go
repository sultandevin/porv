// Package shop is the controlled four-service application of proposal Bab III
// (order, payment, shipping, notification). Each service is its own process
// with its own SQLite store, records business events as OTLP spans, and
// appends every committed business action to a ledger kept apart from the
// telemetry path. The ledger is the independent application oracle and the
// reconciliation source for completeness.
package shop

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"porv/internal/checkout"
)

var Services = []string{"payment", "shipping", "notification", "order"}

// Operation is the request one service sends another.
type Operation struct {
	OrderID      string   `json:"orderId"`
	TraceID      string   `json:"traceId"`
	Predecessors []string `json:"predecessors"`
	Scenario     string   `json:"scenario"`
	Action       string   `json:"action,omitempty"` // payment: "fail" records a failed attempt
	DelayMs      int      `json:"delayMs,omitempty"`
	// LatencyMs is the [min, max] processing delay every service draws
	// uniformly before it commits; the order service passes it on.
	LatencyMs [2]int `json:"latencyMs"`
}

type Receipt struct {
	EventID string `json:"eventId"`
}

type Endpoints map[string]string

// LedgerEntry is one committed business action, written after the store
// commit by the service that performed it. HostTimeNs is the host clock,
// shared by all processes of one run; Seq orders entries within a service.
type LedgerEntry struct {
	Service    string `json:"service"`
	Action     string `json:"action"`
	OrderID    string `json:"orderId"`
	EventID    string `json:"eventId"`
	HostTimeNs int64  `json:"hostTimeNs"`
	Seq        int    `json:"seq"`
}

type telemetry struct {
	service string
	spans   []checkout.Span
	dropped int
}

func (t *telemetry) record(name string, in Operation, drop bool) string {
	spanID := strings.ReplaceAll(checkout.RandomID(), "-", "")[:16]
	ts := fmt.Sprint(time.Now().UnixNano())
	values := []map[string]string{}
	for _, p := range in.Predecessors {
		values = append(values, map[string]string{"stringValue": p})
	}
	span := checkout.Span{
		TraceID: in.TraceID,
		SpanID:  spanID,
		Name:    name,
		Start:   ts,
		End:     ts,
		Attributes: []checkout.Attribute{
			{Key: "order.id", Value: map[string]any{"stringValue": in.OrderID}},
			{Key: "porv.predecessors", Value: map[string]any{"arrayValue": map[string]any{"values": values}}},
		},
	}
	if drop {
		t.dropped++
	} else {
		t.spans = append(t.spans, span)
	}
	return in.TraceID + ":" + spanID
}

func (t *telemetry) export() checkout.Export {
	e := checkout.Export{ResourceSpans: []checkout.ResourceSpans{{
		Resource: checkout.Resource{
			Attributes: []checkout.Attribute{{Key: "service.name", Value: map[string]any{"stringValue": t.service}}},
		},
		ScopeSpans: []checkout.Scope{{Spans: append([]checkout.Span{}, t.spans...)}},
	}}}
	e.Porv.DroppedEvents = t.dropped
	return e
}

type service struct {
	name   string
	dir    string
	db     *sql.DB
	urls   Endpoints
	mu     sync.Mutex
	tel    *telemetry
	ledger *os.File
	seq    int
	failed bool
	sealed bool
	active int
}

func schema(name string) string {
	switch name {
	case "order":
		return "CREATE TABLE orders (id TEXT PRIMARY KEY, status TEXT NOT NULL) STRICT"
	case "payment":
		return "CREATE TABLE attempts (id TEXT PRIMARY KEY, order_id TEXT NOT NULL, status TEXT NOT NULL) STRICT"
	case "shipping":
		return "CREATE TABLE shipments (id TEXT PRIMARY KEY, order_id TEXT NOT NULL) STRICT"
	case "notification":
		return "CREATE TABLE notifications (id TEXT PRIMARY KEY, order_id TEXT NOT NULL) STRICT"
	}
	return ""
}

// commit stores the action, records its telemetry event and appends the
// ledger entry, in that order.
func (s *service) commit(table, status string, event string, in Operation, action string) (string, error) {
	var err error
	if table == "orders" {
		_, err = s.db.Exec("INSERT INTO orders VALUES (?, ?)", in.OrderID, status)
	} else if table == "attempts" {
		_, err = s.db.Exec("INSERT INTO attempts VALUES (?, ?, ?)", checkout.RandomID(), in.OrderID, status)
	} else {
		_, err = s.db.Exec("INSERT INTO "+table+" VALUES (?, ?)", checkout.RandomID(), in.OrderID)
	}
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	drop := in.Scenario == "s8-telemetry-loss" && event == "payment.succeeded"
	id := s.tel.record(event, in, drop)
	s.seq++
	entry := LedgerEntry{
		Service:    s.name,
		Action:     action,
		OrderID:    in.OrderID,
		EventID:    id,
		HostTimeNs: time.Now().UnixNano(),
		Seq:        s.seq,
	}
	b, _ := json.Marshal(entry)
	if _, err := s.ledger.Write(append(b, '\n')); err != nil {
		return "", err
	}
	return id, s.ledger.Sync()
}

func (s *service) execute(ctx context.Context, in Operation) (Receipt, error) {
	delay := in.DelayMs
	if lo, hi := in.LatencyMs[0], in.LatencyMs[1]; hi > 0 && hi >= lo {
		delay += lo + rand.Intn(hi-lo+1)
	}
	if delay > 0 {
		select {
		case <-ctx.Done():
			return Receipt{}, ctx.Err()
		case <-time.After(time.Duration(delay) * time.Millisecond):
		}
	}
	switch s.name {
	case "payment":
		if in.Action == "fail" {
			id, err := s.commit("attempts", "failed", "payment.failed", in, "payment_failed")
			return Receipt{id}, err
		}
		id, err := s.commit("attempts", "succeeded", "payment.succeeded", in, "payment_succeeded")
		return Receipt{id}, err
	case "shipping":
		id, err := s.commit("shipments", "", "shipping.started", in, "shipping_started")
		return Receipt{id}, err
	case "notification":
		id, err := s.commit("notifications", "", "notification.sent", in, "notification_sent")
		return Receipt{id}, err
	case "order":
		return s.orchestrate(ctx, in)
	}
	return Receipt{}, fmt.Errorf("unknown service %s", s.name)
}

func post(ctx context.Context, url string, in Operation) (Receipt, error) {
	var r Receipt
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	data, _ := json.Marshal(in)
	req, err := http.NewRequestWithContext(ctx, "POST", url+"/execute", bytes.NewReader(data))
	if err != nil {
		return r, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return r, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return r, err
	}
	if resp.StatusCode != 200 {
		return r, fmt.Errorf("%s: %s", url, body)
	}
	return r, json.Unmarshal(body, &r)
}

// Serve runs one service until ctx ends. GET /export seals the service and
// returns its telemetry; no request is accepted after sealing.
func Serve(ctx context.Context, name, dir string, urls Endpoints) error {
	db, err := sql.Open("sqlite3", filepath.Join(dir, "databases", name+".sqlite")+"?_busy_timeout=5000")
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema(name)); err != nil {
		return err
	}
	ledger, err := os.OpenFile(filepath.Join(dir, "ledger", name+".jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer ledger.Close()
	s := &service{name: name, dir: dir, db: db, urls: urls, tel: &telemetry{service: name}, ledger: ledger}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == "/export" {
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.active > 0 || s.failed {
				http.Error(w, "evidence is not complete", 409)
				return
			}
			s.sealed = true
			e := s.tel.export()
			if err := checkout.WriteJSON(filepath.Join(dir, "telemetry", name+".json"), e); err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
			json.NewEncoder(w).Encode(e)
			return
		}
		if r.Method != "POST" || r.URL.Path != "/execute" {
			http.NotFound(w, r)
			return
		}
		var in Operation
		d := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
		d.DisallowUnknownFields()
		if err := d.Decode(&in); err != nil || in.OrderID == "" || len(in.TraceID) != 32 {
			http.Error(w, "invalid operation", 400)
			return
		}
		s.mu.Lock()
		if s.sealed || s.failed {
			s.mu.Unlock()
			http.Error(w, "service closed", 409)
			return
		}
		s.active++
		s.mu.Unlock()
		receipt, err := s.execute(ctx, in)
		s.mu.Lock()
		s.active--
		if err != nil {
			s.failed = true
		}
		s.mu.Unlock()
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		json.NewEncoder(w).Encode(receipt)
	})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	path := filepath.Join(dir, name+".ready.json")
	if err = checkout.WriteJSON(path+".tmp", map[string]string{"url": "http://" + listener.Addr().String()}); err == nil {
		err = os.Rename(path+".tmp", path)
	}
	if err != nil {
		server.Close()
		return err
	}
	select {
	case <-ctx.Done():
		server.Close()
		<-done
		return nil
	case err = <-done:
		if err == http.ErrServerClosed {
			return nil
		}
		return err
	}
}
