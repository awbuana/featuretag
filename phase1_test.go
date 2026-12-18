package featuretag

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestDiscoverExampleAndDayZero(t *testing.T) {
	if testing.Short() {
		t.Skip("loads and analyzes the example module")
	}
	disc, err := Discover(exampleOptions(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(disc.Services) != 3 {
		t.Fatalf("got %d services (%+v), want 3 (grpc.BillingServer, grpc.UserServer, worker.InvoicePaidConsumer)", len(disc.Services), disc.Services)
	}
	wantFeat := []string{"billing", "notification", "payment", "user"}
	if !reflect.DeepEqual(disc.KnownFeatures, wantFeat) {
		t.Errorf("KnownFeatures = %v, want %v", disc.KnownFeatures, wantFeat)
	}

	// Day-0 zero-config module: no .featuretag.yml, no features.txt, 0 annotations.
	dir := writeTempModule(t, map[string]string{
		"go.mod": "module dayzero\n\ngo 1.26.0\n",
		"grpc/order.go": `package grpc
import "context"
type OrderServer struct{}
func (s *OrderServer) CreateOrder(ctx context.Context, req string) (string, error) { return req, nil }
func (s *OrderServer) CancelOrder(ctx context.Context, id string) (string, error) { return id, nil }
`,
		"worker/refund.go": `package worker
import "context"
type RefundConsumer struct{}
func (c *RefundConsumer) Handle(ctx context.Context, msg []byte) error { return nil }
`,
		"store/db.go": `package store
type DB struct{}
func (d *DB) Save(x string) error { return nil }
`,
		"e2e/order_test.go": `package e2e
import "testing"
func requireFeature(t *testing.T, f string) {}
func TestOrders_Create(t *testing.T) { requireFeature(t, "orders") }
func TestRefunds_Cancel(t *testing.T) { requireFeature(t, "refunds") }
`,
	})

	opts := DefaultOptions()
	opts.Dir = dir
	d0, err := Discover(opts)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(d0.SuggestedPkgs, []string{"grpc", "worker"}) {
		t.Errorf("Day-0 SuggestedPkgs = %v, want [grpc worker]", d0.SuggestedPkgs)
	}
	var svcIDs []string
	for _, s := range d0.Services {
		svcIDs = append(svcIDs, s.ID)
	}
	if !reflect.DeepEqual(svcIDs, []string{"grpc.OrderServer", "worker.RefundConsumer"}) {
		t.Errorf("Day-0 Services = %v, want [grpc.OrderServer worker.RefundConsumer]", svcIDs)
	}
	if !contains(d0.KnownFeatures, "orders") || !contains(d0.KnownFeatures, "refunds") {
		t.Errorf("Day-0 KnownFeatures from test signals = %v, want orders & refunds", d0.KnownFeatures)
	}
}

func TestBlastUnannotatedAndHighFanout(t *testing.T) {
	dir := writeTempModule(t, map[string]string{
		"go.mod": "module blastmod\n\ngo 1.26.0\n",
		"store/db.go": `package store
type DB struct{}
func (d *DB) QueryShared() string {
	return "SELECT * FROM shared"
}
`,
		"grpc/api.go": `package grpc
import "blastmod/store"
type Server struct{ db *store.DB }
//featuretag:orders // ORD-1
func (s *Server) GetOrder() string { return s.db.QueryShared() }
//featuretag:billing // BILL-2
func (s *Server) GetInvoice() string { return s.db.QueryShared() }
//featuretag:shipping // SHIP-3
func (s *Server) GetShipment() string { return s.db.QueryShared() }
// Unannotated new endpoint!
func (s *Server) RefundOrder() string { return s.db.QueryShared() }
`,
	})

	opts := DefaultOptions()
	opts.Dir = dir
	opts.EntryPkgs = []string{"grpc"}

	rep, err := BlastDiff(opts, diffAnchor(t, dir, "store/db.go", "SELECT * FROM shared"))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rep.Features, []string{"billing", "orders", "shipping"}) {
		t.Errorf("BlastDiff Features = %v, want [billing orders shipping]", rep.Features)
	}
	if len(rep.Unannotated) != 1 || rep.Unannotated[0].Func != "(*grpc.Server).RefundOrder" || !rep.Unannotated[0].InEntryPkgs {
		t.Fatalf("BlastDiff Unannotated = %+v, want (*grpc.Server).RefundOrder", rep.Unannotated)
	}
	if len(rep.HighFanout) != 1 || rep.HighFanout[0].Func != "(*store.DB).QueryShared" || rep.HighFanout[0].EntryCount != 4 {
		t.Fatalf("BlastDiff HighFanout = %+v, want (*store.DB).QueryShared with EntryCount=4", rep.HighFanout)
	}

	// Verify BlastTarget by short method query and package query.
	bySym, err := BlastTarget(opts, "DB.QueryShared")
	if err != nil {
		t.Fatal(err)
	}
	if len(bySym.Unannotated) != 1 || bySym.Unannotated[0].Method != "RefundOrder" {
		t.Errorf("BlastTarget symbol Unannotated = %+v", bySym.Unannotated)
	}

	byPkg, err := BlastTarget(opts, "store")
	if err != nil {
		t.Fatal(err)
	}
	if len(byPkg.Details) != 3 {
		t.Errorf("BlastTarget pkg Details = %+v, want 3 features", byPkg.Details)
	}
}

func TestBlastMandatoryFieldAcrossProcesses(t *testing.T) {
	// Simulates adjusting mandatory field TaxID on RPC CreateInvoiceRequest / shared DTO,
	// used across RPC Y, Process A (reader), Process B (proto-style getter), and
	// Process C (constructs composite literal omitting TaxID!).
	dir := writeTempModule(t, map[string]string{
		"go.mod": "module fieldblast\n\ngo 1.26.0\n",
		"contract/invoice.go": `package contract
type InvoiceRequest struct {
	UserID int64
	TaxID  string
}
func (r *InvoiceRequest) GetTaxID() string {
	if r == nil {
		return ""
	}
	return r.TaxID
}
func (r *InvoiceRequest) GetUserID() int64 { return r.UserID }
`,
		"grpc/rpc_y.go": `package grpc
import "fieldblast/contract"
type BillingServer struct{}
//featuretag:billing // BILL-10
func (s *BillingServer) CreateInvoice(req *contract.InvoiceRequest) string {
	return req.TaxID
}
// Unrelated RPC touching only UserID — should NOT be hit when querying InvoiceRequest.TaxID!
//featuretag:user // USER-1
func (s *BillingServer) LookupByUser(req *contract.InvoiceRequest) int64 {
	return req.UserID
}
`,
		"process_a/worker_a.go": `package process_a
import "fieldblast/contract"
type ComplianceConsumer struct{}
//featuretag:compliance // COMP-1
func (c *ComplianceConsumer) Audit(req *contract.InvoiceRequest) bool {
	return req.TaxID != ""
}
`,
		"process_b/worker_b.go": `package process_b
import "fieldblast/contract"
type TaxSyncWorker struct{}
//featuretag:tax_reporting // TAX-2
func (w *TaxSyncWorker) Sync(req *contract.InvoiceRequest) string {
	return req.GetTaxID()
}
`,
		"process_c/cron_c.go": `package process_c
import "fieldblast/contract"
type RecurringJob struct{}
//featuretag:subscriptions // SUB-3
func (j *RecurringJob) EnqueueRenewal() *contract.InvoiceRequest {
	// Constructs InvoiceRequest while OMITTING mandatory field TaxID!
	return &contract.InvoiceRequest{UserID: 42}
}
`,
	})

	opts := DefaultOptions()
	opts.Dir = dir
	opts.EntryPkgs = []string{"grpc", "process_a", "process_b", "process_c"}

	rep, err := BlastTarget(opts, "InvoiceRequest.TaxID")
	if err != nil {
		t.Fatal(err)
	}
	wantFeatures := []string{"billing", "compliance", "subscriptions", "tax_reporting"}
	if !reflect.DeepEqual(rep.Features, wantFeatures) {
		t.Fatalf("BlastTarget(InvoiceRequest.TaxID) Features = %v, want %v (Notice 'user' was properly excluded!)", rep.Features, wantFeatures)
	}
	// Confirm omitting literal reason was surfaced in traces.
	foundOmitReason := false
	for _, tr := range rep.Traces {
		if strings.Contains(tr.Reason, "omitting field TaxID") {
			foundOmitReason = true
		}
	}
	if !foundOmitReason {
		t.Errorf("expected trace reason noting omitting field TaxID, got traces: %+v", rep.Traces)
	}
}

func TestBuildDossiersExample(t *testing.T) {
	if testing.Short() {
		t.Skip("loads and analyzes the example module")
	}
	opts := exampleOptions(t)
	disc, err := Discover(opts)
	if err != nil {
		t.Fatal(err)
	}
	var payMethod EntryMethod
	for _, sg := range disc.Services {
		for _, m := range sg.Methods {
			if m.Method == "PayInvoice" {
				payMethod = m
			}
		}
	}
	if payMethod.FuncName == "" {
		t.Fatal("PayInvoice not found in Discover")
	}

	dossiers, err := BuildDossiers(opts, []EntryMethod{payMethod})
	if err != nil {
		t.Fatal(err)
	}
	if len(dossiers) != 1 {
		t.Fatalf("got %d dossiers, want 1", len(dossiers))
	}
	d := dossiers[0]
	if !contains(d.DownstreamCallees, "(*service.BillingService).Pay") {
		t.Errorf("DownstreamCallees = %v, expected (*service.BillingService).Pay", d.DownstreamCallees)
	}
	if len(d.SiblingTags["CreateInvoice"]) == 0 {
		t.Errorf("SiblingTags = %v, expected CreateInvoice sibling tags", d.SiblingTags)
	}
}

func TestPatchConfigAndLintRoundTrip(t *testing.T) {
	dir := writeTempModule(t, map[string]string{
		"go.mod": "module patchmod\n\ngo 1.26.0\n",
		"grpc/server.go": `package grpc

import "context"

type BillingServer struct{}

func (s *BillingServer) NoDoc(ctx context.Context) {}

// WithDoc handles invoice creation.
func (s *BillingServer) WithDoc(ctx context.Context) {}

// Malformed had a space after slashes.
//
// featuretag:old
func (s *BillingServer) Malformed(ctx context.Context) {}

// Existing keeps its ticket when re-tagged.
//
//featuretag:billing // BILL-10
func (s *BillingServer) Existing(ctx context.Context) {}
`,
	})

	if err := WriteConfigFile(dir, "", ConfigInit{
		EntryPkgs:     []string{"grpc/..."},
		RequireTicket: true,
	}); err != nil {
		t.Fatal(err)
	}
	added, err := AddFeatures(dir, "", []string{"billing", "payment", "all", "billing"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(added, []string{"billing", "payment"}) {
		t.Fatalf("added features = %v, want [billing payment]", added)
	}

	patches := []AnnotationPatch{
		{
			File:     "grpc/server.go",
			FuncName: "(*grpc.BillingServer).NoDoc",
			Tags:     []string{"billing"},
			Tickets:  []string{"BILL-1"},
		},
		{
			File:     "grpc/server.go",
			FuncName: "(*grpc.BillingServer).WithDoc",
			Tags:     []string{"billing", "payment"},
			Tickets:  []string{"PAY-2"},
		},
		{
			File:     "grpc/server.go",
			FuncName: "(*grpc.BillingServer).Malformed",
			Tags:     []string{"payment"},
			Tickets:  []string{"PAY-3"},
		},
		{
			File:                "grpc/server.go",
			FuncName:            "(*grpc.BillingServer).Existing",
			Tags:                []string{"billing", "payment"},
			KeepExistingTickets: true,
		},
	}

	previews, err := ApplyPatches(dir, patches)
	if err != nil {
		t.Fatal(err)
	}
	if len(previews) != 1 || !previews[0].Changed || !strings.Contains(previews[0].Unified, "+//featuretag:billing,payment // BILL-10") {
		t.Fatalf("unexpected preview:\n%s", previews[0].Unified)
	}

	opts, err := LoadOptions(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	report, err := Lint(opts)
	if err != nil {
		t.Fatal(err)
	}
	if report.EntryPoints != 4 || len(report.Problems) != 0 {
		t.Fatalf("Lint after ApplyPatches: %d entry points, problems: %v", report.EntryPoints, report.Problems)
	}

	// Confirm untouched code lines were preserved verbatim.
	after, err := os.ReadFile(filepath.Join(dir, "grpc/server.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(after), "// WithDoc handles invoice creation.\n//\n//featuretag:billing,payment // PAY-2\nfunc (s *BillingServer) WithDoc(ctx context.Context) {}") {
		t.Errorf("canonical doc directive placement mismatch:\n%s", string(after))
	}
}
