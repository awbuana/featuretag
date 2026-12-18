package featuretag

import (
	"bufio"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// These tests run Select and Lint against the sample backend in ./example.

func exampleOptions(t *testing.T) Options {
	t.Helper()
	o, err := LoadOptions("example", "") // reads example/.featuretag.yml
	if err != nil {
		t.Fatal(err)
	}
	return o
}

// changeLine builds a Diff that changes the first line of file containing anchor.
func changeLine(t *testing.T, file, anchor string) *Diff {
	t.Helper()
	abs, err := filepath.Abs(filepath.Join("example", file))
	if err != nil {
		t.Fatal(err)
	}
	abs = realPath(abs)
	f, err := os.Open(abs)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		if strings.Contains(sc.Text(), anchor) {
			return &Diff{Files: []string{abs}, Lines: map[string][]LineRange{abs: {{n, n}}}}
		}
	}
	t.Fatalf("%s: no line contains %q", file, anchor)
	return nil
}

func TestSelectExample(t *testing.T) {
	if testing.Short() {
		t.Skip("loads and analyzes the example module")
	}
	cases := []struct {
		name, file, anchor, want string
	}{
		{"store query used by three features", "store/pg/user.go", "SELECT id, email, name FROM users", "billing,notification,user"},
		{"store write behind one RPC", "store/pg/invoice.go", "UPDATE invoices", "billing,payment"},
		{"constant reaches its users", "store/store.go", `InvoicePaid = "paid"`, "billing,payment"},
		{"closure belongs to its creator", "store/pg/user.go", "INSERT INTO users", "user"},
		{"helper tagged all", "store/pg/db.go", "begin tx", "all"},
		{"service helper", "service/notification.go", `"$%d.%02d"`, "notification"},
		{"entry point itself", "grpc/user.go", "s.users.Get(ctx, req.ID)", "user"},
		{"main wiring only", "cmd/server/main.go", `log.Println("wired`, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sel, err := Select(exampleOptions(t), changeLine(t, c.file, c.anchor))
			if err != nil {
				t.Fatal(err)
			}
			if got := sel.String(); got != c.want {
				var b strings.Builder
				sel.Explain(&b)
				t.Errorf("got %q, want %q\n%s", got, c.want, b.String())
			}
		})
	}
}

func TestSelectPathRules(t *testing.T) {
	dir, _ := filepath.Abs("example")
	dir = realPath(dir)
	cases := []struct {
		file, want string
	}{
		{"store/pg/migrations/002_soft_delete.sql", "all"}, // AllOn
		{"go.mod", "all"},
		{"README.md", ""},                 // not Go, not in AllOn
		{"e2e/features_test.go", ""},      // tests never seed
		{"../cmd/featuretag/main.go", ""}, // outside the module
	}
	for _, c := range cases {
		abs := filepath.Join(dir, c.file)
		sel, err := Select(exampleOptions(t), &Diff{Files: []string{abs}, Lines: map[string][]LineRange{abs: {{1, 1}}}})
		if err != nil {
			t.Fatal(err)
		}
		if got := sel.String(); got != c.want {
			t.Errorf("%s: got %q, want %q", c.file, got, c.want)
		}
	}
}

func TestLintExample(t *testing.T) {
	if testing.Short() {
		t.Skip("loads the example module")
	}
	report, err := Lint(exampleOptions(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Problems) > 0 {
		t.Errorf("problems: %v", report.Problems)
	}
	if report.EntryPoints != 6 {
		t.Errorf("checked %d entry points, want 6", report.EntryPoints)
	}
}

func TestLintEntryPkgPatterns(t *testing.T) {
	if testing.Short() {
		t.Skip("loads the example module")
	}
	cases := []struct {
		pkgs    []string
		entries int
		missing int // entry points without a directive
	}{
		{[]string{"grpc"}, 5, 0},
		{[]string{"worker"}, 1, 0},
		{[]string{"grpc/...", "worker/..."}, 6, 0},
		{[]string{"service"}, 6, 6}, // not entry points: all 6 methods are untagged
		{nil, 0, 0},
	}
	for _, c := range cases {
		o := exampleOptions(t)
		o.EntryPkgs = c.pkgs
		report, err := Lint(o)
		if err != nil {
			t.Fatal(err)
		}
		if report.EntryPoints != c.entries || len(report.Problems) != c.missing {
			t.Errorf("%v: %d entry points, %d problems; want %d, %d", c.pkgs, report.EntryPoints, len(report.Problems), c.entries, c.missing)
		}
	}
}

func TestSelectTickets(t *testing.T) {
	if testing.Short() {
		t.Skip("loads and analyzes the example module")
	}
	// GetUser is reached from three features through four entry points.
	sel, err := Select(exampleOptions(t), changeLine(t, "store/pg/user.go", "SELECT id, email, name FROM users"))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	for _, f := range sel.Details {
		got[f.Name] = f.Tickets
	}
	want := map[string][]string{
		"billing":      {"BILL-201"},
		"notification": {"NOTIF-7"},
		"user":         {"USER-11"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("tickets per feature: got %v, want %v", got, want)
	}

	// One entry point tagged with two features gives both its tickets.
	sel, err = Select(exampleOptions(t), changeLine(t, "store/pg/invoice.go", "UPDATE invoices"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range sel.Details {
		if !reflect.DeepEqual(f.Tickets, []string{"PAY-123", "PAY-140"}) || !reflect.DeepEqual(f.EntryPoints, []string{"(*grpc.BillingServer).PayInvoice"}) {
			t.Errorf("%s: %+v", f.Name, f)
		}
	}
	if len(sel.Details) != 2 {
		t.Errorf("details: %+v", sel.Details)
	}
}

func TestLintRequireTicket(t *testing.T) {
	if testing.Short() {
		t.Skip("loads the example module")
	}
	o := exampleOptions(t)
	if !o.RequireTicket {
		t.Fatal("example/.featuretag.yml should enable jira.require_ticket")
	}
	report, err := Lint(o)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Problems) > 0 {
		t.Errorf("every example entry point has a ticket: %v", report.Problems)
	}

	// withTx in store/pg has //featuretag:all with no ticket, and passes:
	// only entry points in entry_pkgs need one.

	// A module with one entry point missing its ticket.
	dir := t.TempDir()
	files := map[string]string{
		"go.mod": "module tmp\n\ngo 1.20\n",
		"grpc/s.go": `package grpc
import "context"
type S struct{}

// A is an entry point without a ticket.
//
//featuretag:billing
func (S) A(context.Context) {}

// B is an entry point with a ticket.
//
//featuretag:billing // BILL-1
func (S) B(context.Context) {}
`,
	}
	for name, body := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tmp := DefaultOptions()
	tmp.Dir, tmp.EntryPkgs, tmp.RequireTicket = dir, []string{"grpc"}, true
	report, err = Lint(tmp)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Problems) != 1 || !strings.Contains(report.Problems[0].Message, "(grpc.S).A has no Jira ticket") ||
		!strings.HasPrefix(report.Problems[0].Pos, "grpc/s.go:7:") {
		t.Errorf("problems: %v", report.Problems)
	}
	tmp.RequireTicket = false
	if report, err = Lint(tmp); err != nil || len(report.Problems) != 0 {
		t.Errorf("without require_ticket: %v, %v", report.Problems, err)
	}
}
