package featuretag

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParseAnnotation(t *testing.T) {
	cases := []struct {
		name    string
		comment string
		tags    []string
		problem string // substring; "" means no problem
	}{
		{"single", "//featuretag:billing", []string{"billing"}, ""},
		{"several", "//featuretag:billing,payment", []string{"billing", "payment"}, ""},
		{"explanation", "//featuretag:all // shared tx helper", []string{"all"}, ""},
		{"ticket", "//featuretag:billing // BILL-201", []string{"billing"}, ""},
		{"digits and dashes", "//featuretag:v2-api,user_admin", []string{"v2-api", "user_admin"}, ""},
		{"space after //", "// featuretag:billing", nil, "without a space"},
		{"space after //, tab", "//\tfeaturetag:billing", nil, "without a space"},
		{"space between tags", "//featuretag:billing, payment", nil, "comma-separated without spaces"},
		{"uppercase", "//featuretag:Billing", nil, `invalid tag "Billing"`},
		{"empty tag", "//featuretag:billing,,payment", nil, `invalid tag ""`},
		{"no tags", "//featuretag:", nil, "no tags"},
		{"other directive", "//go:generate stringer", nil, ""},
		{"prose", "// featuretags are listed in features.txt", nil, ""},
		{"similar name", "//featuretags:billing", nil, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			src := "package p\n\n// F does a thing.\n//\n" + c.comment + "\nfunc F() {}\n"
			f, err := parser.ParseFile(token.NewFileSet(), "p.go", src, parser.ParseComments)
			if err != nil {
				t.Fatal(err)
			}
			a := parseAnnotation(f.Decls[0].(*ast.FuncDecl).Doc)
			if !reflect.DeepEqual(a.tags, c.tags) {
				t.Errorf("tags: got %v, want %v", a.tags, c.tags)
			}
			switch {
			case c.problem == "" && len(a.problems) > 0:
				t.Errorf("unexpected problem: %s", a.problems[0].msg)
			case c.problem != "" && (len(a.problems) != 1 || !strings.Contains(a.problems[0].msg, c.problem)):
				t.Errorf("problems: got %v, want one containing %q", a.problems, c.problem)
			}
		})
	}
}

func TestParseTickets(t *testing.T) {
	cases := []struct {
		comment string
		tickets []string
	}{
		{"//featuretag:billing // BILL-201", []string{"BILL-201"}},
		{"//featuretag:billing,payment // PAY-123 refunds later in PAY-140, see PAY-123", []string{"PAY-123", "PAY-140"}},
		{"//featuretag:billing // A2B_X-9 and Q1-2", []string{"A2B_X-9", "Q1-2"}},
		{"//featuretag:billing // lowercase pay-123, no number PAY-, glued PAY123", nil},
		{"//featuretag:billing", nil},
		{"//featuretag:billing PAY-1", nil}, // malformed line: no "//", contributes nothing
	}
	for _, c := range cases {
		src := "package p\n\n// F does a thing.\n//\n" + c.comment + "\nfunc F() {}\n"
		f, err := parser.ParseFile(token.NewFileSet(), "p.go", src, parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}
		if got := ParseAnnotation(f.Decls[0].(*ast.FuncDecl).Doc).Tickets; !reflect.DeepEqual(got, c.tickets) {
			t.Errorf("%s: tickets %v, want %v", c.comment, got, c.tickets)
		}
	}
	// Several annotation lines merge their tickets.
	src := "package p\n\n//featuretag:billing // BILL-1\n//featuretag:payment // PAY-2 BILL-1\nfunc F() {}\n"
	f, _ := parser.ParseFile(token.NewFileSet(), "p.go", src, parser.ParseComments)
	a := ParseAnnotation(f.Decls[0].(*ast.FuncDecl).Doc)
	if !reflect.DeepEqual(a.Tags, []string{"billing", "payment"}) || !reflect.DeepEqual(a.Tickets, []string{"BILL-1", "PAY-2"}) {
		t.Errorf("merged: %+v", a)
	}
}

