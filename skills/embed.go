// Package skills embeds the official featuretag SKILL.md and provides helpers
// to install agent skills, workspace rules, and lint hooks for Antigravity
// (agy / IDE / App) and Claude Code.
package skills

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/awbuana/featuretag"
)

//go:embed featuretag/SKILL.md
var skillMarkdown []byte

// SkillMarkdown returns the raw embedded SKILL.md bytes.
func SkillMarkdown() []byte {
	return append([]byte(nil), skillMarkdown...)
}

// Target selects which agent ecosystems receive the skill/rule/hook files.
type Target string

const (
	TargetAll    Target = "all"
	TargetAgy    Target = "agy"
	TargetClaude Target = "claude"
)

// InstallOptions configures [Install].
type InstallOptions struct {
	Dir       string // workspace root (ignored for global skill paths when Global is true)
	Target    Target // "agy", "claude", or "all" (default "all")
	Global    bool   // install into ~/.gemini/config/skills and/or ~/.claude/skills
	SkipSkill bool   // leave SKILL.md out; only write what the other options ask for
	WithRule  bool   // write .agents/rules/featuretag.md (Antigravity)
	AgentsMD  bool   // write/update idempotent featuretag section in root AGENTS.md (requires explicit user consent)
	WithHook  bool   // configure Stop lint hook (.agents/hooks.json / .claude/settings.json) and .git/hooks/pre-commit
}

// HasAgentsMDRule reports whether root AGENTS.md in dir already contains the
// featuretag rule section.
func HasAgentsMDRule(dir string) bool {
	if dir == "" {
		dir = "."
	}
	data, err := os.ReadFile(filepath.Join(dir, "AGENTS.md"))
	if err != nil {
		return false
	}
	return strings.Contains(string(data), ruleMarkerStart)
}

// InstallResult lists files created or updated by [Install].
type InstallResult struct {
	Written []string `json:"written"`
}

const ruleMarkerStart = "<!-- featuretag:rule:start -->"
const ruleMarkerEnd = "<!-- featuretag:rule:end -->"

const ruleBody = `# featuretag Guidelines

This repository uses ` + "`featuretag`" + ` to map Go changes to product features and Jira tickets.

- **Annotate directly yourself & verify via CLI:** As the coding agent, write and maintain ` + "`//featuretag:<tags>[ // <JIRA-KEY>]`" + ` comments (no space after ` + "`//`" + `) directly in Go doc comments using your file-edit tools whenever you add, rename, or modify handlers (exported methods taking a context.Context first) in ` + "`entry_pkgs`" + ` (see ` + "`.featuretag.yml`" + `)—never leave controllers for the user to tag manually, and never run the interactive TUI (` + "`featuretag tui`" + `). Use the ` + "`featuretag`" + ` CLI (` + "`blast --format json`" + `, ` + "`annotate --format json`" + `, ` + "`lint`" + `) for deterministic call-graph checks and always finish with ` + "`featuretag lint`" + ` passing. If ` + "`featuretag`" + ` is not on ` + "`PATH`" + `, do not install or ` + "`go run`" + ` it yourself: ask the user to run ` + "`go install github.com/awbuana/featuretag/cmd/featuretag@latest`" + ` (with ` + "`$(go env GOPATH)/bin`" + ` on ` + "`PATH`" + `) and wait for them to confirm.
- **Audit existing tags on modified handlers:** ` + "`featuretag lint`" + ` only verifies that a handler has valid tags, not that its tag list is complete. Whenever you modify a handler (or a service it calls), check its existing ` + "`//featuretag:`" + ` tags against ` + "`.featuretag.yml`" + ` ` + "`features:`" + ` and the services/domains touched, and add any missing feature tags.
- **Mandatory / contract field changes:** Before or after making a field ` + "`X`" + ` mandatory, tightening validation, or changing semantics on an RPC/DTO/event struct ` + "`T`" + `, run ` + "`featuretag blast \"<T>.<X>\" --format json`" + ` to find every in-module RPC, worker, or cron process that reads ` + "`T.X`" + `, calls ` + "`Get<X>()`" + `, or constructs ` + "`T{...}`" + ` omitting ` + "`X`" + `, and grep wire keys (` + "`.proto`" + `, ` + "`json:\"...\"`" + `, event topics) across sibling processes so no downstream consumer breaks.
- **Shared service/store blast radius:** Run ` + "`featuretag blast --worktree --base HEAD --format json`" + ` to inspect affected features, run targeted test suites, and directly annotate any ` + "`unannotated_entry_points`" + ` reached.
- **Real Jira keys only:** Never invent fake Jira ticket keys; extract real keys from the prompt or Git branch/commits, or ask the user when ` + "`jira.require_ticket: true`" + ` is enabled.
`

