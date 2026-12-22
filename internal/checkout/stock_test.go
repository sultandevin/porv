package checkout_test

import (
	"testing"

	"porv/internal/checkout"
)

func TestReservationRollback(t *testing.T) {
	db, err := checkout.OpenStore(":memory:", "stock")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = checkout.Reserve(db, "order-1"); err != nil {
		t.Fatal(err)
	}
	if err = checkout.Reserve(db, "order-1"); err == nil {
		t.Fatal("duplicate reservation succeeded")
	}
	var available int
	if err = db.QueryRow("SELECT available FROM inventory").Scan(&available); err != nil {
		t.Fatal(err)
	}
	equal(t, available, 9)
}
