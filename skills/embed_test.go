package skills

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSkillInstallAndIdempotency(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".git", "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "CLAUDE.md"), []byte("# Existing Project\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("# Existing Agents Guide\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Without AgentsMD=true, AGENTS.md must NOT be edited.
	res, err := Install(InstallOptions{
		Dir:      dir,
		Target:   TargetAll,
		WithRule: true,
		AgentsMD: false,
		WithHook: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Written) < 6 {
		t.Fatalf("expected >=6 written files, got %v", res.Written)
	}
	if HasAgentsMDRule(dir) {
		t.Fatal("AGENTS.md should NOT be modified when AgentsMD=false")
	}

	// With AgentsMD=true (user consented), AGENTS.md is updated idempotently without losing existing content.
	for range 2 {
		if _, err := Install(InstallOptions{
			Dir:      dir,
			Target:   TargetAll,
			WithRule: true,
			AgentsMD: true,
			WithHook: true,
		}); err != nil {
			t.Fatal(err)
		}
	}

	agentsBytes, err := os.ReadFile(filepath.Join(dir, "AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(agentsBytes), ruleMarkerStart) != 1 || !strings.Contains(string(agentsBytes), "# Existing Agents Guide") || !strings.Contains(string(agentsBytes), "Mandatory / contract field changes") {
		t.Errorf("AGENTS.md not idempotently updated:\n%s", string(agentsBytes))
	}

	claudeBytes, err := os.ReadFile(filepath.Join(dir, "CLAUDE.md"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(claudeBytes), ruleMarkerStart) != 1 || !strings.Contains(string(claudeBytes), "# Existing Project") {
		t.Errorf("CLAUDE.md not idempotently updated:\n%s", string(claudeBytes))
	}

	claudeSettings, err := os.ReadFile(filepath.Join(dir, ".claude", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(claudeSettings), "featuretag skill stop-hook") != 1 {
		t.Errorf(".claude/settings.json duplicated hook:\n%s", string(claudeSettings))
	}
}

func TestRunStopHook(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"go.mod":          "module hookmod\n\ngo 1.26.0\n",
		".featuretag.yml": "entry_pkgs: [grpc]\n",
		"grpc/s.go":       "package grpc\nimport \"context\"\ntype S struct{}\nfunc (S) Missing(context.Context) {}\n",
	}
	for rel, content := range files {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Failing lint on first normal Stop -> decision: continue
	var out bytes.Buffer
	in := strings.NewReader(`{"cwd":` + `"` + filepath.ToSlash(dir) + `","terminationReason":"NO_TOOL_CALL","continuationActive":false}`)
	if err := RunStopHook("agy", in, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"decision":"continue"`) || !strings.Contains(out.String(), "Missing has no //featuretag:") {
		t.Fatalf("expected continue decision on failing lint, got: %s", out.String())
	}

	// 2. Re-entrant continuationActive: true -> decision: stop (no infinite loop!)
	out.Reset()
	inLoop := strings.NewReader(`{"cwd":` + `"` + filepath.ToSlash(dir) + `","terminationReason":"NO_TOOL_CALL","continuationActive":true}`)
	if err := RunStopHook("agy", inLoop, &out); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out.String()) != `{"decision":"stop"}` {
		t.Fatalf("expected stop decision when continuationActive=true, got: %s", out.String())
	}
}
