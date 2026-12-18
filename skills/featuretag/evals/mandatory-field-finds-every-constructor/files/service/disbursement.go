package service

import (
	"context"

	"example.com/payouts/store"
)

const (
	DisbursementPending = "pending"
	DisbursementSent    = "sent"
	DisbursementFailed  = "failed"
)

type DisbursementService struct{ disbursements store.DisbursementStore }

func NewDisbursementService(d store.DisbursementStore) *DisbursementService {
	return &DisbursementService{disbursements: d}
}

// CreateBulk schedules one pending payout per refund.
func (s *DisbursementService) CreateBulk(ctx context.Context, refunds []*store.Refund) ([]*store.Disbursement, error) {
	ds := make([]*store.Disbursement, 0, len(refunds))
	for _, r := range refunds {
		ds = append(ds, &store.Disbursement{RefundID: r.ID, AmountCents: r.AmountCents, Status: DisbursementPending})
	}
	if err := s.disbursements.InsertDisbursements(ctx, ds); err != nil {
		return nil, err
	}
	return ds, nil
}

func (s *DisbursementService) Get(ctx context.Context, id int64) (*store.Disbursement, error) {
	return s.disbursements.GetDisbursement(ctx, id)
}

func (s *DisbursementService) Resend(ctx context.Context, id int64) error {
	return s.disbursements.UpdateStatus(ctx, id, DisbursementPending)
}
