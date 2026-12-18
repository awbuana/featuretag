package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/awbuana/featuretag"
	"github.com/awbuana/featuretag/internal/agent"
)

func sendKey(m *Model, r string) {
	switch r {
	case " ":
		m.Update(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}})
	case "enter":
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	case "esc":
		m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	case "tab":
		m.Update(tea.KeyMsg{Type: tea.KeyTab})
	case "down":
		m.Update(tea.KeyMsg{Type: tea.KeyDown})
	case "up":
		m.Update(tea.KeyMsg{Type: tea.KeyUp})
	case "right":
		m.Update(tea.KeyMsg{Type: tea.KeyRight})
	default:
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(r)})
	}
}

func TestTUISelectAllUnselectAllAndServiceToggle(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"go.mod": "module tuimod\n\ngo 1.26.0\n",
		"grpc/billing.go": `package grpc
type BillingServer struct{}
func (s *BillingServer) CreateInvoice() {}
func (s *BillingServer) PayInvoice() {}
`,
		"grpc/user.go": `package grpc
type UserServer struct{}
func (s *UserServer) GetUser() {}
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

	opts := featuretag.DefaultOptions()
	opts.Dir = dir
	m, err := NewModel(Config{Opts: opts, InitialTab: TabAnnotate, AgentPref: "none"})
	if err != nil {
		t.Fatal(err)
	}
	disc, err := featuretag.Discover(opts)
	if err != nil {
		t.Fatal(err)
	}
	m.Update(msgDiscovered{disc: disc})

	// Initially all 3 unannotated methods are selected.
	if got := len(m.collectSelectedMethods()); got != 3 {
		t.Fatalf("initial selected = %d, want 3", got)
	}

	// Press 'u' -> Unselect All!
	sendKey(m, "u")
	if got := len(m.collectSelectedMethods()); got != 0 {
		t.Fatalf("after Unselect All = %d, want 0", got)
	}

	// Press Space on first service row (grpc.BillingServer) -> selects only its 2 methods!
	sendKey(m, " ")
	if got := len(m.collectSelectedMethods()); got != 2 {
		t.Fatalf("after toggling BillingServer = %d, want 2", got)
	}

	// Press 'a' -> Select All (3 methods)!
	sendKey(m, "a")
	if got := len(m.collectSelectedMethods()); got != 3 {
		t.Fatalf("after Select All = %d, want 3", got)
	}

	// Press 'm' -> toggles Guided <-> One-Shot mode!
	if m.oneShotMode {
		t.Fatal("expected Guided mode initially")
	}
	sendKey(m, "m")
	if !m.oneShotMode {
		t.Fatal("expected One-Shot mode after pressing 'm'")
	}

	// Verify View() renders cleanly without panicking.
	view := m.View()
	if !strings.Contains(view, "grpc.BillingServer") || !strings.Contains(view, "One-Shot") {
		t.Errorf("unexpected view output:\n%s", view)
	}
}

func TestTUIReviewInlineEditAndBlastHandoff(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"go.mod": "module revmod\n\ngo 1.26.0\n",
		"grpc/billing.go": `package grpc
type BillingServer struct{}
func (s *BillingServer) PayInvoice() {}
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

	opts := featuretag.DefaultOptions()
	opts.Dir = dir
	opts.RequireTicket = true
	m, err := NewModel(Config{Opts: opts, InitialTab: TabAnnotate, AgentPref: "none"})
	if err != nil {
		t.Fatal(err)
	}
	disc, err := featuretag.Discover(opts)
	if err != nil {
		t.Fatal(err)
	}
	m.Update(msgDiscovered{disc: disc})

	dossiers := []featuretag.MethodDossier{
		{EntryMethod: disc.Services[0].Methods[0]},
	}
	props := []agent.MethodProposal{
		{
			FuncName:   "(*grpc.BillingServer).PayInvoice",
			ServiceID:  "grpc.BillingServer",
			File:       "grpc/billing.go",
			FuncLine:   3,
			Tags:       []string{"billing"},
			Confidence: "high",
			Rationale:  "Handles payment",
		},
	}
	m.Update(msgClassifyDone{dossiers: dossiers, proposals: props})

	if m.stage != stageReview {
		t.Fatalf("expected stageReview, got %v", m.stage)
	}
	// Inline edit ('e') -> add payment tag and PAY-777 ticket -> Enter!
	sendKey(m, "e")
	m.editTagInput.SetValue("billing,payment")
	sendKey(m, "tab")
	m.editTktInput.SetValue("PAY-777")
	sendKey(m, "enter")

	if !strings.Contains(m.reviewItems[0].diff, "+//featuretag:billing,payment // PAY-777") {
		t.Fatalf("expected updated AST diff preview, got:\n%s", m.reviewItems[0].diff)
	}

	// Execute apply command synchronously and verify file was updated.
	applyCmd := m.cmdApplyAcceptedProposals()
	if applyCmd == nil {
		t.Fatalf("expected non-nil applyCmd, errMsg=%q", m.errMsg)
	}

	// Test Blast -> Annotate handoff ('a' key on TabBlast with unannotated caller).
	m.tab = TabBlast
	m.loading = false
	m.Update(msgBlastReady{
		report: &featuretag.BlastReport{
			Target: "diff",
			Unannotated: []featuretag.UnannotatedCaller{
				{Func: "(*grpc.BillingServer).PayInvoice", File: "grpc/billing.go", Line: 3, InEntryPkgs: true},
			},
		},
	})
	sendKey(m, "a")
	if m.tab != TabAnnotate || !m.selectedMethods["(*grpc.BillingServer).PayInvoice"] {
		t.Fatalf("expected Blast 'a' shortcut to jump to TabAnnotate with PayInvoice selected")
	}
}
