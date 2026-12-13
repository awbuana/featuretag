// Package testscope selects which feature test suites a code change needs.
//
// Annotate each entry point (RPC handler, message consumer, cron job) with a
// directive in its doc comment:
//
//	// CreateInvoice handles /billing.v1.BillingService/CreateInvoice.
//	//
//	//ci:feature billing
//	func (s *BillingServer) CreateInvoice(ctx context.Context, req *CreateInvoiceRequest) (*Invoice, error)
//
// Code below the entry points (services, stores, helpers) needs no
// annotation. [Select] maps a diff to the functions it touches, walks the call
// graph backwards through interface calls until it reaches annotated
// functions, and returns the union of their tags:
//
//	opts := testscope.DefaultOptions()
//	opts.Dir = "./backend"
//	diff, err := testscope.GitDiff(opts.Dir, "origin/main", "HEAD")
//	...
//	sel, err := testscope.Select(opts, diff)
//	...
//	fmt.Println(sel) // billing,notification
//
// [Lint] checks that every entry point is annotated and every tag is known.
// The testscope command in cmd/testscope wraps both for CI.
package testscope
