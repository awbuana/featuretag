package service

import (
	"context"

	"example.com/payouts/store"
)

type CommissionService struct{ commissions store.CommissionStore }

func NewCommissionService(c store.CommissionStore) *CommissionService {
	return &CommissionService{commissions: c}
}

func (s *CommissionService) Get(ctx context.Context, orderID int64) (*store.Commission, error) {
	return s.commissions.GetCommission(ctx, orderID)
}

// Reverse claws back the commission paid on each refunded order.
func (s *CommissionService) Reverse(ctx context.Context, orderIDs []int64) error {
	for _, id := range orderIDs {
		if err := s.commissions.MarkReversed(ctx, id); err != nil {
			return err
		}
	}
	return nil
}
