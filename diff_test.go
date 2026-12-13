package testscope

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestParseDirective(t *testing.T) {
	src := `package p

// A does a thing.
//
//ci:feature billing
//ci:feature payment, notification
//ci:featureflag ignored
func A() {}

// B has no directive.
func B() {}
`
	f, err := parser.ParseFile(token.NewFileSet(), "p.go", src, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"billing", "payment", "notification"}
	if got := ParseDirective(f.Decls[0].(*ast.FuncDecl).Doc); !reflect.DeepEqual(got, want) {
		t.Errorf("A: got %v, want %v", got, want)
	}
	if got := ParseDirective(f.Decls[1].(*ast.FuncDecl).Doc); got != nil {
		t.Errorf("B: got %v, want none", got)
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

	write(ConfigFile, "entry_pkgs: [grpc/..., worker]\nfail_open: false\nignore: []\n")
	o, err = LoadOptions(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(o.EntryPkgs, []string{"grpc/...", "worker"}) || o.FailOpen || o.Ignore == nil {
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

	if known, err := (Options{}).knownFeatures(dir); known != nil || err != nil {
		t.Errorf("no features file should allow every tag: %v, %v", known, err)
	}
	if _, err := (Options{FeaturesFile: "features.txt"}).knownFeatures(dir); err == nil {
		t.Error("a named features file that does not exist should be an error")
	}
	write("features.txt", "# tags\nbilling\n\nuser\n")
	known, err := (Options{FeaturesFile: "features.txt"}).knownFeatures(dir)
	if err != nil || !reflect.DeepEqual(known, map[string]bool{"billing": true, "user": true}) {
		t.Errorf("features file: got %v, %v", known, err)
	}

	write(ConfigFile, "# only comments\n")
	if _, err := LoadOptions(dir, ""); err != nil {
		t.Errorf("empty config: %v", err)
	}
}
