// Package pg is the Postgres implementation of the store interfaces.
package pg

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/awbuana/featuretag/example/store"
)

var (
	_ store.UserStore    = (*DB)(nil)
	_ store.InvoiceStore = (*DB)(nil)
)

type DB struct {
	db *sql.DB
}

func New(db *sql.DB) *DB {
	return &DB{db: db}
}

// withTx runs fn inside a transaction. Every write path goes through it, so a
// change here can break any feature.
//
//featuretag:all // every write path goes through here
func (d *DB) withTx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}
