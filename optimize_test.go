package featuretag

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/tools/go/ssa"
)

func writeTempModule(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return realPath(dir)
}

func diffAnchor(t *testing.T, dir, rel, anchor string) *Diff {
	t.Helper()
	abs := realPath(filepath.Join(dir, rel))
	data, err := os.ReadFile(abs)
	if err != nil {
		t.Fatal(err)
	}
	for i, line := range strings.Split(string(data), "\n") {
		if strings.Contains(line, anchor) {
			n := i + 1
			return &Diff{
				Files: []string{abs},
				Lines: map[string][]LineRange{abs: {{n, n}}},
			}
		}
	}
	t.Fatalf("%s: no line contains %q", rel, anchor)
	return nil
}

func TestSelectCHAExample(t *testing.T) {
	if testing.Short() {
		t.Skip("loads and analyzes the example module")
	}
	cases := []struct {
		name, file, anchor, want string
	}{
		{"store query", "store/pg/user.go", "SELECT id, email, name FROM users", "billing,notification,user"},
		{"store write", "store/pg/invoice.go", "UPDATE invoices", "billing,payment"},
		{"constant", "store/store.go", `InvoicePaid = "paid"`, "billing,payment"},
		{"closure", "store/pg/user.go", "INSERT INTO users", "user"},
		{"helper tagged all", "store/pg/db.go", "begin tx", "all"},
		{"service helper", "service/notification.go", `"$%d.%02d"`, "notification"},
		{"entry point", "grpc/user.go", "s.users.Get(ctx, req.ID)", "user"},
		{"main wiring", "cmd/server/main.go", `log.Println("wired`, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			o := exampleOptions(t)
			o.Algo = "cha"
			sel, err := Select(o, changeLine(t, c.file, c.anchor))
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

// TestSelectDuckTypedInterfaceExpansion verifies that demand-driven SSA taint
// expansion discovers consumer packages even when the concrete implementation
// does not import the interface package (Go structural typing).
func TestSelectDuckTypedInterfaceExpansion(t *testing.T) {
	dir := writeTempModule(t, map[string]string{
		"go.mod": "module duck\n\ngo 1.26.0\n",
		"pg/pg.go": `package pg
type DB struct{}
func New() *DB { return &DB{} }
func (d *DB) Fetch(id string) string {
	return "row:" + id
}
`,
		"svc/svc.go": `package svc
type Fetcher interface { Fetch(id string) string }
type Service struct { f Fetcher }
func New(f Fetcher) *Service { return &Service{f: f} }
func (s *Service) Get(id string) string { return s.f.Fetch(id) }
`,
		"api/api.go": `package api
import "duck/svc"
type Handler struct { s *svc.Service }
func New(s *svc.Service) *Handler { return &Handler{s: s} }

//featuretag:orders // ORD-1
func (h *Handler) GetOrder(id string) string { return h.s.Get(id) }
`,
		"unrelated/unrelated.go": `package unrelated
type Other struct{}
func New() *Other { return &Other{} }
//featuretag:other // OTH-1
func (o *Other) Ping() string { return "pong" }
`,
		"cmd/app/main.go": `package main
import (
	"duck/api"
	"duck/pg"
	"duck/svc"
	"duck/unrelated"
)
func main() {
	_ = api.New(svc.New(pg.New()))
	_ = unrelated.New()
}
`,
	})
	o := DefaultOptions()
	o.Dir = dir
	sel, err := Select(o, diffAnchor(t, dir, "pg/pg.go", `"row:" + id`))
	if err != nil {
		t.Fatal(err)
	}
	if got := sel.String(); got != "orders" {
		var b strings.Builder
		sel.Explain(&b)
		t.Fatalf("got %q, want %q\n%s", got, "orders", b.String())
	}
}

// TestSelectGlobalRegistryWiring verifies that storing a concrete
// implementation into a global variable in an unloaded package expands to that
// package and its readers.
func TestSelectGlobalRegistryWiring(t *testing.T) {
	dir := writeTempModule(t, map[string]string{
		"go.mod": "module reg\n\ngo 1.26.0\n",
		"registry/reg.go": `package registry
type Store interface { Load() string }
var Default Store
`,
		"impl/impl.go": `package impl
type Mem struct{}
func (Mem) Load() string {
	return "mem"
}
`,
		"handler/handler.go": `package handler
import "reg/registry"
type H struct{}

//featuretag:catalog // CAT-9
func (H) Show() string { return registry.Default.Load() }
`,
		"cmd/app/main.go": `package main
import (
	"reg/handler"
	"reg/impl"
	"reg/registry"
)
func main() {
	registry.Default = impl.Mem{}
	_ = handler.H{}
}
`,
	})
	o := DefaultOptions()
	o.Dir = dir
	sel, err := Select(o, diffAnchor(t, dir, "impl/impl.go", `return "mem"`))
	if err != nil {
		t.Fatal(err)
	}
	if got := sel.String(); got != "catalog" {
		var b strings.Builder
		sel.Explain(&b)
		t.Fatalf("got %q, want %q\n%s", got, "catalog", b.String())
	}
}

// TestSelectMutableContainerWiring verifies that storing a concrete
// implementation into a struct field defined in an unloaded package expands
// to that package and its callers.
func TestSelectMutableContainerWiring(t *testing.T) {
	dir := writeTempModule(t, map[string]string{
		"go.mod": "module cont\n\ngo 1.26.0\n",
		"impl/impl.go": `package impl
type Repo struct{}
func New() *Repo { return &Repo{} }
func (*Repo) Read() string {
	return "data"
}
`,
		"app/app.go": `package app
type Reader interface { Read() string }
type Config struct { R Reader }
type App struct { cfg *Config }
func New(cfg *Config) *App { return &App{cfg: cfg} }

//featuretag:dashboard // DASH-1
func (a *App) Load() string { return a.cfg.R.Read() }
`,
		"cmd/server/main.go": `package main
import (
	"cont/app"
	"cont/impl"
)
func main() {
	cfg := &app.Config{}
	cfg.R = impl.New()
	_ = app.New(cfg)
}
`,
	})
	o := DefaultOptions()
	o.Dir = dir
	sel, err := Select(o, diffAnchor(t, dir, "impl/impl.go", `return "data"`))
	if err != nil {
		t.Fatal(err)
	}
	if got := sel.String(); got != "dashboard" {
		var b strings.Builder
		sel.Explain(&b)
		t.Fatalf("got %q, want %q\n%s", got, "dashboard", b.String())
	}
}

// TestSelectExternalCallback verifies that passing a bound method or named
// function to an external/stdlib function (such as sync.Once.Do) still traces
// back to the caller without building stdlib SSA.
func TestSelectExternalCallback(t *testing.T) {
	dir := writeTempModule(t, map[string]string{
		"go.mod": "module cb\n\ngo 1.26.0\n",
		"work/work.go": `package work
func Do() {
	_ = 42
}
`,
		"handler/handler.go": `package handler
import (
	"sync"
	"cb/work"
)
type S struct { once sync.Once }
func (s *S) helper() { work.Do() }

//featuretag:initflow // INIT-1
func (s *S) Handle() {
	s.once.Do(s.helper)
}
`,
		"cmd/app/main.go": `package main
import "cb/handler"
func main() { _ = &handler.S{} }
`,
	})
	o := DefaultOptions()
	o.Dir = dir
	sel, err := Select(o, diffAnchor(t, dir, "work/work.go", `_ = 42`))
	if err != nil {
		t.Fatal(err)
	}
	if got := sel.String(); got != "initflow" {
		var b strings.Builder
		sel.Explain(&b)
		t.Fatalf("got %q, want %q\n%s", got, "initflow", b.String())
	}
}

// TestSelectCustomErrorType verifies that changes to a custom error's Error()
// method propagate through the builtin error interface across packages.
func TestSelectCustomErrorType(t *testing.T) {
	dir := writeTempModule(t, map[string]string{
		"go.mod": "module errprop\n\ngo 1.26.0\n",
		"errs/errs.go": `package errs
type NotFound struct{ ID string }
func (e NotFound) Error() string {
	return "missing:" + e.ID
}
func New(id string) error { return NotFound{ID: id} }
`,
		"fmtmsg/fmtmsg.go": `package fmtmsg
func Format(err error) string {
	if err == nil { return "" }
	return err.Error()
}
`,
		"handler/handler.go": `package handler
import (
	"errprop/errs"
	"errprop/fmtmsg"
)
type H struct{}

//featuretag:errors // ERR-1
func (H) Check(id string) string {
	return fmtmsg.Format(errs.New(id))
}
`,
		"cmd/app/main.go": `package main
import "errprop/handler"
func main() { _ = handler.H{} }
`,
	})
	o := DefaultOptions()
	o.Dir = dir
	sel, err := Select(o, diffAnchor(t, dir, "errs/errs.go", `"missing:" + e.ID`))
	if err != nil {
		t.Fatal(err)
	}
	if got := sel.String(); got != "errors" {
		var b strings.Builder
		sel.Explain(&b)
		t.Fatalf("got %q, want %q\n%s", got, "errors", b.String())
	}
}

// TestSelectGenericFunction verifies that changes inside a generic helper
// propagate through its instantiations to annotated entry points.
func TestSelectGenericFunction(t *testing.T) {
	dir := writeTempModule(t, map[string]string{
		"go.mod": "module gen\n\ngo 1.26.0\n",
		"util/util.go": `package util
func First[T any](xs []T) T {
	return xs[0]
}
`,
		"handler/handler.go": `package handler
import "gen/util"
type H struct{}

//featuretag:search // SRC-1
func (H) Top(xs []string) string {
	return util.First(xs)
}
`,
		"cmd/app/main.go": `package main
import "gen/handler"
func main() { _ = handler.H{} }
`,
	})
	o := DefaultOptions()
	o.Dir = dir
	sel, err := Select(o, diffAnchor(t, dir, "util/util.go", `return xs[0]`))
	if err != nil {
		t.Fatal(err)
	}
	if got := sel.String(); got != "search" {
		var b strings.Builder
		sel.Explain(&b)
		t.Fatalf("got %q, want %q\n%s", got, "search", b.String())
	}
}

// TestSelectValidationAndAlgoOnFastPath ensures that annotation errors and
// invalid --algo values are still caught even when the changed function itself
// would otherwise qualify for the zero-SSA AST fast path.
func TestSelectValidationAndAlgoOnFastPath(t *testing.T) {
	dir := writeTempModule(t, map[string]string{
		"go.mod": "module fastcheck\n\ngo 1.26.0\n",
		"a/a.go": `package a
type S struct{}
//featuretag:billing
func (S) Pay() {
	_ = 1
}
`,
		"b/b.go": `package b
// featuretag:broken
func Bad() {}
`,
	})
	o := DefaultOptions()
	o.Dir = dir
	_, err := Select(o, diffAnchor(t, dir, "a/a.go", `_ = 1`))
	var ae *AnnotationError
	if !errors.As(err, &ae) || len(ae.Problems) != 1 {
		t.Fatalf("want AnnotationError with 1 problem, got %v", err)
	}

	o.Algo = "bogus"
	if _, err := Select(o, diffAnchor(t, dir, "a/a.go", `_ = 1`)); err == nil || !strings.Contains(err.Error(), "unknown --algo") {
		t.Fatalf("want unknown --algo error, got %v", err)
	}
}

// TestLintTypeAliasReceiver ensures pure-AST Lint handles same-package type
// aliases on method receivers the same way go/types does.
func TestLintTypeAliasReceiver(t *testing.T) {
	dir := writeTempModule(t, map[string]string{
		"go.mod": "module alias\n\ngo 1.26.0\n",
		"grpc/g.go": `package grpc
import "context"
type internalSrv struct{}
type ExportedAlias = internalSrv
type RealExported struct{}

// Unexported receiver types count, as gRPC server types often are.
//featuretag:billing // BILL-2
func (ExportedAlias) Hidden(context.Context) {}

// No context.Context first: a helper, not an entry point.
func (ExportedAlias) Helper(string) {}

//featuretag:billing // BILL-1
func (*RealExported) Visible(context.Context) {}
`,
	})
	o := DefaultOptions()
	o.Dir = dir
	o.EntryPkgs = []string{"grpc"}
	o.RequireTicket = true
	rep, err := Lint(o)
	if err != nil {
		t.Fatal(err)
	}
	if rep.EntryPoints != 2 || len(rep.Problems) != 0 {
		t.Fatalf("got %d entry points, problems %v; want 2, none", rep.EntryPoints, rep.Problems)
	}
}

// TestNoStdlibSSAOnLinuxTarget verifies that analyzing a module importing net
// and os (which transitively pull in internal/poll/splice_linux.go on Linux)
// under GOOS=linux never builds SSA for stdlib packages and never panics.
func TestNoStdlibSSAOnLinuxTarget(t *testing.T) {
	if testing.Short() {
		t.Skip("loads stdlib export data for GOOS=linux")
	}
	t.Setenv("GOOS", "linux")
	t.Setenv("GOARCH", "amd64")

	dir := writeTempModule(t, map[string]string{
		"go.mod": "module linuxnet\n\ngo 1.26.0\n",
		"netio/netio.go": `package netio
import (
	"io"
	"net"
	"os"
)
type Copier struct{}
func New() *Copier { return &Copier{} }
func (c *Copier) Copy(dst net.Conn, src *os.File) (int64, error) {
	return io.Copy(dst, src)
}
`,
		"api/api.go": `package api
import (
	"net"
	"os"
	"linuxnet/netio"
)
type Server struct { c *netio.Copier }
func New(c *netio.Copier) *Server { return &Server{c: c} }

//featuretag:transfer // NET-1
func (s *Server) Stream(dst net.Conn, src *os.File) (int64, error) {
	return s.c.Copy(dst, src)
}
`,
		"cmd/app/main.go": `package main
import (
	"linuxnet/api"
	"linuxnet/netio"
)
func main() {
	_ = api.New(netio.New())
}
`,
	})

	o := DefaultOptions()
	o.Dir = dir
	sel, err := Select(o, diffAnchor(t, dir, "netio/netio.go", `return io.Copy(dst, src)`))
	if err != nil {
		t.Fatal(err)
	}
	if got := sel.String(); got != "transfer" {
		var b strings.Builder
		sel.Explain(&b)
		t.Fatalf("got %q, want %q\n%s", got, "transfer", b.String())
	}

	// Double-check directly that internal/poll has zero SSA function bodies.
	meta, err := loadMeta(dir, o.Patterns)
	if err != nil {
		t.Fatal(err)
	}
	p, err := loadSubset(meta, []string{"linuxnet/netio", "linuxnet/api", "linuxnet/cmd/app"})
	if err != nil {
		t.Fatal(err)
	}
	for fn := range p.modFns {
		if fn.Pkg != nil && fn.Pkg.Pkg.Path() == "internal/poll" {
			t.Fatalf("unexpected stdlib SSA function in modFns: %s", fn)
		}
	}
	for _, sp := range p.ssa.AllPackages() {
		if sp.Pkg.Path() == "internal/poll" {
			for _, mem := range sp.Members {
				if fn, ok := mem.(*ssa.Function); ok && len(fn.Blocks) > 0 {
					t.Fatalf("unexpected built SSA body for stdlib function %s", fn)
				}
			}
		}
	}
}
