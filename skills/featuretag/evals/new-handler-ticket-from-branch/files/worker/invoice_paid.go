// Package worker holds message consumers: entry points that have no proto
// definition, so they are annotated with //featuretag: comments.
package worker

import (
	"context"
	"fmt"
	"strconv"

	"github.com/awbuana/featuretag/example/service"
	"github.com/awbuana/featuretag/example/store"
)

type InvoicePaidConsumer struct {
	invoices store.InvoiceStore
	notifier *service.Notifier
}

func NewInvoicePaidConsumer(invoices store.InvoiceStore, notifier *service.Notifier) *InvoicePaidConsumer {
	return &InvoicePaidConsumer{invoices: invoices, notifier: notifier}
}

// Handle consumes service.TopicInvoicePaid events.
//
//featuretag:notification // NOTIF-7
func (c *InvoicePaidConsumer) Handle(ctx context.Context, payload []byte) error {
	id, err := strconv.ParseInt(string(payload), 10, 64)
	if err != nil {
		return fmt.Errorf("bad invoice id %q: %w", payload, err)
	}
	inv, err := c.invoices.GetInvoice(ctx, id)
	if err != nil {
		return fmt.Errorf("load invoice %d: %w", id, err)
	}
	return c.notifier.InvoicePaid(ctx, inv)
}
