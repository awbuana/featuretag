package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

func (m *Model) View() string {
	width := max(40, m.width-2)
	height := max(8, m.height-6)

	module := ""
	if m.disc != nil {
		module = " · " + m.disc.ModulePath
	}
	title, body, help := m.screen(width, height)
	if m.loading {
		body, help = m.spin.View()+" "+m.loadingMsg, "q: quit"
	}

	var b strings.Builder
	b.WriteString(styleTitle.Render("featuretag") + styleMuted.Render(module) + "\n")
	content := styleTitle.Render(title) + "\n\n" + strings.TrimRight(body, "\n")
	b.WriteString(stylePane.Width(width).Height(height).MaxHeight(height+2).Render(content) + "\n")
	if m.errMsg != "" {
		b.WriteString(styleError.Width(width).Render(m.errMsg) + "\n")
	}
	b.WriteString(styleMuted.Render(help))
	return b.String()
}

// stepTitle numbers the screens this run will actually show.
func (m *Model) stepTitle(s step, title string) string {
	first, total := stepServices, 3
	if m.setup {
		first, total = stepAgent, 6
	}
	return fmt.Sprintf("Step %d of %d · %s", int(s-first)+1, total, title)
}

func (m *Model) screen(width, height int) (title, body, help string) {
	rows := max(3, height-7)
	switch m.step {
	case stepAgent:
		var b strings.Builder
		b.WriteString("It labels your handlers and gets the skill and rule files.\n\n")
		for i, name := range agentNames {
			status := styleTag.Render("found")
			if !agentFound(name) {
				status = styleWarn.Render("not found")
			}
			b.WriteString(m.line(i, fmt.Sprintf("%-20s", agentTitles[name])) + " " + status + "\n")
		}
		if !agentFound(agentNames[m.cursor]) {
			b.WriteString("\n" + styleMuted.Render("Setup still works, but labeling waits until it is installed."))
		}
		title = "Which coding agent do you use?"
		if m.setup {
			title = m.stepTitle(stepAgent, title)
		}
		return title, b.String(), "↑/↓: move  Enter: next  q: quit"

	case stepFolders:
		return m.stepTitle(stepFolders, "Where are your handlers?"), m.folderBody(rows),
			"Type folder patterns  Enter: next  Esc: back  ctrl+c: quit"

	case stepInstall:
		var b strings.Builder
		b.WriteString("Enter writes " + m.cfg.ConfigFile + " and what you tick here.\n\n")
		all := m.installRows()
		for i, r := range all {
			b.WriteString(m.line(i, box(*r.on)+" "+r.label) + "\n")
		}
		b.WriteString("\n" + styleMuted.Render(all[m.cursor].help))
		return m.stepTitle(stepInstall, "What should be installed?"), b.String(),
			"↑/↓: move  Space: tick  Enter: write files  Esc: back  q: quit"

	case stepServices:
		var b strings.Builder
		fmt.Fprintf(&b, "%d handlers selected.\n\n", len(m.selectedMethods()))
		m.window(&b, len(m.services), rows, func(i int) string {
			s := m.services[i]
			return m.line(i, fmt.Sprintf("%s %-40s %d handlers", box(s.selected), s.group.ID, len(s.methods)))
		})
		return m.stepTitle(stepServices, "Which services should be labeled?"), b.String(),
			"↑/↓: move  Space: tick  a: all  u: none  Enter: next  q: quit"

	case stepNames:
		var b strings.Builder
		b.WriteString("Handlers will only be labeled with the names you tick.\n\n")
		m.window(&b, len(m.names), rows, func(i int) string {
			n := m.names[i]
			return m.line(i, fmt.Sprintf("%s %-18s", box(n.selected), n.tag)) + "  " + styleMuted.Render(truncate(n.desc, width-32))
		})
		if m.addingName {
			b.WriteString("\nNew name: " + m.nameInput.View())
		}
		return m.stepTitle(stepNames, "Approve the feature names"), b.String(),
			"↑/↓: move  Space: tick  +: add  Enter: label handlers  Esc: back  q: quit"

	case stepReview:
		return m.stepTitle(stepReview, "Check the labels"), m.reviewBody(width, rows),
			"Space: tick  e: edit  d: deeper look  a: all  u: none  Enter: apply  Esc: back  q: quit"

	case stepDone:
		return "Done", strings.Join(m.done, "\n"), "Enter: close"
	}
	return "", "", ""
}