func TestDirectiveIsGoDirective(t *testing.T) {
	// gofmt keeps Go directives out of the doc text; check go/ast agrees.
	src := "package p\n\n// F does a thing.\n//\n//featuretag:billing,payment\nfunc F() {}\n"
	f, err := parser.ParseFile(token.NewFileSet(), "p.go", src, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	if got := f.Decls[0].(*ast.FuncDecl).Doc.Text(); got != "F does a thing.\n" {
		t.Errorf("doc text = %q; the annotation should be hidden as a directive", got)
	}
}

func TestParseDiff(t *testing.T) {
	diff := `diff --git a/store/pg/user.go b/store/pg/user.go
index 1..2 100644
--- a/store/pg/user.go
+++ b/store/pg/user.go
@@ -12 +12,2 @@ func (d *DB) GetUser(
-old
+new
+new
@@ -30,3 +31,0 @@ func x()
diff --git a/gone.go b/gone.go
deleted file mode 100644
--- a/gone.go
+++ /dev/null
@@ -1,5 +0,0 @@
`
	root := t.TempDir()
	d := ParseDiff(diff, root)
	user, gone := filepath.Join(realPath(root), "store/pg/user.go"), filepath.Join(realPath(root), "gone.go")
	if want := []string{user, gone}; !reflect.DeepEqual(d.Files, want) {
		t.Errorf("files: got %v, want %v", d.Files, want)
	}
	if want := []LineRange{{12, 13}, {31, 32}}; !reflect.DeepEqual(d.Lines[user], want) {
		t.Errorf("lines: got %v, want %v", d.Lines[user], want)
	}
	if _, ok := d.Lines[gone]; ok {
		t.Error("deleted file should have no line ranges")
	}
}

func TestMatchPath(t *testing.T) {
	cases := []struct {
		pattern, path string
		want          bool
	}{
		{"store/pg/migrations/", "store/pg/migrations/002_x.sql", true},
		{"store/pg/migrations/", "store/pg/user.go", false},
		{"go.mod", "go.mod", true},
		{"go.mod", "tools/x/go.mod", false},
		{"*.proto", "proto/billing/v1/billing.proto", true},
		{"proto/*.proto", "proto/billing/v1/billing.proto", false},
		{"*.md", "README.md", true},
	}
	for _, c := range cases {
		if got := matchPath(c.pattern, c.path); got != c.want {
			t.Errorf("matchPath(%q, %q) = %v, want %v", c.pattern, c.path, got, c.want)
		}
	}
}

func TestMatchPkg(t *testing.T) {
	cases := []struct {
		pattern, rel string
		want         bool
	}{
		{"grpc", "grpc", true},
		{"grpc", "grpc/billing", false},
		{"grpc/...", "grpc", true},
		{"grpc/...", "grpc/billing/v1", true},
		{"grpc/...", "grpcx", false},
		{"/grpc/", "grpc", true},
		{"internal/*/handler", "internal/billing/handler", true},
		{"internal/*/handler", "internal/billing/store", false},
		{"internal/*/...", "internal/billing/handler/http", true},
		{"internal/*/...", "internal", false},
		{"...", ".", true},
		{"...", "store/pg", true},
	}
	for _, c := range cases {
		if got := matchPkg(c.pattern, c.rel); got != c.want {
			t.Errorf("matchPkg(%q, %q) = %v, want %v", c.pattern, c.rel, got, c.want)
		}
	}
}

func TestLoadOptions(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	o, err := LoadOptions(dir, "")
	if err != nil || !reflect.DeepEqual(o.AllOn, DefaultOptions().AllOn) || o.Dir != dir {
		t.Fatalf("no file: got %+v, %v; want defaults", o, err)
	}

	write(ConfigFile, "entry_pkgs: [grpc/..., worker]\nfail_open: false\nignore: []\njira:\n  require_ticket: true\n")
	o, err = LoadOptions(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(o.EntryPkgs, []string{"grpc/...", "worker"}) || o.FailOpen || o.Ignore == nil || !o.RequireTicket {
		t.Errorf("overrides not applied: %+v", o)
	}
	if o.Algo != "vta" || !reflect.DeepEqual(o.AllOn, DefaultOptions().AllOn) {
		t.Errorf("unset keys should keep defaults: %+v", o)
	}

	write(ConfigFile, "entry_pkg: [grpc]\n")
	if _, err := LoadOptions(dir, ""); err == nil {
		t.Error("misspelled key should be an error")
	}
	if _, err := LoadOptions(dir, "missing.yml"); err == nil {
		t.Error("a named config file that does not exist should be an error")
	}

	if known := (Options{}).knownFeatures(); known != nil {
		t.Errorf("no features list should allow every tag: %v", known)
	}
	write(ConfigFile, "features: [billing, user]\nagent: claude\n")
	o, err = LoadOptions(dir, "")
	if err != nil || o.Agent != "claude" || !reflect.DeepEqual(o.knownFeatures(), map[string]bool{"billing": true, "user": true}) {
		t.Errorf("features list: got %+v, %v", o, err)
	}
	write(ConfigFile, "features_file: features.txt\n")
	if _, err := LoadOptions(dir, ""); err == nil || !strings.Contains(err.Error(), "features:") {
		t.Errorf("features_file should say what replaces it: %v", err)
	}
	write(ConfigFile, "features: [Bad]\n")
	if _, err := LoadOptions(dir, ""); err == nil {
		t.Error("an invalid feature name should be an error")
	}

	write(ConfigFile, "# only comments\n")
	if _, err := LoadOptions(dir, ""); err != nil {
		t.Errorf("empty config: %v", err)
	}
}
