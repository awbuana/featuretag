package service

import (
	"context"
	"fmt"
	"strconv"

	"github.com/awbuana/featuretag/example/store"
)

// TopicInvoicePaid is consumed by worker.InvoicePaidConsumer. The call graph
// cannot follow a message across the broker, which is why the consumer carries
// its own //featuretag: annotation.
const TopicInvoicePaid = "invoice.paid"

type Publisher interface {
	Publish(ctx context.Context, topic string, payload []byte) error
}

type BillingService struct {
	users    store.UserStore
	invoices store.InvoiceStore
	events   Publisher
}

func NewBillingService(users store.UserStore, invoices store.InvoiceStore, events Publisher) *BillingService {
	return &BillingService{users: users, invoices: invoices, events: events}
}

func (s *BillingService) Issue(ctx context.Context, userID, amountCents int64) (*store.Invoice, error) {
	if amountCents <= 0 {
		return nil, fmt.Errorf("amount must be positive, got %d", amountCents)
	}
	if _, err := s.users.GetUser(ctx, userID); err != nil {
		return nil, fmt.Errorf("lookup user %d: %w", userID, err)
	}
	inv := &store.Invoice{UserID: userID, AmountCents: amountCents, Status: store.InvoiceOpen}
	if err := s.invoices.CreateInvoice(ctx, inv); err != nil {
		return nil, fmt.Errorf("create invoice: %w", err)
	}
	return inv, nil
}

func (s *BillingService) Get(ctx context.Context, id int64) (*store.Invoice, error) {
	return s.invoices.GetInvoice(ctx, id)
}

func (s *BillingService) Pay(ctx context.Context, id int64) error {
	if err := s.invoices.MarkPaid(ctx, id); err != nil {
		return fmt.Errorf("mark invoice %d paid: %w", id, err)
	}
	return s.events.Publish(ctx, TopicInvoicePaid, []byte(strconv.FormatInt(id, 10)))
}
