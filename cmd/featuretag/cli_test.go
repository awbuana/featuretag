package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/awbuana/featuretag"
)

func TestHeadlessInitAndAnnotateServiceFilter(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"go.mod": "module headlessmod\n\ngo 1.26.0\n",
		"grpc/billing.go": `package grpc
import "context"
type BillingServer struct{}
// CreateInvoice creates an invoice.
func (s *BillingServer) CreateInvoice(ctx context.Context, req string) (string, error) { return req, nil }
`,
		"grpc/user.go": `package grpc
import "context"
type UserServer struct{}
func (s *UserServer) GetUser(ctx context.Context, id string) (string, error) { return id, nil }
`,
	}
	for rel, body := range files {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Put a mock agy binary first on PATH so --agent agy runs offline & deterministically.
	binDir := t.TempDir()
	mockAgy := filepath.Join(binDir, "agy")
	script := `#!/bin/sh
echo '{"structured_output":{"proposals":[{"func_name":"(*grpc.BillingServer).CreateInvoice","tags":["billing"],"confidence":"high","rationale":"Creates invoice"},{"func_name":"(*grpc.UserServer).GetUser","tags":["user"],"confidence":"high","rationale":"Loads user"}]}}'
`
	if err := os.WriteFile(mockAgy, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	// 1. Annotate ONLY BillingServer (--service BillingServer --one-shot --apply --ticket BILL-99)
	if err := runAnnotate([]string{
		"--dir", dir,
		"--service", "BillingServer",
		"--agent", "agy",
		"--ticket", "BILL-99",
		"--one-shot",
		"--apply",
	}); err != nil {
		t.Fatalf("runAnnotate: %v", err)
	}

	billingBytes, err := os.ReadFile(filepath.Join(dir, "grpc/billing.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(billingBytes), "//featuretag:billing // BILL-99") {
		t.Fatalf("BillingServer was not annotated:\n%s", string(billingBytes))
	}
	userBytes, err := os.ReadFile(filepath.Join(dir, "grpc/user.go"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(userBytes), "//featuretag:") {
		t.Fatalf("UserServer should NOT be annotated when --service BillingServer is specified:\n%s", string(userBytes))
	}

	// 2. Run headless init (--one-shot --apply) to tag remaining UserServer, write .featuretag.yml + features.txt + skills!
	if err := runInit([]string{
		"--dir", dir,
		"--agent", "agy",
		"--require-ticket",
		"--ticket", "USER-10",
		"--one-shot",
		"--apply",
	}); err != nil {
		t.Fatalf("runInit: %v", err)
	}

	opts, err := featuretag.LoadOptions(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	rep, err := featuretag.Lint(opts)
	if err != nil {
		t.Fatal(err)
	}
	if rep.EntryPoints != 2 || len(rep.Problems) != 0 {
		t.Fatalf("Lint after headless init: %d entry points, problems: %v", rep.EntryPoints, rep.Problems)
	}
	if _, err := os.Stat(filepath.Join(dir, ".agents/skills/featuretag/SKILL.md")); err != nil {
		t.Errorf("expected .agents/skills/featuretag/SKILL.md to be installed: %v", err)
	}

	// 3. Verify AGENTS.md permission prompt defaults to No on empty input and allows on "y".
	var promptOut bytes.Buffer
	if promptAllowAgentsMD(dir, strings.NewReader("\n"), &promptOut) {
		t.Error("expected empty answer to decline editing fresh AGENTS.md")
	}
	promptOut.Reset()
	if !promptAllowAgentsMD(dir, strings.NewReader("y\n"), &promptOut) {
		t.Error("expected 'y' to allow editing AGENTS.md")
	}
}
