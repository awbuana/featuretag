// Package job holds scheduled jobs. Each Run method is an entry point started
// by the scheduler.
package job

import (
	"context"

	"example.com/payouts/service"
	"example.com/payouts/store"
)

type ExpiredOrders interface {
	ListExpired(ctx context.Context) ([]store.Refund, error)
}

// AutoRefundJob refunds orders that expired before they were fulfilled.
type AutoRefundJob struct {
	orders  ExpiredOrders
	refunds *service.RefundService
}

func NewAutoRefundJob(o ExpiredOrders, r *service.RefundService) *AutoRefundJob {
	return &AutoRefundJob{orders: o, refunds: r}
}

// Run is started by the scheduler every hour.
//
//featuretag:refund // PAY-330
func (j *AutoRefundJob) Run(ctx context.Context) error {
	expired, err := j.orders.ListExpired(ctx)
	if err != nil {
		return err
	}
	rs := make([]*store.Refund, 0, len(expired))
	for _, e := range expired {
		rs = append(rs, &store.Refund{OrderID: e.OrderID, AmountCents: e.AmountCents})
	}
	_, err = j.refunds.CreateBulk(ctx, rs)
	return err
}
