package store

import "context"

type Refund struct {
	ID          int64
	OrderID     int64
	AmountCents int64
}

type Disbursement struct {
	ID          int64
	RefundID    int64
	AmountCents int64
	Status      string
}

type Commission struct {
	OrderID     int64
	AmountCents int64
	Reversed    bool
}

type RefundStore interface {
	InsertRefunds(ctx context.Context, rs []*Refund) error
}

type DisbursementStore interface {
	InsertDisbursements(ctx context.Context, ds []*Disbursement) error
	GetDisbursement(ctx context.Context, id int64) (*Disbursement, error)
	UpdateStatus(ctx context.Context, id int64, status string) error
}

type CommissionStore interface {
	GetCommission(ctx context.Context, orderID int64) (*Commission, error)
	MarkReversed(ctx context.Context, orderID int64) error
}
