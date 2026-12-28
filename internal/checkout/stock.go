package checkout

import (
	"context"
	"database/sql"
	"time"
)

func Reserve(db *sql.DB, id string) error {
	return transaction(db, func(tx *sql.Tx) error {
		var available int
		if err := tx.QueryRow("UPDATE inventory SET available = available - 1 WHERE sku = ? AND available >= 1 RETURNING available", "demo-item").Scan(&available); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT INTO reservations VALUES (?, ?, ?)", id, "demo-item", 1)
		return err
	})
}

func initializeStock(db *sql.DB) error {
	for _, s := range []string{"CREATE TABLE inventory (sku TEXT PRIMARY KEY, available INTEGER NOT NULL CHECK (available >= 0)) STRICT", "CREATE TABLE reservations (order_id TEXT PRIMARY KEY, sku TEXT NOT NULL, quantity INTEGER NOT NULL) STRICT", "INSERT INTO inventory VALUES ('demo-item', 10)"} {
		if _, err := db.Exec(s); err != nil {
			return err
		}
	}
	return nil
}

func executeStock(ctx context.Context, db *sql.DB, t *Telemetry, input Operation) (Receipt, error) {
	delay := 10 * time.Millisecond
	if input.Scenario == "healthy-payment-first" {
		delay = 150 * time.Millisecond
	}
	select {
	case <-ctx.Done():
		return Receipt{}, ctx.Err()
	case <-time.After(delay):
	}
	if err := Reserve(db, input.OrderID); err != nil {
		return Receipt{}, err
	}
	return Receipt{t.Record("stock.reserved", input)}, nil
}
