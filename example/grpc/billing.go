package grpc

import (
	"context"

	"github.com/awbuana/testscope/example/service"
	"github.com/awbuana/testscope/example/store"
)

type BillingServer struct {
	billing *service.BillingService
}

func NewBillingServer(billing *service.BillingService) *BillingServer {
	return &BillingServer{billing: billing}
}

// CreateInvoice handles /billing.v1.BillingService/CreateInvoice.
//
//ci:feature billing
func (s *BillingServer) CreateInvoice(ctx context.Context, req *CreateInvoiceRequest) (*InvoiceReply, error) {
	inv, err := s.billing.Issue(ctx, req.UserID, req.AmountCents)
	if err != nil {
		return nil, err
	}
	return invoiceReply(inv), nil
}

// GetInvoice handles /billing.v1.BillingService/GetInvoice.
//
//ci:feature billing
func (s *BillingServer) GetInvoice(ctx context.Context, req *GetInvoiceRequest) (*InvoiceReply, error) {
	inv, err := s.billing.Get(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	return invoiceReply(inv), nil
}

// PayInvoice handles /billing.v1.BillingService/PayInvoice. It belongs to two
// features, so a change behind it runs both suites.
//
//ci:feature billing
//ci:feature payment
func (s *BillingServer) PayInvoice(ctx context.Context, req *PayInvoiceRequest) (*Empty, error) {
	if err := s.billing.Pay(ctx, req.ID); err != nil {
		return nil, err
	}
	return &Empty{}, nil
}

func invoiceReply(inv *store.Invoice) *InvoiceReply {
	return &InvoiceReply{ID: inv.ID, UserID: inv.UserID, AmountCents: inv.AmountCents, Status: inv.Status}
}
