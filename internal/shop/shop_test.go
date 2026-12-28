package shop

import "testing"

func TestAppFacts(t *testing.T) {
	e := func(action string, at int64, seq int) LedgerEntry {
		return LedgerEntry{Action: action, HostTimeNs: at, Seq: seq}
	}
	cases := []struct {
		name  string
		in    []LedgerEntry
		fault bool
	}{
		{
			"normal",
			[]LedgerEntry{
				e("order_created", 1, 1),
				e("payment_succeeded", 2, 1),
				e("shipping_started", 3, 1),
				e("notification_sent", 4, 1),
			},
			false,
		},
		{
			"early shipping",
			[]LedgerEntry{
				e("order_created", 1, 1),
				e("shipping_started", 2, 1),
				e("payment_succeeded", 3, 1),
				e("notification_sent", 4, 1),
			},
			true,
		},
		{
			"no payment",
			[]LedgerEntry{e("order_created", 1, 1), e("shipping_started", 2, 1), e("notification_sent", 4, 1)},
			true,
		},
		{
			"two shipments",
			[]LedgerEntry{
				e("payment_succeeded", 2, 1),
				e("shipping_started", 3, 1),
				e("shipping_started", 4, 2),
				e("notification_sent", 5, 1),
			},
			true,
		},
		{
			"retry ok",
			[]LedgerEntry{
				e("payment_failed", 2, 1),
				e("payment_succeeded", 3, 2),
				e("shipping_started", 4, 1),
				e("notification_sent", 5, 1),
			},
			false,
		},
		{
			"failure after success",
			[]LedgerEntry{
				e("payment_succeeded", 2, 1),
				e("payment_failed", 3, 2),
				e("shipping_started", 4, 1),
				e("notification_sent", 5, 1),
			},
			true,
		},
	}
	for _, c := range cases {
		if got, reasons := AppFacts(c.in); got != c.fault {
			t.Errorf("%s: fault=%v %v", c.name, got, reasons)
		}
	}
}

func TestModelParses(t *testing.T) {
	if _, d, err := Model(); err != nil || d.SymbolOf("payment.failed") < 0 {
		t.Fatal(err)
	}
}