// Install writes the embedded SKILL.md (and optional rules/hooks) to the target
// workspace or global user directory.
func Install(opts InstallOptions) (*InstallResult, error) {
	target := opts.Target
	if target == "" {
		target = TargetAll
	}
	if target != TargetAll && target != TargetAgy && target != TargetClaude {
		return nil, fmt.Errorf("unknown target %q (want agy, claude, or all)", target)
	}

	baseDir := opts.Dir
	if baseDir == "" {
		baseDir = "."
	}
	absDir, err := filepath.Abs(baseDir)
	if err != nil {
		return nil, err
	}

	home := ""
	if opts.Global {
		home, err = os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("resolve home dir: %w", err)
		}
	}

	res := &InstallResult{}
	write := func(p string, data []byte, mode os.FileMode) error {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, data, mode); err != nil {
			return err
		}
		res.Written = append(res.Written, displayPath(absDir, p))
		return nil
	}

	wantAgy := target == TargetAll || target == TargetAgy
	wantClaude := target == TargetAll || target == TargetClaude

	if wantAgy && !opts.SkipSkill {
		var skillPath string
		if opts.Global {
			skillPath = filepath.Join(home, ".gemini", "config", "skills", "featuretag", "SKILL.md")
		} else {
			skillPath = filepath.Join(absDir, ".agents", "skills", "featuretag", "SKILL.md")
		}
		if err := write(skillPath, skillMarkdown, 0o644); err != nil {
			return nil, err
		}
	}

	if wantClaude && !opts.SkipSkill {
		var skillPath string
		if opts.Global {
			skillPath = filepath.Join(home, ".claude", "skills", "featuretag", "SKILL.md")
		} else {
			skillPath = filepath.Join(absDir, ".claude", "skills", "featuretag", "SKILL.md")
		}
		if err := write(skillPath, skillMarkdown, 0o644); err != nil {
			return nil, err
		}
	}

	// The always-on rule for every agent lives in root AGENTS.md (see AgentsMD);
	// featuretag never writes CLAUDE.md.
	if opts.WithRule && !opts.Global && wantAgy {
		rulePath := filepath.Join(absDir, ".agents", "rules", "featuretag.md")
		if err := write(rulePath, []byte(ruleBody), 0o644); err != nil {
			return nil, err
		}
	}

	if opts.AgentsMD && !opts.Global {
		agentsMD := filepath.Join(absDir, "AGENTS.md")
		updated, err := upsertMarkedSection(agentsMD, ruleBody)
		if err != nil {
			return nil, err
		}
		if err := write(agentsMD, updated, 0o644); err != nil {
			return nil, err
		}
	}

	if opts.WithHook && !opts.Global {
		if wantAgy {
			hooksPath := filepath.Join(absDir, ".agents", "hooks.json")
			updated, err := upsertAgyHooksJSON(hooksPath)
			if err != nil {
				return nil, err
			}
			if err := write(hooksPath, updated, 0o644); err != nil {
				return nil, err
			}
		}
		if wantClaude {
			settingsPath := filepath.Join(absDir, ".claude", "settings.json")
			updated, err := upsertClaudeSettingsJSON(settingsPath)
			if err != nil {
				return nil, err
			}
			if err := write(settingsPath, updated, 0o644); err != nil {
				return nil, err
			}
		}
		// If absDir has a .git/hooks directory, also wire a fast pre-commit check idempotently.
		gitHooksDir := filepath.Join(absDir, ".git", "hooks")
		if info, statErr := os.Stat(gitHooksDir); statErr == nil && info.IsDir() {
			preCommit := filepath.Join(gitHooksDir, "pre-commit")
			updated, err := upsertPreCommitHook(preCommit)
			if err != nil {
				return nil, err
			}
			if err := write(preCommit, updated, 0o755); err != nil {
				return nil, err
			}
		}
	}

	return res, nil
}

func displayPath(base, abs string) string {
	if rel, err := filepath.Rel(base, abs); err == nil && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}
	return abs
}

func upsertMarkedSection(path, body string) ([]byte, error) {
	block := ruleMarkerStart + "\n" + strings.TrimSpace(body) + "\n" + ruleMarkerEnd + "\n"
	existingBytes, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return []byte(block), nil
	}
	if err != nil {
		return nil, err
	}
	existing := string(existingBytes)
	start := strings.Index(existing, ruleMarkerStart)
	end := strings.Index(existing, ruleMarkerEnd)
	if start >= 0 && end > start {
		end += len(ruleMarkerEnd)
		if end < len(existing) && existing[end] == '\n' {
			end++
		}
		return []byte(existing[:start] + block + existing[end:]), nil
	}
	sep := "\n"
	if strings.HasSuffix(existing, "\n\n") || existing == "" {
		sep = ""
	} else if !strings.HasSuffix(existing, "\n") {
		sep = "\n\n"
	}
	return []byte(existing + sep + block), nil
}

