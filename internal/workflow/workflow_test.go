package workflow

import (
	"os"
	"testing"
)

func checkoutDFA(t *testing.T) *DFA {
	t.Helper()
	src, err := os.ReadFile("../../examples/workflow/checkout.yaml")
	if err != nil {
		t.Fatal(err)
	}
	m, err := ParseModel(string(src))
	if err != nil {
		t.Fatal(err)
	}
	d, err := m.Compile()
	if err != nil {
		t.Fatal(err)
	}
	return d
}

type ev struct {
	id, typ, svc string
	time         int64
	preds        []string
}

func obs(d *DFA, complete bool, events ...ev) *Observation {
	o := &Observation{Key: "42", Complete: complete}
	index := map[string]int{}
	for i, e := range events {
		index[e.id] = i
	}
	for _, e := range events {
		n := Node{ID: e.id, Service: e.svc, Symbol: d.SymbolOf(e.typ), Time: e.time, HasTime: true}
		for _, p := range e.preds {
			n.Preds = append(n.Preds, index[p])
		}
		o.Nodes = append(o.Nodes, n)
	}
	return o
}

// Tabel 3.3: shipping's clock lags 400 ms.
func workedExample(d *DFA) *Observation {
	return obs(d, true,
		ev{"e1", "order.created", "order", 120, nil},
		ev{"e2", "payment.succeeded", "payment", 410, []string{"e1"}},
		ev{"e3", "shipping.started", "shipping", 250, []string{"e2"}},
		ev{"e4", "notification.sent", "notification", 630, []string{"e2"}},
	)
}

func TestWorkedExample(t *testing.T) {
	d := checkoutDFA(t)
	o := workedExample(d)
	for _, local := range []bool{false, true} {
		r := Check(o, d, Options{Limits: DefaultLimits, LocalCheck: local})
		if r.Verdict != Compatible || len(r.Witness) != 4 || r.Witness[2] != "e3" {
			t.Fatalf("local=%v: %+v", local, r)
		}
	}
	if r := Timestamp(o, d); r.Verdict != Incompatible {
		t.Fatalf("raw timestamp should reject cspn: %+v", r)
	}
	if r := Topological(o, d); r.Verdict != Compatible {
		t.Fatalf("topological: %+v", r)
	}
	bound := func(Node) (int64, bool) { return 500, true }
	if r := Interval(o, d, bound, 1); r.Verdict != Inconclusive {
		t.Fatalf("interval should abstain: %+v", r)
	}
	if a, total, ok := EnumerateOrders(o, d, 1000); !ok || a != 2 || total != 2 {
		t.Fatalf("oracle %d/%d", a, total)
	}
	if a, total, _ := CountExtensions(o, d); a != 2 || total != 2 {
		t.Fatalf("dp %v/%v", a, total)
	}
}

// S4 wrong variant: shipping is recorded before payment.
func TestEarlyShippingRejectedButMultitraceAccepts(t *testing.T) {
	d := checkoutDFA(t)
	o := obs(d, true,
		ev{"e1", "order.created", "order", 1, nil},
		ev{"e2", "payment.succeeded", "payment", 4, []string{"e1", "e3"}},
		ev{"e3", "shipping.started", "shipping", 2, []string{"e1"}},
		ev{"e4", "notification.sent", "notification", 3, []string{"e1"}},
	)
	for _, local := range []bool{false, true} {
		if r := Check(o, d, Options{Limits: DefaultLimits, LocalCheck: local}); r.Verdict != Incompatible {
			t.Fatalf("local=%v %+v", local, r)
		}
	}
	if r := Multitrace(o, d, DefaultLimits); r.Verdict != Compatible {
		t.Fatalf("multitrace should accept: %+v", r)
	}
}

// S6: duplicate shipment is rejected by the shipping projection.
func TestDuplicateShipmentLocalError(t *testing.T) {
	d := checkoutDFA(t)
	o := obs(d, true,
		ev{"e1", "order.created", "order", 1, nil},
		ev{"e2", "payment.succeeded", "payment", 2, []string{"e1"}},
		ev{"e3", "shipping.started", "shipping", 3, []string{"e2"}},
		ev{"e4", "notification.sent", "notification", 4, []string{"e2"}},
		ev{"e5", "shipping.started", "shipping", 5, []string{"e3"}},
	)
	r := Check(o, d, Options{Limits: DefaultLimits, LocalCheck: true})
	if r.Verdict != Incompatible || r.LocalService != "shipping" {
		t.Fatalf("%+v", r)
	}
	if r := Check(o, d, Options{Limits: DefaultLimits}); r.Verdict != Incompatible {
		t.Fatalf("%+v", r)
	}
}

// S5: payment never happened; the payment projection rejects the empty word.
func TestMissingPaymentLocalError(t *testing.T) {
	d := checkoutDFA(t)
	o := obs(d, true,
		ev{"e1", "order.created", "order", 1, nil},
		ev{"e3", "shipping.started", "shipping", 3, []string{"e1"}},
		ev{"e4", "notification.sent", "notification", 4, []string{"e1"}},
	)
	if r := Check(o, d, Options{Limits: DefaultLimits, LocalCheck: true}); r.Verdict != Incompatible ||
		r.LocalService != "payment" {
		t.Fatalf("%+v", r)
	}
}

func TestEvidenceGateAndCutoff(t *testing.T) {
	d := checkoutDFA(t)
	o := workedExample(d)
	o.Complete = false
	if r := Check(o, d, Options{Limits: DefaultLimits}); r.Verdict != Inconclusive {
		t.Fatalf("%+v", r)
	}
	o = workedExample(d)
	o.Nodes[0].Preds = []int{3} // cycle e1 -> e2 -> e4 -> e1
	if r := Check(o, d, Options{Limits: DefaultLimits}); r.Verdict != Inconclusive {
		t.Fatalf("%+v", r)
	}
	o = workedExample(d)
	if r := Check(o, d, Options{Limits: Limits{MaxConfigs: 2}}); r.Verdict != Inconclusive {
		t.Fatalf("cutoff must be inconclusive: %+v", r)
	}
}

func TestWidth(t *testing.T) {
	d := checkoutDFA(t)
	if w := workedExample(d).Width(); w != 2 {
		t.Fatalf("width %d", w)
	}
}
