package service

import (
	"context"
	"fmt"

	"github.com/awbuana/featuretag/example/store"
)

type Sender interface {
	Send(ctx context.Context, to, body string) error
}

type Notifier struct {
	users  store.UserStore
	sender Sender
}

func NewNotifier(users store.UserStore, sender Sender) *Notifier {
	return &Notifier{users: users, sender: sender}
}

func (n *Notifier) InvoicePaid(ctx context.Context, inv *store.Invoice) error {
	u, err := n.users.GetUser(ctx, inv.UserID)
	if err != nil {
		return fmt.Errorf("lookup user %d: %w", inv.UserID, err)
	}
	body := fmt.Sprintf("Hi %s, invoice #%d for %s is paid.", u.Name, inv.ID, formatCents(inv.AmountCents))
	return n.sender.Send(ctx, u.Email, body)
}

func formatCents(c int64) string {
	return fmt.Sprintf("$%d.%02d", c/100, c%100)
}
