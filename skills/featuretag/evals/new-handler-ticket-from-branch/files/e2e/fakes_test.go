package e2e

import (
	"context"
	"sync"

	"github.com/awbuana/featuretag/example/store"
)

// memStore stands in for Postgres so the suites run without a database. A
// real setup would start Postgres (e.g. testcontainers) and use store/pg.
type memStore struct {
	mu       sync.Mutex
	users    map[int64]*store.User
	invoices map[int64]*store.Invoice
	nextID   int64
}

func newMemStore() *memStore {
	return &memStore{users: map[int64]*store.User{}, invoices: map[int64]*store.Invoice{}}
}

func (m *memStore) GetUser(_ context.Context, id int64) (*store.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	c := *u
	return &c, nil
}

func (m *memStore) CreateUser(_ context.Context, u *store.User) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextID++
	u.ID = m.nextID
	c := *u
	m.users[u.ID] = &c
	return nil
}

func (m *memStore) GetInvoice(_ context.Context, id int64) (*store.Invoice, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inv, ok := m.invoices[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	c := *inv
	return &c, nil
}

func (m *memStore) CreateInvoice(_ context.Context, inv *store.Invoice) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextID++
	inv.ID = m.nextID
	c := *inv
	m.invoices[inv.ID] = &c
	return nil
}

func (m *memStore) MarkPaid(_ context.Context, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	inv, ok := m.invoices[id]
	if !ok || inv.Status != store.InvoiceOpen {
		return store.ErrNotFound
	}
	inv.Status = store.InvoicePaid
	return nil
}

type event struct {
	topic   string
	payload []byte
}

type recorder struct {
	mu     sync.Mutex
	events []event
	sent   []string // "to: body"
}

func (r *recorder) Publish(_ context.Context, topic string, payload []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, event{topic, payload})
	return nil
}

func (r *recorder) Send(_ context.Context, to, body string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sent = append(r.sent, to+": "+body)
	return nil
}
