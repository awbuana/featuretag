package pg

import (
	"context"
	"database/sql"
	"errors"

	"github.com/awbuana/featuretag/example/store"
)

func (d *DB) GetInvoice(ctx context.Context, id int64) (*store.Invoice, error) {
	inv := &store.Invoice{}
	err := d.db.QueryRowContext(ctx,
		`SELECT id, user_id, amount_cents, status FROM invoices WHERE id = $1`, id,
	).Scan(&inv.ID, &inv.UserID, &inv.AmountCents, &inv.Status)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, store.ErrNotFound
	}
	return inv, err
}

func (d *DB) CreateInvoice(ctx context.Context, inv *store.Invoice) error {
	return d.withTx(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx,
			`INSERT INTO invoices (user_id, amount_cents, status) VALUES ($1, $2, $3) RETURNING id`,
			inv.UserID, inv.AmountCents, inv.Status,
		).Scan(&inv.ID)
	})
}

func (d *DB) MarkPaid(ctx context.Context, id int64) error {
	return d.withTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`UPDATE invoices SET status = $2 WHERE id = $1 AND status = $3`,
			id, store.InvoicePaid, store.InvoiceOpen,
		)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return store.ErrNotFound
		}
		return nil
	})
}
