package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// Init list layout:
//   0 .. len(initPkgs)-1 : entry_pkgs checkboxes
//   len(initPkgs) + 0    : jira.require_ticket
//   len(initPkgs) + 1    : features_file (features.txt)
//   len(initPkgs) + 2    : Agent Skill (SKILL.md for agy & claude)
//   len(initPkgs) + 3    : Workspace Rule (.agents/rules/featuretag.md & CLAUDE.md)
//   len(initPkgs) + 4    : Allow editing AGENTS.md (explicit user consent)
//   len(initPkgs) + 5    : Lint Stop & Pre-Commit Hooks

func (m *Model) initTotalRows() int {
	return len(m.initPkgs) + 6
}

func (m *Model) updateInit(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if m.addingInitPkg {
		switch key {
		case "esc":
			m.addingInitPkg = false
			m.initPkgInput.SetValue("")
			m.initPkgInput.Blur()
			return m, nil
		case "enter":
			pat := strings.TrimSpace(m.initPkgInput.Value())
			if pat != "" {
				m.initPkgs = append(m.initPkgs, initOptionItem{
					pkg:      pat,
					reasons:  "added manually",
					selected: true,
				})
				m.initCursor = len(m.initPkgs) - 1
			}
			m.addingInitPkg = false
			m.initPkgInput.SetValue("")
			m.initPkgInput.Blur()
			return m, nil
		default:
			var cmd tea.Cmd
			m.initPkgInput, cmd = m.initPkgInput.Update(msg)
			return m, cmd
		}
	}

	total := m.initTotalRows()
	if m.initCursor >= total && total > 0 {
		m.initCursor = total - 1
	}

	switch key {
	case "up", "k":
		if m.initCursor > 0 {
			m.initCursor--
		}
	case "down", "j":
		if m.initCursor+1 < total {
			m.initCursor++
		}
	case "+":
		m.addingInitPkg = true
		m.initPkgInput.SetValue("")
		m.initPkgInput.Focus()
	case "a":
		for i := range m.initPkgs {
			m.initPkgs[i].selected = true
		}
	case "u":
		for i := range m.initPkgs {
			m.initPkgs[i].selected = false
		}
	case "r":
		m.initRequireTicket = !m.initRequireTicket
	case " ":
		n := len(m.initPkgs)
		switch {
		case m.initCursor < n:
			m.initPkgs[m.initCursor].selected = !m.initPkgs[m.initCursor].selected
		case m.initCursor == n:
			m.initRequireTicket = !m.initRequireTicket
		case m.initCursor == n+1:
			m.initUseFeatures = !m.initUseFeatures
		case m.initCursor == n+2:
			m.initInstallSkill = !m.initInstallSkill
		case m.initCursor == n+3:
			m.initInstallRule = !m.initInstallRule
		case m.initCursor == n+4:
			m.initAllowAgentsMD = !m.initAllowAgentsMD
		case m.initCursor == n+5:
			m.initInstallHook = !m.initInstallHook
		}
	case "s":
		return m, m.cmdSaveInit(false)
	case "enter":
		return m, m.cmdSaveInit(true)
	}
	return m, nil
}

func (m *Model) viewInit(height int) string {
	var b strings.Builder
	b.WriteString(styleTitle.Render("Repository Onboarding & Agent Setup (.featuretag.yml + Skills)") + "\n")
	b.WriteString(styleMuted.Render("Select entry_pkgs, policy settings, and coding-agent skills/hooks to install.") + "\n\n")

	if m.addingInitPkg {
		b.WriteString("Add entry_pkgs pattern: " + m.initPkgInput.View() + "\n\n")
	}

	b.WriteString(styleTitle.Render("1. Candidate Entry-Point Packages (entry_pkgs)") + "  " + styleMuted.Render("(press '+' to add custom pattern)") + "\n")
	if len(m.initPkgs) == 0 {
		b.WriteString("  " + styleMuted.Render("(no candidate packages found — press '+' to add e.g. grpc/...)") + "\n")
	}
	for i, item := range m.initPkgs {
		b.WriteString(m.renderInitCheckboxRow(i, item.selected, item.pkg, item.reasons))
	}

	n := len(m.initPkgs)
	b.WriteString("\n" + styleTitle.Render("2. Validation Policy") + "\n")
	b.WriteString(m.renderInitCheckboxRow(n+0, m.initRequireTicket, "jira.require_ticket: true", "Require a Jira key (e.g. // PAY-123) on every entry point"))
	b.WriteString(m.renderInitCheckboxRow(n+1, m.initUseFeatures, "features_file: features.txt", "Catch tag typos with an explicit allowed-tags file"))

	b.WriteString("\n" + styleTitle.Render("3. Coding Agent Automation (Antigravity agy & Claude Code)") + "\n")
	b.WriteString(m.renderInitCheckboxRow(n+2, m.initInstallSkill, "Install Agent Skill (SKILL.md)", "Writes .agents/skills/featuretag/SKILL.md & .claude/skills/featuretag/SKILL.md"))
	b.WriteString(m.renderInitCheckboxRow(n+3, m.initInstallRule, "Install Workspace Rule", "Writes .agents/rules/featuretag.md & idempotent CLAUDE.md guidelines"))
	b.WriteString(m.renderInitCheckboxRow(n+4, m.initAllowAgentsMD, "Allow editing AGENTS.md", "Appends idempotent annotation & RPC field blast-radius rules to root AGENTS.md"))
	b.WriteString(m.renderInitCheckboxRow(n+5, m.initInstallHook, "Install Stop & Pre-Commit Lint Hook", "Runs fast `featuretag lint` before agents finish or commits land"))

	b.WriteString("\n" + styleMuted.Render("Press 's' to save configuration, or 'Enter' to save & continue to Service Annotation."))
	return stylePaneFocused.Width(max(40, m.width-4)).Height(height).Render(b.String())
}

func (m *Model) renderInitCheckboxRow(idx int, checked bool, label, desc string) string {
	cur := "  "
	if m.initCursor == idx {
		cur = "▸ "
	}
	box := "[ ]"
	if checked {
		box = "[x]"
	}
	left := fmt.Sprintf("%s%s %-34s", cur, box, label)
	if m.initCursor == idx {
		return styleSelectedRow.Render(left) + "  " + styleMuted.Render(desc) + "\n"
	}
	return left + "  " + styleMuted.Render(desc) + "\n"
}
