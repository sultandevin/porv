package checkout

import (
	"database/sql"
)

func initializeShipping(db *sql.DB) error {
	_, err := db.Exec(
		"CREATE TABLE shipments (id TEXT PRIMARY KEY, order_id TEXT NOT NULL, status TEXT NOT NULL) STRICT",
	)
	return err
}

func executeShipping(db *sql.DB, t *Telemetry, input Operation) (Receipt, error) {
	if err := mutate(db, "INSERT INTO shipments VALUES (?, ?, ?)", RandomID(), input.OrderID, "created"); err != nil {
		return Receipt{}, err
	}
	return Receipt{t.Record("order.shipped", input)}, nil
}
