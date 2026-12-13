package testscope

import (
	"go/ast"
	"go/parser"
	"go/token"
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
