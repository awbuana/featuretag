package tui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/awbuana/featuretag"
)

var specialKeys = map[string]tea.KeyType{
	"enter": tea.KeyEnter, "esc": tea.KeyEsc, "down": tea.KeyDown, "up": tea.KeyUp,
}

// press sends one key and, like the program loop, runs the commands it starts
// until the wizard is idle again.
func press(m *Model, key string) {
	msg := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)}
	if key == " " {
		msg = tea.KeyMsg{Type: tea.KeySpace, Runes: []rune(key)}
	} else if t, ok := specialKeys[key]; ok {
		msg = tea.KeyMsg{Type: t}
	}
	_, cmd := m.Update(msg)
	if m.loading {
		drain(m, cmd)
	}
}

func drain(m *Model, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		for _, c := range msg {
			if m.loading {
				drain(m, c)
			}
		}
	case msgDiscovered, msgSaved, msgCatalogReady, msgProgress, msgClassified, msgApplied:
		_, next := m.Update(msg)
		if m.loading {
			drain(m, next)
		}
	}
}

func module(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for rel, body := range map[string]string{
		"go.mod": "module wizmod\n\ngo 1.26.0\n",
		"handler/billing/http/server.go": `package http

import "context"

type server struct{}

func (s *server) CreateInvoice(ctx context.Context) error { return nil }
func (s *server) Helper()                                 {}
`,
		"handler/user/http/server.go": `package http

import "context"

type UserServer struct{}

func (s *UserServer) Register(ctx context.Context) error { return nil }
`,
	} {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func start(t *testing.T, dir string, cfg Config) *Model {
	t.Helper()
	opts, err := featuretag.LoadOptions(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Opts = opts
	m, err := NewModel(cfg)
	if err != nil {
		t.Fatal(err)
	}
	drain(m, m.Init())
	return m
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestWizardFirstRunThenNewHandlers(t *testing.T) {
	dir := module(t)
	m := start(t, dir, Config{AgentPref: "none"})
	if m.step != stepFolders {
		t.Fatalf("step = %d, want folders", m.step)
	}

	press(m, "enter") // nothing typed
	if m.step != stepFolders || m.errMsg == "" {
		t.Fatalf("empty pattern accepted: step = %d", m.step)
	}
	m.folders.SetValue("handler/*/*")
	if view := m.View(); !strings.Contains(view, "handler/billing/http") {
		t.Errorf("no live preview:\n%s", view)
	}
	press(m, "enter")
	if m.step != stepInstall {
		t.Fatalf("step = %d, want install", m.step)
	}
	if _, err := os.Stat(filepath.Join(dir, featuretag.ConfigFile)); err == nil {
		t.Fatal("config written before the install step was confirmed")
	}
	press(m, "enter")
	if m.step != stepServices || len(m.services) != 2 {
		t.Fatalf("step = %d, services = %d, err = %q", m.step, len(m.services), m.errMsg)
	}

	press(m, "u")
	press(m, "enter")
	if m.step != stepServices || m.errMsg == "" {
		t.Fatal("accepted an empty selection")
	}
	press(m, " ") // billing only
	press(m, "enter")
	if m.step != stepNames {
		t.Fatalf("step = %d, want names, err = %q", m.step, m.errMsg)
	}
	press(m, "u")
	press(m, "+")
	m.nameInput.SetValue("invoice")
	press(m, "enter")
	press(m, "enter")
	if m.step != stepReview || len(m.review) != 1 {
		t.Fatalf("step = %d, review = %d, err = %q", m.step, len(m.review), m.errMsg)
	}
	press(m, "enter")
	if m.step != stepDone {
		t.Fatalf("step = %d, want done, err = %q", m.step, m.errMsg)
	}

	code := read(t, filepath.Join(dir, "handler/billing/http/server.go"))
	if !strings.Contains(code, "//featuretag:invoice\nfunc (s *server) CreateInvoice") {
		t.Errorf("handler not labeled:\n%s", code)
	}
	cfg, err := featuretag.LoadOptions(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(cfg.Features, ",") != "invoice" || strings.Join(cfg.EntryPkgs, ",") != "handler/*/*" {
		t.Errorf("features = %v, entry_pkgs = %v", cfg.Features, cfg.EntryPkgs)
	}

	// The next run goes straight to what is still unlabeled.
	m = start(t, dir, Config{AgentPref: "none"})
	if m.step != stepServices || len(m.services) != 1 || m.services[0].group.Receiver != "UserServer" {
		t.Fatalf("step = %d, services = %+v", m.step, m.services)
	}
}

func TestWizardAgentNotFoundStillSetsUp(t *testing.T) {
	lookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	defer func() { lookPath = exec.LookPath }()

	dir := module(t)
	// Choosing an agent that is not installed is allowed.
	opts := featuretag.DefaultOptions()
	opts.Dir = dir
	m, err := NewModel(Config{Opts: opts, AgentPref: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	m.Update(m.cmdDiscover()())
	if m.step != stepAgent || !strings.Contains(m.View(), "not found") {
		t.Fatalf("step = %d:\n%s", m.step, m.View())
	}
	press(m, "enter")
	m.folders.SetValue("handler/...")
	press(m, "enter")
	press(m, "enter")
	if m.step != stepDone || !strings.Contains(strings.Join(m.done, "\n"), "not found") {
		t.Fatalf("step = %d, done = %v, err = %q", m.step, m.done, m.errMsg)
	}
	if got := read(t, filepath.Join(dir, "AGENTS.md")); !strings.Contains(got, "featuretag") {
		t.Errorf("rule not installed: %s", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "CLAUDE.md")); err == nil {
		t.Error("wrote CLAUDE.md; the rule belongs in AGENTS.md only")
	}
	if _, err := os.Stat(filepath.Join(dir, ".agents")); err == nil {
		t.Error("installed Antigravity files although Claude Code was picked")
	}
}