func (m *Model) folderBody(rows int) string {
	var b strings.Builder
	b.WriteString("Folder patterns, separated by commas. * matches one folder, /... everything below.\n\n")
	b.WriteString(m.folders.View() + "\n\n")

	patterns := splitPatterns(m.folders.Value())
	services := m.matched(patterns)
	if len(patterns) == 0 {
		services = m.disc.Services
		b.WriteString(styleMuted.Render("Folders that have handlers:") + "\n")
	}
	var folders []string
	counts := map[string]int{}
	for _, sg := range services {
		if counts[sg.RelPkg] == 0 {
			folders = append(folders, sg.RelPkg)
		}
		counts[sg.RelPkg] += len(sg.Methods)
	}
	if len(folders) == 0 {
		b.WriteString(styleWarn.Render("No handlers match.") + "\n")
		b.WriteString(styleMuted.Render("A handler is an exported method whose first argument is context.Context."))
	}
	for i, f := range folders {
		if i == rows {
			b.WriteString(styleMuted.Render(fmt.Sprintf("  ...and %d more folders", len(folders)-rows)))
			break
		}
		fmt.Fprintf(&b, "  %-40s %d handlers\n", f, counts[f])
	}
	return b.String()
}

func (m *Model) reviewBody(width, rows int) string {
	it := m.review[m.cursor]
	var b strings.Builder
	m.window(&b, len(m.review), max(3, rows/2), func(i int) string {
		r := m.review[i]
		tags := strings.Join(r.proposal.Tags, ",")
		if tags == "" {
			tags = "(none)"
		}
		name := truncate(r.dossier.Receiver+"."+r.dossier.Method, 40)
		return m.line(i, fmt.Sprintf("%s %-40s", box(r.accepted), name)) + " " + styleTag.Render(tags) + " " + styleMuted.Render(strings.Join(r.proposal.Tickets, " "))
	})
	b.WriteString("\n")
	if m.editing {
		b.WriteString("Names:   " + m.tagInput.View() + "\nTickets: " + m.tktInput.View() + "\n" +
			styleMuted.Render("Tab: switch field  Enter: save  Esc: cancel"))
		return b.String()
	}
	fmt.Fprintf(&b, "%s\n", styleMuted.Render(fmt.Sprintf("%s:%d", it.dossier.File, it.dossier.FuncLine)))
	if it.proposal.Rationale != "" {
		b.WriteString(truncate("Why: "+it.proposal.Rationale, width-4) + "\n")
	}
	for _, line := range strings.Split(strings.TrimRight(it.diff, "\n"), "\n") {
		style := styleMuted
		switch {
		case strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++"):
			style = styleDiffAdd
		case strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---"):
			style = styleDiffDel
		case strings.HasPrefix(line, "@@"):
			style = styleDiffHunk
		}
		b.WriteString(style.Render(truncate(strings.ReplaceAll(line, "\t", "  "), width-4)) + "\n")
	}
	return b.String()
}

// window renders the rows around the cursor.
func (m *Model) window(b *strings.Builder, total, rows int, render func(int) string) {
	start := max(0, min(m.cursor-rows/2, total-rows))
	for i := start; i < min(total, start+rows); i++ {
		b.WriteString(render(i) + "\n")
	}
	if total > rows {
		b.WriteString(styleMuted.Render(fmt.Sprintf("  %d of %d", m.cursor+1, total)) + "\n")
	}
}

func (m *Model) line(i int, text string) string {
	if i == m.cursor {
		return lipgloss.NewStyle().Bold(true).Foreground(colorAccent).Render("▸ " + text)
	}
	return "  " + text
}

func box(on bool) string {
	if on {
		return "[x]"
	}
	return "[ ]"
}

func truncate(s string, limit int) string {
	r := []rune(s)
	if limit <= 4 || len(r) <= limit {
		return s
	}
	return string(r[:limit-3]) + "..."
}
