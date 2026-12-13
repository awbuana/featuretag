// Package featuretag reports which product features a code change affects,
// with the entry points and Jira tickets behind them.
//
// Annotate each entry point (RPC handler, message consumer, cron job) with a
// directive in its doc comment, in the style of golangci-lint's //nolint:
//
//	// CreateInvoice handles /billing.v1.BillingService/CreateInvoice.
//	//
//	//featuretag:billing,payment
//	func (s *BillingServer) CreateInvoice(ctx context.Context, req *CreateInvoiceRequest) (*Invoice, error)
//
// Code below the entry points (services, stores, helpers) needs no
// annotation. [Select] maps a diff to the functions it touches, walks the call
// graph backwards through interface calls until it reaches annotated
// functions, and returns the union of their tags:
//
//	opts := featuretag.DefaultOptions()
//	opts.Dir = "./backend"
//	diff, err := featuretag.GitDiff(opts.Dir, "origin/main", "HEAD")
//	...
//	sel, err := featuretag.Select(opts, diff)
//	...
//	fmt.Println(sel) // billing,notification
//
// [Lint] checks that every entry point is annotated and every tag is known.
// The featuretag command in cmd/featuretag wraps both for CI.
package featuretag
