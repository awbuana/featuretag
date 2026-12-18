package handler

type RefundItem struct {
	OrderID     int64
	AmountCents int64
}

type CreateRefundRequest struct {
	OrderID     int64
	AmountCents int64
}

type CreateBulkRefundRequest struct {
	Items []RefundItem
}

type RefundReply struct {
	RefundIDs []int64
}

type GetCommissionRequest struct {
	OrderID int64
}

type CommissionReply struct {
	OrderID     int64
	AmountCents int64
	Reversed    bool
}
