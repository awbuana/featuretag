// Package store defines the persistence contracts the service layer depends on.
package store

import (
	"context"
	"errors"
)

var ErrNotFound = errors.New("not found")

const (
	InvoiceOpen = "open"
	InvoicePaid = "paid"
)

type User struct {
	ID    int64
	Email string
	Name  string
}

type Invoice struct {
	ID          int64
	UserID      int64
	AmountCents int64
	Status      string
}

type UserStore interface {
	GetUser(ctx context.Context, id int64) (*User, error)
	CreateUser(ctx context.Context, u *User) error
}

type InvoiceStore interface {
	GetInvoice(ctx context.Context, id int64) (*Invoice, error)
	CreateInvoice(ctx context.Context, inv *Invoice) error
	MarkPaid(ctx context.Context, id int64) error
}
