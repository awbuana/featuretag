// Command server wires the layers together.
//
// This POC does not open a database or a listener. main exists so the call
// graph sees which store implementation flows into which service, the same
// way it would in a real server.
package main

import (
	"context"
	"database/sql"
	"log"

	"github.com/awbuana/featuretag/example/grpc"
	"github.com/awbuana/featuretag/example/service"
	"github.com/awbuana/featuretag/example/store/pg"
	"github.com/awbuana/featuretag/example/worker"
)

type logPublisher struct{}

func (logPublisher) Publish(_ context.Context, topic string, payload []byte) error {
	log.Printf("publish %s: %s", topic, payload)
	return nil
}

type logSender struct{}

func (logSender) Send(_ context.Context, to, body string) error {
	log.Printf("send to %s: %s", to, body)
	return nil
}

func main() {
	var sqlDB *sql.DB // a real server would sql.Open with a Postgres driver here
	db := pg.New(sqlDB)

	users := service.NewUserService(db)
	billing := service.NewBillingService(db, db, logPublisher{})
	notifier := service.NewNotifier(db, logSender{})

	_ = grpc.NewUserServer(users)
	_ = grpc.NewBillingServer(billing)
	_ = worker.NewInvoicePaidConsumer(db, notifier)

	log.Println("wired: grpc.UserServer, grpc.BillingServer, worker.InvoicePaidConsumer")
}
