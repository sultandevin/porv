package checkout

import (
	"context"
	"database/sql"
	"time"
)

func initializePayment(db *sql.DB) error {
	_, err := db.Exec(
		"CREATE TABLE payments (order_id TEXT PRIMARY KEY, amount_cents INTEGER NOT NULL, status TEXT NOT NULL) STRICT",
	)
	return err
}

func executePayment(ctx context.Context, db *sql.DB, t *Telemetry, input Operation) (Receipt, error) {
	delay := 150 * time.Millisecond
	if input.Scenario == "healthy-payment-first" {
		delay = 10 * time.Millisecond
	}
	select {
	case <-ctx.Done():
		return Receipt{}, ctx.Err()
	case <-time.After(delay):
	}
	if err := mutate(db, "INSERT INTO payments VALUES (?, ?, ?)", input.OrderID, 2500, "succeeded"); err != nil {
		return Receipt{}, err
	}
	return Receipt{t.Record("payment.succeeded", input)}, nil
}
