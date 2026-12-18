package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/awbuana/featuretag"
)

type blastListItem struct {
	kind   string // "feature", "unannotated", "fanout", "trace"
	title  string
	badge  string
	detail string
	fnName string
	file   string
	line   int
}

func (m *Model) buildBlastItems() []blastListItem {
	rep := m.blastReport
	if rep == nil {
		return nil
	}
	var items []blastListItem

	for _, f := range rep.Details {
		tk := ""
		if len(f.Tickets) > 0 {
			tk = " (" + strings.Join(f.Tickets, " ") + ")"
		}
		var det strings.Builder
		det.WriteString(fmt.Sprintf("Feature: %s\n", f.Name))
		if len(f.Tickets) > 0 {
			det.WriteString("Jira Tickets: " + strings.Join(f.Tickets, ", ") + "\n")
		}
		det.WriteString("\nReached Entry Points:\n")
		for _, ep := range f.EntryPoints {
			det.WriteString("  • " + ep + "\n")
		}
		items = append(items, blastListItem{
			kind:   "feature",
			title:  "[" + f.Name + "]" + tk,
			badge:  fmt.Sprintf("%d entry pt(s)", len(f.EntryPoints)),
			detail: det.String(),
		})
	}

	for _, u := range rep.Unannotated {
		var det strings.Builder
		det.WriteString("Unannotated Caller: " + u.Func + "\n")
		det.WriteString(fmt.Sprintf("Location: %s:%d\n", u.File, u.Line))
		if u.InEntryPkgs {
			det.WriteString("Status: In entry_pkgs (requires //featuretag: annotation!)\n")
		} else {
			det.WriteString("Status: Root caller reached with no annotation\n")
		}
		if len(u.SampleChain) > 0 {
			det.WriteString("\nCall Chain:\n  " + strings.Join(u.SampleChain, "\n  → ") + "\n")
		}
		det.WriteString("\nPress 'a' to jump to Annotate with unannotated callers pre-selected.")
		items = append(items, blastListItem{
			kind:   "unannotated",
			title:  u.Func,
			badge:  "[UNANNOTATED]",
			detail: det.String(),
			fnName: u.Func,
			file:   u.File,
			line:   u.Line,
		})
	}

	for _, hf := range rep.HighFanout {
		var det strings.Builder
		det.WriteString("High-Fanout Shared Helper: " + hf.Func + "\n")
		det.WriteString(fmt.Sprintf("Location: %s:%d\n", hf.File, hf.Line))
		det.WriteString("Blast Radius: " + hf.Reason + "\n")
		if len(hf.Features) > 0 {
			det.WriteString("Features Reached: " + strings.Join(hf.Features, ", ") + "\n")
		}
		det.WriteString("\nPress 'A' to annotate this helper with //featuretag:all.")
		items = append(items, blastListItem{
			kind:   "fanout",
			title:  hf.Func,
			badge:  fmt.Sprintf("[FANOUT %d]", hf.EntryCount),
			detail: det.String(),
			fnName: hf.Func,
			file:   hf.File,
			line:   hf.Line,
		})
	}

	for _, tr := range rep.Traces {
		var det strings.Builder
		det.WriteString(fmt.Sprintf("Seed: %s\nWhy:  %s\n\n", tr.Func, tr.Reason))
		if len(tr.Paths) == 0 && len(tr.UnannotatedPaths) == 0 {
			det.WriteString("No callers reached.\n")
		}
		for _, p := range tr.Paths {
			det.WriteString(fmt.Sprintf("[%s] %s\n", strings.Join(p.Features, ","), strings.Join(p.Chain, " → ")))
		}
		for _, up := range tr.UnannotatedPaths {
			det.WriteString(fmt.Sprintf("[UNANNOTATED] %s\n", strings.Join(up, " → ")))
		}
		items = append(items, blastListItem{
			kind:   "trace",
			title:  tr.Func,
			badge:  "seed",
			detail: det.String(),
			fnName: tr.Func,
		})
	}
	return items
}

func (m *Model) filteredBlastSymbols() []featuretag.SymbolInfo {
	if m.disc == nil {
		return nil
	}
	q := strings.ToLower(strings.TrimSpace(m.blastInput.Value()))
	var out []featuretag.SymbolInfo
	for _, sym := range m.disc.Symbols {
		if q == "" || strings.Contains(strings.ToLower(sym.FuncName), q) || strings.Contains(strings.ToLower(sym.File), q) {
			out = append(out, sym)
			if len(out) >= 50 {
				break
			}
		}
	}
	return out
}

