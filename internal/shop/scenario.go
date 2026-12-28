package shop

import (
	"context"
	"fmt"
	"sort"
)

// Scenario is one live controlled execution profile. Clock shifts (S3) and
// evidence defects (S9) are derived offline from S2 runs so they keep the
// same events and edges; S10 (model alternatives) is covered by the
// synthetic mixed-acceptance class.
type Scenario struct {
	Name     string
	Family   string
	AppFault bool   // ground truth from the scenario design; the ledger must agree
	Expect   string // expected observation label: compatible, incompatible, inconclusive
	Note     string
}

var Scenarios = []Scenario{
	{"s1-sequential", "S1", false, "compatible", "payment, then shipping, then notification"},
	{"s2-concurrent", "S2", false, "compatible", "shipping and notification run concurrently after payment"},
	{
		"s4-early-shipping",
		"S4",
		true,
		"incompatible",
		"order ships first and charges after shipping confirms; edge s->p recorded",
	},
	{
		"s5-missing-payment",
		"S5",
		true,
		"incompatible",
		"payment is never attempted; closed workflow with complete evidence",
	},
	{"s6-duplicate-shipping", "S6", true, "incompatible", "two real shipments"},
	{
		"s7-unordered-prerequisite",
		"S7",
		true,
		"compatible",
		"payment and shipping start together; shipping commits first; no recorded edge between them",
	},
	{"s8-telemetry-loss", "S8", false, "inconclusive", "payment.succeeded is dropped at export; completeness revoked"},
	{
		"s11-retry",
		"S11",
		false,
		"compatible",
		"first payment attempt fails, retry succeeds, then shipping and notification",
	},
	{
		"s11-retry-early-shipping",
		"S11",
		true,
		"incompatible",
		"shipping starts after the failed attempt, before the retry succeeds",
	},
	{"s11-retry-out-of-order", "S11", true, "incompatible", "payment records success and then a failure"},
}

func Find(name string) (Scenario, bool) {
	for _, s := range Scenarios {
		if s.Name == name {
			return s, true
		}
	}
	return Scenario{}, false
}

func (s *service) orchestrate(ctx context.Context, in Operation) (Receipt, error) {
	created, err := s.commit("orders", "created", "order.created", in, "order_created")
	if err != nil {
		return Receipt{}, err
	}
	call := func(svc string, action string, delay int, preds ...string) (string, error) {
		op := in
		op.Action, op.DelayMs, op.Predecessors = action, delay, preds
		r, err := post(ctx, s.urls[svc], op)
		return r.EventID, err
	}
	type res struct {
		id  string
		err error
	}
	async := func(svc string, delay int, preds ...string) chan res {
		ch := make(chan res, 1)
		go func() { id, err := call(svc, "", delay, preds...); ch <- res{id, err} }()
		return ch
	}
	both := func(a, b chan res) error {
		x, y := <-a, <-b
		if x.err != nil {
			return x.err
		}
		return y.err
	}
	var p, sh, f string
	switch in.Scenario {
	case "s1-sequential":
		if p, err = call("payment", "", 0, created); err != nil {
			return Receipt{}, err
		}
		if sh, err = call("shipping", "", 0, p); err != nil {
			return Receipt{}, err
		}
		_, err = call("notification", "", 0, sh)
	case "s2-concurrent", "s8-telemetry-loss":
		if p, err = call("payment", "", 0, created); err != nil {
			return Receipt{}, err
		}
		err = both(async("shipping", 0, p), async("notification", 0, p))
	case "s4-early-shipping":
		if sh, err = call("shipping", "", 0, created); err != nil {
			return Receipt{}, err
		}
		if p, err = call("payment", "", 0, sh); err != nil {
			return Receipt{}, err
		}
		_, err = call("notification", "", 0, p)
	case "s5-missing-payment":
		err = both(async("shipping", 0, created), async("notification", 0, created))
	case "s6-duplicate-shipping":
		if p, err = call("payment", "", 0, created); err != nil {
			return Receipt{}, err
		}
		if sh, err = call("shipping", "", 0, p); err != nil {
			return Receipt{}, err
		}
		err = both(async("shipping", 0, sh), async("notification", 0, p))
	case "s7-unordered-prerequisite":
		// Prerequisite enforcement disabled: payment is slow, shipping is not
		// told to wait, and neither call carries the other's event.
		pc, sc := async("payment", 150, created), async("shipping", 0, created)
		pr, sr := <-pc, <-sc
		if pr.err != nil {
			return Receipt{}, pr.err
		}
		if sr.err != nil {
			return Receipt{}, sr.err
		}
		_, err = call("notification", "", 0, pr.id)
	case "s11-retry":
		if f, err = call("payment", "fail", 0, created); err != nil {
			return Receipt{}, err
		}
		if p, err = call("payment", "", 0, f); err != nil {
			return Receipt{}, err
		}
		err = both(async("shipping", 0, p), async("notification", 0, p))
	case "s11-retry-early-shipping":
		if f, err = call("payment", "fail", 0, created); err != nil {
			return Receipt{}, err
		}
		if sh, err = call("shipping", "", 0, f); err != nil {
			return Receipt{}, err
		}
		if p, err = call("payment", "", 0, f, sh); err != nil {
			return Receipt{}, err
		}
		_, err = call("notification", "", 0, p)
	case "s11-retry-out-of-order":
		if p, err = call("payment", "", 0, created); err != nil {
			return Receipt{}, err
		}
		if _, err = call("payment", "fail", 0, p); err != nil {
			return Receipt{}, err
		}
		err = both(async("shipping", 0, p), async("notification", 0, p))
	default:
		return Receipt{}, fmt.Errorf("unknown scenario %s", in.Scenario)
	}
	return Receipt{created}, err
}

// AppFacts checks the business requirements on the ledger alone, using the
// shared host clock and per-service sequence numbers; it never looks at
// telemetry or verifier output. Requirements: a successful payment precedes
// every shipment; exactly one shipment and one notification; no failed
// payment attempt after the successful one.
func AppFacts(entries []LedgerEntry) (fault bool, reasons []string) {
	sort.Slice(entries, func(i, j int) bool { return entries[i].HostTimeNs < entries[j].HostTimeNs })
	var paid int64 = -1
	var paidSeq int
	ships, notes := 0, 0
	for _, e := range entries {
		switch e.Action {
		case "payment_succeeded":
			if paid < 0 {
				paid, paidSeq = e.HostTimeNs, e.Seq
			}
		case "shipping_started":
			ships++
			if paid < 0 || e.HostTimeNs < paid {
				reasons = append(reasons, "shipment without an earlier successful payment")
			}
		case "notification_sent":
			notes++
		}
	}
	for _, e := range entries {
		if e.Action == "payment_failed" && paid >= 0 && e.Seq > paidSeq {
			reasons = append(reasons, "failed payment attempt recorded after success")
		}
	}
	if ships != 1 {
		reasons = append(reasons, fmt.Sprintf("%d shipments", ships))
	}
	if notes != 1 {
		reasons = append(reasons, fmt.Sprintf("%d notifications", notes))
	}
	return len(reasons) > 0, reasons
}