func upsertAgyHooksJSON(path string) ([]byte, error) {
	root := map[string]any{}
	if data, err := os.ReadFile(path); err == nil && len(strings.TrimSpace(string(data))) > 0 {
		if err := json.Unmarshal(data, &root); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	root["featuretag-lint"] = map[string]any{
		"Stop": []any{
			map[string]any{
				"type":    "command",
				"command": "featuretag skill stop-hook --agent agy",
				"timeout": 15,
			},
		},
	}
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

func upsertClaudeSettingsJSON(path string) ([]byte, error) {
	root := map[string]any{}
	if data, err := os.ReadFile(path); err == nil && len(strings.TrimSpace(string(data))) > 0 {
		if err := json.Unmarshal(data, &root); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	hooksMap, _ := root["hooks"].(map[string]any)
	if hooksMap == nil {
		hooksMap = map[string]any{}
	}
	const cmdStr = "featuretag skill stop-hook --agent claude"
	stopList, _ := hooksMap["Stop"].([]any)
	already := false
	for _, entry := range stopList {
		raw, _ := json.Marshal(entry)
		if strings.Contains(string(raw), "featuretag skill stop-hook") {
			already = true
			break
		}
	}
	if !already {
		stopList = append(stopList, map[string]any{
			"hooks": []any{
				map[string]any{
					"type":    "command",
					"command": cmdStr,
					"timeout": 15,
				},
			},
		})
	}
	hooksMap["Stop"] = stopList
	root["hooks"] = hooksMap
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

func upsertPreCommitHook(path string) ([]byte, error) {
	const snippet = "# featuretag:pre-commit\nif command -v featuretag >/dev/null 2>&1 && [ -f .featuretag.yml ]; then\n  featuretag lint\nfi\n"
	existingBytes, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return []byte("#!/bin/sh\nset -e\n\n" + snippet), nil
	}
	if err != nil {
		return nil, err
	}
	existing := string(existingBytes)
	if strings.Contains(existing, "# featuretag:pre-commit") {
		return existingBytes, nil
	}
	if !strings.HasSuffix(existing, "\n") {
		existing += "\n"
	}
	return []byte(existing + "\n" + snippet), nil
}

// RunStopHook implements the JSON Stop-hook protocol for Antigravity ("agy")
// and Claude Code ("claude"). It fails open on errors or re-entrant continuations
// so it never traps an agent in an infinite loop.
func RunStopHook(agentKind string, in io.Reader, out io.Writer) error {
	payloadBytes, _ := io.ReadAll(in)
	var payload struct {
		Cwd                string `json:"cwd"`
		ContinuationActive bool   `json:"continuationActive"`
		TerminationReason  string `json:"terminationReason"`
		StopHookActive     bool   `json:"stop_hook_active"`
	}
	if len(payloadBytes) > 0 {
		_ = json.Unmarshal(payloadBytes, &payload)
	}

	allowStop := func() error {
		if agentKind == "claude" {
			_, err := io.WriteString(out, "{}\n")
			return err
		}
		_, err := io.WriteString(out, `{"decision":"stop"}`+"\n")
		return err
	}

	// Never block on re-entrant stop-hook turns or non-normal terminations.
	if payload.ContinuationActive || payload.StopHookActive {
		return allowStop()
	}
	if agentKind != "claude" && payload.TerminationReason != "" && payload.TerminationReason != "NO_TOOL_CALL" {
		return allowStop()
	}

	dir := payload.Cwd
	if dir == "" {
		dir = "."
	}
	// Only enforce when .featuretag.yml is present in dir.
	if _, err := os.Stat(filepath.Join(dir, featuretag.ConfigFile)); err != nil {
		return allowStop()
	}
	opts, err := featuretag.LoadOptions(dir, "")
	if err != nil {
		return allowStop()
	}
	report, err := featuretag.Lint(opts)
	if err != nil || len(report.Problems) == 0 {
		return allowStop()
	}

	var lines []string
	limit := len(report.Problems)
	if limit > 10 {
		limit = 10
	}
	for i := 0; i < limit; i++ {
		lines = append(lines, report.Problems[i].String())
	}
	if len(report.Problems) > limit {
		lines = append(lines, fmt.Sprintf("... and %d more problem(s)", len(report.Problems)-limit))
	}
	reason := "featuretag lint reported missing or invalid annotations:\n" + strings.Join(lines, "\n") + "\nFix the //featuretag: annotations and verify `featuretag lint` passes."

	enc := json.NewEncoder(out)
	if agentKind == "claude" {
		return enc.Encode(map[string]string{
			"decision": "block",
			"reason":   reason,
		})
	}
	return enc.Encode(map[string]string{
		"decision": "continue",
		"reason":   reason,
	})
}
