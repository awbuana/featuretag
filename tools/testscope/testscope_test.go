package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"testing"
)

func TestParseFeatures(t *testing.T) {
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
	got, _ := parseFeatures(f.Decls[0].(*ast.FuncDecl).Doc)
	want := []string{"billing", "payment", "notification"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("A: got %v, want %v", got, want)
	}
	if got, _ := parseFeatures(f.Decls[1].(*ast.FuncDecl).Doc); got != nil {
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
	cs := parseDiff(diff)
	if want := []string{"store/pg/user.go", "gone.go"}; !reflect.DeepEqual(cs.files, want) {
		t.Errorf("files: got %v, want %v", cs.files, want)
	}
	want := []lineRange{{12, 13}, {31, 32}}
	if got := cs.lines["store/pg/user.go"]; !reflect.DeepEqual(got, want) {
		t.Errorf("lines: got %v, want %v", got, want)
	}
	if _, ok := cs.lines["gone.go"]; ok {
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
		{"go.mod", "tools/testscope/go.mod", false},
		{"*.proto", "proto/billing/v1/billing.proto", true},
		{"*.md", "README.md", true},
	}
	for _, c := range cases {
		if got := matchPath(c.pattern, c.path); got != c.want {
			t.Errorf("matchPath(%q, %q) = %v, want %v", c.pattern, c.path, got, c.want)
		}
	}
}