func (m *Model) updateBlast(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if m.blastSearching {
		syms := m.filteredBlastSymbols()
		switch key {
		case "esc":
			m.blastSearching = false
			m.blastInput.Blur()
			return m, nil
		case "up":
			if m.blastSymCursor > 0 {
				m.blastSymCursor--
			}
			return m, nil
		case "down":
			if m.blastSymCursor+1 < len(syms) {
				m.blastSymCursor++
			}
			return m, nil
		case "enter":
			target := strings.TrimSpace(m.blastInput.Value())
			if m.blastSymCursor < len(syms) && len(syms) > 0 {
				// Use exact highlighted symbol unless typed value is an exact package/file.
				if target == "" || !strings.HasSuffix(target, ".go") {
					target = syms[m.blastSymCursor].FuncName
					m.blastInput.SetValue(target)
				}
			}
			m.blastSearching = false
			m.blastInput.Blur()
			if target != "" {
				m.blastSymbolMode = true
				m.blastTarget = target
				m.loading = true
				m.loadingMsg = "Computing blast radius for " + target + "..."
				return m, tea.Batch(m.spin.Tick, m.cmdRunBlast())
			}
			return m, nil
		default:
			var cmd tea.Cmd
			m.blastInput, cmd = m.blastInput.Update(msg)
			m.blastSymCursor = 0
			return m, cmd
		}
	}

	items := m.buildBlastItems()
	if m.blastItemCursor >= len(items) && len(items) > 0 {
		m.blastItemCursor = len(items) - 1
	}

	switch key {
	case "/":
		m.blastSearching = true
		m.blastSymbolMode = true
		m.blastInput.Focus()
		m.blastSymCursor = 0
		return m, nil

	case "m":
		m.blastSymbolMode = !m.blastSymbolMode
		if m.blastSymbolMode && m.blastTarget == "" {
			m.blastSearching = true
			m.blastInput.Focus()
			return m, nil
		}
		m.loading = true
		m.loadingMsg = "Refreshing blast radius..."
		return m, tea.Batch(m.spin.Tick, m.cmdRunBlast())

	case "w":
		m.blastSymbolMode = false
		m.blastWorktree = !m.blastWorktree
		m.loading = true
		m.loadingMsg = "Recomputing git diff blast radius..."
		return m, tea.Batch(m.spin.Tick, m.cmdRunBlast())

	case "r":
		m.loading = true
		m.loadingMsg = "Refreshing blast radius..."
		return m, tea.Batch(m.spin.Tick, m.cmdRunBlast())

	case "up", "k":
		if m.blastItemCursor > 0 {
			m.blastItemCursor--
		}
	case "down", "j":
		if m.blastItemCursor+1 < len(items) {
			m.blastItemCursor++
		}

	case "a":
		// Pre-select reached unannotated callers in Annotate tab and switch to TabAnnotate!
		if m.blastReport == nil || len(m.blastReport.Unannotated) == 0 {
			m.statusMsg = "No unannotated callers reached in current blast report."
			return m, nil
		}
		m.selectedMethods = map[string]bool{}
		matched := 0
		for _, u := range m.blastReport.Unannotated {
			m.selectedMethods[u.Func] = true
			if m.disc != nil {
				for _, sg := range m.disc.Services {
					for _, fn := range sg.Methods {
						if fn.FuncName == u.Func {
							m.expandedSvc[sg.ID] = true
							matched++
						}
					}
				}
			}
		}
		m.tab = TabAnnotate
		m.stage = stageSelect
		m.statusMsg = fmt.Sprintf("Selected %d unannotated caller(s) from blast radius. Press Enter to classify.", max(matched, len(m.blastReport.Unannotated)))
		return m, nil

	case "A":
		// Tag highlighted high-fanout candidate directly with //featuretag:all!
		if m.blastItemCursor < len(items) && items[m.blastItemCursor].kind == "fanout" {
			it := items[m.blastItemCursor]
			dir := m.opts.Dir
			m.loading = true
			m.loadingMsg = "Applying //featuretag:all to " + it.fnName + "..."
			return m, tea.Batch(m.spin.Tick, func() tea.Msg {
				_, err := featuretag.ApplyPatches(dir, []featuretag.AnnotationPatch{
					{
						File:     it.file,
						FuncName: it.fnName,
						FuncLine: it.line,
						Tags:     []string{featuretag.AllFeatures},
						Note:     "shared high-fanout helper",
					},
				})
				if err != nil {
					return msgApplied{err: err}
				}
				return msgApplied{summary: fmt.Sprintf("Tagged %s with //featuretag:all", it.fnName)}
			})
		}
	}
	return m, nil
}

