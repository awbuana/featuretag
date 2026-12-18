package handler

import (
	"context"

	"example.com/payouts/service"
	"example.com/payouts/store"
)

// PayoutHandler serves the payouts.v1.PayoutService RPCs.
type PayoutHandler struct {
	commissionService   *service.CommissionService
	refundService       *service.RefundService
	disbursementService *service.DisbursementService
}

func NewPayoutHandler(c *service.CommissionService, r *service.RefundService, d *service.DisbursementService) *PayoutHandler {
	return &PayoutHandler{commissionService: c, refundService: r, disbursementService: d}
}

// GetCommission handles /payouts.v1.PayoutService/GetCommission.
//
//featuretag:commission // PAY-301
func (h *PayoutHandler) GetCommission(ctx context.Context, req *GetCommissionRequest) (*CommissionReply, error) {
	c, err := h.commissionService.Get(ctx, req.OrderID)
	if err != nil {
		return nil, err
	}
	return &CommissionReply{OrderID: c.OrderID, AmountCents: c.AmountCents, Reversed: c.Reversed}, nil
}

// CreateRefund handles /payouts.v1.PayoutService/CreateRefund.
//
//featuretag:refund // PAY-310
func (h *PayoutHandler) CreateRefund(ctx context.Context, req *CreateRefundRequest) (*RefundReply, error) {
	r, err := h.refundService.Create(ctx, req.OrderID, req.AmountCents)
	if err != nil {
		return nil, err
	}
	return &RefundReply{RefundIDs: []int64{r.ID}}, nil
}

// CreateBulkRefund handles /payouts.v1.PayoutService/CreateBulkRefund. It
// refunds many orders at once and reverses the commission on each.
//
//featuretag:commission,refund // PAY-320
func (h *PayoutHandler) CreateBulkRefund(ctx context.Context, req *CreateBulkRefundRequest) (*RefundReply, error) {
	rs := make([]*store.Refund, 0, len(req.Items))
	orderIDs := make([]int64, 0, len(req.Items))
	for _, it := range req.Items {
		rs = append(rs, &store.Refund{OrderID: it.OrderID, AmountCents: it.AmountCents})
		orderIDs = append(orderIDs, it.OrderID)
	}
	created, err := h.refundService.CreateBulk(ctx, rs)
	if err != nil {
		return nil, err
	}
	if err := h.commissionService.Reverse(ctx, orderIDs); err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(created))
	for _, r := range created {
		ids = append(ids, r.ID)
	}
	return &RefundReply{RefundIDs: ids}, nil
}
