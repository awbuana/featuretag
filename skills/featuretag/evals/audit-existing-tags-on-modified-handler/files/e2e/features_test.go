package e2e

import (
	"context"
	"errors"
	"strconv"
	"testing"

	"github.com/awbuana/featuretag/example/grpc"
	"github.com/awbuana/featuretag/example/service"
	"github.com/awbuana/featuretag/example/store"
	"github.com/awbuana/featuretag/example/worker"
)

type app struct {
	db       *memStore
	rec      *recorder
	users    *grpc.UserServer
	billing  *grpc.BillingServer
	consumer *worker.InvoicePaidConsumer
}

func newApp() *app {
	db, rec := newMemStore(), &recorder{}
	return &app{
		db:       db,
		rec:      rec,
		users:    grpc.NewUserServer(service.NewUserService(db)),
		billing:  grpc.NewBillingServer(service.NewBillingService(db, db, rec)),
		consumer: worker.NewInvoicePaidConsumer(db, service.NewNotifier(db, rec)),
	}
}

func (a *app) mustUser(t *testing.T) *grpc.UserReply {
	t.Helper()
	u, err := a.users.RegisterUser(context.Background(), &grpc.RegisterUserRequest{Email: " Ada@Example.com ", Name: "Ada"})
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func (a *app) mustInvoice(t *testing.T, userID int64) *grpc.InvoiceReply {
	t.Helper()
	inv, err := a.billing.CreateInvoice(context.Background(), &grpc.CreateInvoiceRequest{UserID: userID, AmountCents: 1250})
	if err != nil {
		t.Fatal(err)
	}
	return inv
}

func TestUser_RegisterAndGet(t *testing.T) {
	requireFeature(t, "user")
	a := newApp()
	u := a.mustUser(t)
	if u.Email != "ada@example.com" {
		t.Errorf("email not normalized: %q", u.Email)
	}
	got, err := a.users.GetUser(context.Background(), &grpc.GetUserRequest{ID: u.ID})
	if err != nil || got.Name != "Ada" {
		t.Fatalf("GetUser = %+v, %v", got, err)
	}
}

func TestUser_RejectsInvalidEmail(t *testing.T) {
	requireFeature(t, "user")
	_, err := newApp().users.RegisterUser(context.Background(), &grpc.RegisterUserRequest{Email: "nope", Name: "X"})
	if err == nil {
		t.Fatal("want error for invalid email")
	}
}

func TestBilling_CreateAndGetInvoice(t *testing.T) {
	requireFeature(t, "billing")
	a := newApp()
	inv := a.mustInvoice(t, a.mustUser(t).ID)
	got, err := a.billing.GetInvoice(context.Background(), &grpc.GetInvoiceRequest{ID: inv.ID})
	if err != nil || got.Status != store.InvoiceOpen || got.AmountCents != 1250 {
		t.Fatalf("GetInvoice = %+v, %v", got, err)
	}
}

func TestBilling_RejectsUnknownUser(t *testing.T) {
	requireFeature(t, "billing")
	_, err := newApp().billing.CreateInvoice(context.Background(), &grpc.CreateInvoiceRequest{UserID: 999, AmountCents: 100})
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestPayment_PayInvoicePublishesEvent(t *testing.T) {
	requireFeature(t, "payment")
	a := newApp()
	inv := a.mustInvoice(t, a.mustUser(t).ID)
	if _, err := a.billing.PayInvoice(context.Background(), &grpc.PayInvoiceRequest{ID: inv.ID}); err != nil {
		t.Fatal(err)
	}
	if len(a.rec.events) != 1 || a.rec.events[0].topic != service.TopicInvoicePaid {
		t.Fatalf("events = %+v", a.rec.events)
	}
	if _, err := a.billing.PayInvoice(context.Background(), &grpc.PayInvoiceRequest{ID: inv.ID}); err == nil {
		t.Fatal("paying twice should fail")
	}
}

func TestNotification_InvoicePaid(t *testing.T) {
	requireFeature(t, "notification")
	a := newApp()
	inv := a.mustInvoice(t, a.mustUser(t).ID)
	if err := a.consumer.Handle(context.Background(), []byte(strconv.FormatInt(inv.ID, 10))); err != nil {
		t.Fatal(err)
	}
	want := "ada@example.com: Hi Ada, invoice #" + strconv.FormatInt(inv.ID, 10) + " for $12.50 is paid."
	if len(a.rec.sent) != 1 || a.rec.sent[0] != want {
		t.Fatalf("sent = %q, want %q", a.rec.sent, want)
	}
}