func (m *Model) viewBlast(height int) string {
	leftW := max(44, (m.width*48)/100)
	rightW := max(38, m.width-leftW-4)

	var lb strings.Builder
	modeDesc := fmt.Sprintf("Git Diff (%s...%s)", m.blastBase, m.blastHead)
	if m.blastWorktree {
		modeDesc = fmt.Sprintf("Git Worktree (vs %s)", m.blastBase)
	}
	if m.blastSymbolMode {
		t := m.blastTarget
		if t == "" {
			t = "(choose symbol/pkg)"
		}
		modeDesc = "Symbol / Pkg: " + t
	}
	lb.WriteString(styleTitle.Render("Blast Radius") + "  " + styleMuted.Render("["+modeDesc+"]") + "\n")

	if m.blastSearching {
		lb.WriteString("Search: " + m.blastInput.View() + "\n\n")
		syms := m.filteredBlastSymbols()
		maxRows := max(4, height-6)
		start, end := visibleWindow(m.blastSymCursor, len(syms), maxRows)
		for i := start; i < end; i++ {
			cur := "  "
			if i == m.blastSymCursor {
				cur = "▸ "
			}
			row := fmt.Sprintf("%s%s  %s", cur, truncateStr(syms[i].FuncName, leftW-18), styleMuted.Render(syms[i].File))
			if i == m.blastSymCursor {
				lb.WriteString(styleSelectedRow.Render(cur+syms[i].FuncName) + "\n")
			} else {
				lb.WriteString(row + "\n")
			}
		}
		rightBox := stylePane.Width(rightW).Height(height).Render(
			styleTitle.Render("Symbol / Package Explorer") + "\n\n" +
				"Type any function, method (e.g. DB.GetUser), package (e.g. store/pg), or file.go:line and press Enter to trace every feature and controller that reaches it.",
		)
		leftBox := stylePaneFocused.Width(leftW).Height(height).Render(lb.String())
		return lipgloss.JoinHorizontal(lipgloss.Top, leftBox, " ", rightBox)
	}

	if m.blastReport == nil {
		lb.WriteString("\n" + styleMuted.Render("Press 'r' to analyze git diff or '/' to query any symbol/package."))
		leftBox := stylePaneFocused.Width(leftW).Height(height).Render(lb.String())
		rightBox := stylePane.Width(rightW).Height(height).Render("")
		return lipgloss.JoinHorizontal(lipgloss.Top, leftBox, " ", rightBox)
	}

	selBanner := m.blastReport.Selected
	if selBanner == "" {
		selBanner = "(none)"
	}
	lb.WriteString("Selected: " + styleTag.Render(selBanner) + "\n\n")

	items := m.buildBlastItems()
	if len(items) == 0 {
		lb.WriteString(styleMuted.Render("No changed Go seeds or affected features in current diff.\nPress '/' to explore any function or package!"))
	}
	maxRows := max(4, height-7)
	start, end := visibleWindow(m.blastItemCursor, len(items), maxRows)
	for i := start; i < end; i++ {
		it := items[i]
		cur := "  "
		if i == m.blastItemCursor {
			cur = "▸ "
		}
		var badge string
		switch it.kind {
		case "feature":
			badge = styleTag.Render(it.badge)
		case "unannotated":
			badge = styleError.Render(it.badge)
		case "fanout":
			badge = styleWarn.Render(it.badge)
		default:
			badge = styleMuted.Render(it.badge)
		}
		title := truncateStr(it.title, max(16, leftW-18))
		if i == m.blastItemCursor {
			lb.WriteString(styleSelectedRow.Render(cur+title) + " " + badge + "\n")
		} else {
			lb.WriteString(cur + title + " " + badge + "\n")
		}
	}

	var rb strings.Builder
	rb.WriteString(styleTitle.Render("Call Chain & Impact Details") + "\n\n")
	if len(m.blastReport.AllReasons) > 0 {
		rb.WriteString(styleWarn.Render("Why 'all' was selected:") + "\n")
		for _, r := range m.blastReport.AllReasons {
			rb.WriteString("  • " + r + "\n")
		}
		rb.WriteString("\n")
	}
	if m.blastItemCursor < len(items) {
		rb.WriteString(items[m.blastItemCursor].detail)
	}

	leftBox := stylePaneFocused.Width(leftW).Height(height).Render(lb.String())
	rightBox := stylePane.Width(rightW).Height(height).Render(rb.String())
	return lipgloss.JoinHorizontal(lipgloss.Top, leftBox, " ", rightBox)
}
