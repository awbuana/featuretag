package pg

import (
	"context"
	"database/sql"
	"errors"

	"github.com/awbuana/featuretag/example/store"
)

func (d *DB) GetUser(ctx context.Context, id int64) (*store.User, error) {
	u := &store.User{}
	err := d.db.QueryRowContext(ctx,
		`SELECT id, email, name FROM users WHERE id = $1`, id,
	).Scan(&u.ID, &u.Email, &u.Name)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, store.ErrNotFound
	}
	return u, err
}

func (d *DB) CreateUser(ctx context.Context, u *store.User) error {
	return d.withTx(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx,
			`INSERT INTO users (email, name) VALUES ($1, $2) RETURNING id`, u.Email, u.Name,
		).Scan(&u.ID)
	})
}
