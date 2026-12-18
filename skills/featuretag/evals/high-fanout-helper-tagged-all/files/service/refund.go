package service

import (
	"context"
	"fmt"

	"example.com/payouts/store"
)

type RefundService struct{ refunds store.RefundStore }

func NewRefundService(r store.RefundStore) *RefundService { return &RefundService{refunds: r} }

func (s *RefundService) Create(ctx context.Context, orderID, amountCents int64) (*store.Refund, error) {
	rs, err := s.CreateBulk(ctx, []*store.Refund{{OrderID: orderID, AmountCents: amountCents}})
	if err != nil {
		return nil, err
	}
	return rs[0], nil
}

func (s *RefundService) CreateBulk(ctx context.Context, rs []*store.Refund) ([]*store.Refund, error) {
	for _, r := range rs {
		if r.AmountCents <= 0 {
			return nil, fmt.Errorf("refund for order %d: amount must be positive", r.OrderID)
		}
	}
	if err := s.refunds.InsertRefunds(ctx, rs); err != nil {
		return nil, err
	}
	return rs, nil
}
