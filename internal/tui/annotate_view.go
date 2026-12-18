package tui

import (
	"context"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/awbuana/featuretag"
	"github.com/awbuana/featuretag/internal/agent"
	"github.com/awbuana/featuretag/internal/gitmine"
)

func (m *Model) updateAnnotate(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch m.stage {
	case stageSelect:
		return m.updateAnnotateSelect(msg)
	case stageCatalog:
		return m.updateAnnotateCatalog(msg)
	case stageReview:
		return m.updateAnnotateReview(msg)
	}
	return m, nil
}

// --- Stage 1: Service & Method Selector ---

func (m *Model) visibleTreeRows() []treeRow {
	if m.disc == nil {
		return nil
	}
	q := strings.ToLower(strings.TrimSpace(m.filterInput.Value()))
	var rows []treeRow
	for sIdx, sg := range m.disc.Services {
		svcMatch := q == "" || strings.Contains(strings.ToLower(sg.ID), q) || strings.Contains(strings.ToLower(sg.RelPkg), q)
		var matchedMethods []int
		for mIdx, fn := range sg.Methods {
			if svcMatch || strings.Contains(strings.ToLower(fn.Method), q) || strings.Contains(strings.ToLower(fn.Doc), q) {
				matchedMethods = append(matchedMethods, mIdx)
			}
		}
		if len(matchedMethods) == 0 {
			continue
		}
		rows = append(rows, treeRow{isService: true, svcIdx: sIdx})
		if m.expandedSvc[sg.ID] || (q != "" && !svcMatch) {
			for _, mIdx := range matchedMethods {
				rows = append(rows, treeRow{isService: false, svcIdx: sIdx, methodIdx: mIdx})
			}
		}
	}
	return rows
}

func (m *Model) updateAnnotateSelect(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if m.filtering {
		switch key {
		case "enter", "esc":
			if key == "esc" {
				m.filterInput.SetValue("")
			}
			m.filtering = false
			m.filterInput.Blur()
			m.treeCursor = 0
			return m, nil
		default:
			var cmd tea.Cmd
			m.filterInput, cmd = m.filterInput.Update(msg)
			m.treeCursor = 0
			return m, cmd
		}
	}

	rows := m.visibleTreeRows()
	if m.treeCursor >= len(rows) && len(rows) > 0 {
		m.treeCursor = len(rows) - 1
	}

	switch key {
	case "/":
		m.filtering = true
		m.filterInput.Focus()
		return m, nil

	case "up", "k":
		if m.treeCursor > 0 {
			m.treeCursor--
		}
	case "down", "j":
		if m.treeCursor+1 < len(rows) {
			m.treeCursor++
		}

	case "right", "l", "o":
		if m.treeCursor < len(rows) {
			sg := m.disc.Services[rows[m.treeCursor].svcIdx]
			m.expandedSvc[sg.ID] = true
		}
	case "left", "h":
		if m.treeCursor < len(rows) {
			r := rows[m.treeCursor]
			sg := m.disc.Services[r.svcIdx]
			if !r.isService {
				// Move cursor back to parent service row before collapsing.
				for i := m.treeCursor; i >= 0; i-- {
					if rows[i].isService && rows[i].svcIdx == r.svcIdx {
						m.treeCursor = i
						break
					}
				}
			}
			m.expandedSvc[sg.ID] = false
		}

	case " ":
		if m.treeCursor < len(rows) {
			r := rows[m.treeCursor]
			sg := m.disc.Services[r.svcIdx]
			if r.isService {
				allChecked := m.isServiceFullySelected(sg)
				m.setServiceSelection(sg, !allChecked)
			} else {
				fn := sg.Methods[r.methodIdx]
				if len(fn.Tags) > 0 && !m.includeTagged {
					m.statusMsg = "Already annotated — press 't' to enable re-tagging existing annotations."
				} else {
					m.selectedMethods[fn.FuncName] = !m.selectedMethods[fn.FuncName]
				}
			}
		}

	case "a":
		// Select All visible services/methods.
		seenSvc := map[int]bool{}
		for _, r := range rows {
			if !seenSvc[r.svcIdx] {
				seenSvc[r.svcIdx] = true
				m.setServiceSelection(m.disc.Services[r.svcIdx], true)
			}
		}
		m.statusMsg = fmt.Sprintf("Selected all (%d eligible method(s)).", len(m.collectSelectedMethods()))

	case "u", "n":
		// Unselect All visible services/methods.
		seenSvc := map[int]bool{}
		for _, r := range rows {
			if !seenSvc[r.svcIdx] {
				seenSvc[r.svcIdx] = true
				m.setServiceSelection(m.disc.Services[r.svcIdx], false)
			}
		}
		m.statusMsg = "Unselected all visible methods."

	case "t":
		m.includeTagged = !m.includeTagged
		if !m.includeTagged && m.disc != nil {
			for _, sg := range m.disc.Services {
				for _, fn := range sg.Methods {
					if len(fn.Tags) > 0 {
						delete(m.selectedMethods, fn.FuncName)
					}
				}
			}
			m.statusMsg = "Skipping already-annotated methods."
		} else {
			m.statusMsg = "Enabled re-tagging of already-annotated methods."
		}

	case "m":
		m.oneShotMode = !m.oneShotMode
		if m.oneShotMode {
			m.statusMsg = "Switched to One-Shot mode (single AI pass straight to review)."
		} else {
			m.statusMsg = "Switched to Guided mode (approve feature catalog first, then classify)."
		}

	case "enter":
		return m, m.cmdStartClassification()
	}

	return m, nil
}

func (m *Model) isServiceFullySelected(sg featuretag.ServiceGroup) bool {
	eligible := 0
	selected := 0
	for _, fn := range sg.Methods {
		if !m.includeTagged && len(fn.Tags) > 0 {
			continue
		}
		eligible++
		if m.selectedMethods[fn.FuncName] {
			selected++
		}
	}
	return eligible > 0 && selected == eligible
}

func (m *Model) serviceSelectionCounts(sg featuretag.ServiceGroup) (selected, eligible int) {
	for _, fn := range sg.Methods {
		if !m.includeTagged && len(fn.Tags) > 0 {
			continue
		}
		eligible++
		if m.selectedMethods[fn.FuncName] {
			selected++
		}
	}
	return selected, eligible
}

func (m *Model) setServiceSelection(sg featuretag.ServiceGroup, sel bool) {
	for _, fn := range sg.Methods {
		if !m.includeTagged && len(fn.Tags) > 0 {
			continue
		}
		if sel {
			m.selectedMethods[fn.FuncName] = true
		} else {
			delete(m.selectedMethods, fn.FuncName)
		}
	}
}

// --- Stage 2: Guided Feature Catalog Editor ---

func (m *Model) updateAnnotateCatalog(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if m.addingCatTag {
		switch key {
		case "esc":
			m.addingCatTag = false
			m.catInput.SetValue("")
			m.catInput.Blur()
			return m, nil
		case "enter":
			tag := agent.NormalizeTag(m.catInput.Value())
			if tag == "" || tag == featuretag.AllFeatures {
				m.errMsg = "Enter a valid lowercase feature tag (letters, digits, - and _, not 'all')."
				return m, nil
			}
			for i := range m.catItems {
				if m.catItems[i].tag == tag {
					m.catItems[i].selected = true
					m.addingCatTag = false
					m.catInput.SetValue("")
					m.catInput.Blur()
					return m, nil
				}
			}
			m.catItems = append(m.catItems, catalogItem{
				tag:      tag,
				desc:     "Added manually",
				source:   "user",
				selected: true,
			})
			m.catCursor = len(m.catItems) - 1
			m.addingCatTag = false
			m.catInput.SetValue("")
			m.catInput.Blur()
			return m, nil
		default:
			var cmd tea.Cmd
			m.catInput, cmd = m.catInput.Update(msg)
			return m, cmd
		}
	}

	switch key {
	case "esc", "backspace":
		m.stage = stageSelect
		return m, nil
	case "up", "k":
		if m.catCursor > 0 {
			m.catCursor--
		}
	case "down", "j":
		if m.catCursor+1 < len(m.catItems) {
			m.catCursor++
		}
	case " ":
		if m.catCursor < len(m.catItems) {
			m.catItems[m.catCursor].selected = !m.catItems[m.catCursor].selected
		}
	case "+", "n":
		m.addingCatTag = true
		m.catInput.SetValue("")
		m.catInput.Focus()
	case "a":
		for i := range m.catItems {
			m.catItems[i].selected = true
		}
	case "u":
		for i := range m.catItems {
			m.catItems[i].selected = false
		}
	case "enter":
		var catalog []string
		for _, it := range m.catItems {
			if it.selected {
				catalog = append(catalog, it.tag)
			}
		}
		if len(catalog) == 0 {
			m.errMsg = "Select or add at least one feature tag in the catalog."
			return m, nil
		}
		return m, m.cmdClassifyWithCatalog(nil, m.curDossiers, catalog, false)
	}
	return m, nil
}

// --- Stage 3: Proposal Review, Inline Edit, Deep Inspect & Apply ---

func (m *Model) updateAnnotateReview(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if m.editingReview {
		switch key {
		case "esc":
			m.editingReview = false
			m.editTagInput.Blur()
			m.editTktInput.Blur()
			return m, nil
		case "tab", "down", "up":
			if m.editField == 0 {
				m.editField = 1
				m.editTagInput.Blur()
				m.editTktInput.Focus()
			} else {
				m.editField = 0
				m.editTktInput.Blur()
				m.editTagInput.Focus()
			}
			return m, nil
		case "enter":
			if m.reviewCursor < len(m.reviewItems) {
				var tags []string
				for _, part := range strings.Split(m.editTagInput.Value(), ",") {
					t := agent.NormalizeTag(part)
					if t != "" {
						tags = append(tags, t)
					}
				}
				if len(tags) == 0 {
					m.errMsg = "Enter at least one valid lowercase tag (comma-separated)."
					return m, nil
				}
				tickets := gitmine.ExtractKeys(strings.ToUpper(m.editTktInput.Value()))
				if _, err := featuretag.FormatDirective(tags, tickets, ""); err != nil {
					m.errMsg = err.Error()
					return m, nil
				}
				it := &m.reviewItems[m.reviewCursor]
				it.proposal.Tags = tags
				it.proposal.Tickets = tickets
				it.accepted = true
				m.refreshSingleReviewDiff(m.reviewCursor)
			}
			m.editingReview = false
			m.editTagInput.Blur()
			m.editTktInput.Blur()
			return m, nil
		default:
			var cmd tea.Cmd
			if m.editField == 0 {
				m.editTagInput, cmd = m.editTagInput.Update(msg)
			} else {
				m.editTktInput, cmd = m.editTktInput.Update(msg)
			}
			return m, cmd
		}
	}

	switch key {
	case "esc", "b":
		m.stage = stageSelect
		return m, nil
	case "up", "k":
		if m.reviewCursor > 0 {
			m.reviewCursor--
		}
	case "down", "j":
		if m.reviewCursor+1 < len(m.reviewItems) {
			m.reviewCursor++
		}
	case " ":
		if m.reviewCursor < len(m.reviewItems) {
			m.reviewItems[m.reviewCursor].accepted = !m.reviewItems[m.reviewCursor].accepted
		}
	case "a":
		for i := range m.reviewItems {
			m.reviewItems[i].accepted = true
		}
	case "u":
		for i := range m.reviewItems {
			m.reviewItems[i].accepted = false
		}
	case "e":
		if m.reviewCursor < len(m.reviewItems) {
			it := m.reviewItems[m.reviewCursor]
			m.editingReview = true
			m.editField = 0
			m.editTagInput.SetValue(strings.Join(it.proposal.Tags, ","))
			m.editTktInput.SetValue(strings.Join(it.proposal.Tickets, " "))
			m.editTagInput.Focus()
			m.editTktInput.Blur()
		}
	case "d":
		if m.reviewCursor < len(m.reviewItems) {
			if m.runner == nil || m.runner.Kind == agent.KindNone {
				m.errMsg = "Deep inspect requires agy or claude on PATH (press 'g' to switch agent)."
				return m, nil
			}
			idx := m.reviewCursor
			dossier := m.reviewItems[idx].dossier
			runner := m.runner
			var catalog []string
			if m.disc != nil {
				catalog = append(catalog, m.disc.KnownFeatures...)
			}
			for _, ci := range m.catItems {
				if ci.selected {
					catalog = append(catalog, ci.tag)
				}
			}
			m.loading = true
			m.loadingMsg = fmt.Sprintf("Deep-inspecting %s with %s read-only repo tools...", dossier.FuncName, m.runnerLabel())
			return m, tea.Batch(m.spin.Tick, func() tea.Msg {
				p, err := runner.DeepInspectMethod(context.Background(), catalog, true, dossier)
				return msgDeepInspectDone{idx: idx, proposal: p, err: err}
			})
		}
	case "enter", "w":
		return m, m.cmdApplyAcceptedProposals()
	}
	return m, nil
}

// --- Rendering Annotate Stages ---

func (m *Model) viewAnnotate(height int) string {
	switch m.stage {
	case stageSelect:
		return m.renderAnnotateSelect(height)
	case stageCatalog:
		return m.renderAnnotateCatalog(height)
	case stageReview:
		return m.renderAnnotateReview(height)
	}
	return ""
}

func (m *Model) renderAnnotateSelect(height int) string {
	leftW := max(42, (m.width*52)/100)
	rightW := max(36, m.width-leftW-4)

	modeBadge := "Guided (2-Step: Catalog → Tag)"
	if m.oneShotMode {
		modeBadge = "One-Shot (Single AI Pass)"
	}
	retagBadge := "skip tagged"
	if m.includeTagged {
		retagBadge = "include tagged"
	}

	var lb strings.Builder
	lb.WriteString(styleTitle.Render("Services & Entry Points") + "  " + styleMuted.Render(fmt.Sprintf("[%s · %s]", modeBadge, retagBadge)) + "\n")
	if m.filtering || m.filterInput.Value() != "" {
		lb.WriteString("Filter: " + m.filterInput.View() + "\n")
	} else {
		selCount := len(m.collectSelectedMethods())
		lb.WriteString(styleMuted.Render(fmt.Sprintf("%d method(s) selected for classification", selCount)) + "\n")
	}
	lb.WriteString("\n")

	rows := m.visibleTreeRows()
	maxListLines := max(4, height-6)
	start, end := visibleWindow(m.treeCursor, len(rows), maxListLines)

	if len(rows) == 0 {
		lb.WriteString(styleMuted.Render("No candidate services or methods found."))
	}
	for i := start; i < end; i++ {
		r := rows[i]
		sg := m.disc.Services[r.svcIdx]
		cursor := "  "
		if i == m.treeCursor {
			cursor = "▸ "
		}

		var line string
		if r.isService {
			arrow := "▶"
			if m.expandedSvc[sg.ID] {
				arrow = "▼"
			}
			sel, elig := m.serviceSelectionCounts(sg)
			box := "[ ]"
			if elig == 0 {
				box = "[✓]"
			} else if sel == elig {
				box = "[x]"
			} else if sel > 0 {
				box = "[-]"
			}
			tagged := sg.AnnotatedCount()
			line = fmt.Sprintf("%s%s %s %s  (%d/%d tagged)", cursor, box, arrow, sg.ID, tagged, len(sg.Methods))
		} else {
			fn := sg.Methods[r.methodIdx]
			box := "[ ]"
			if len(fn.Tags) > 0 && !m.includeTagged {
				box = "[✓]"
			} else if m.selectedMethods[fn.FuncName] {
				box = "[x]"
			}
			tagNote := ""
			if len(fn.Tags) > 0 {
				tagNote = " " + styleTag.Render("["+strings.Join(fn.Tags, ",")+"]")
			}
			line = fmt.Sprintf("%s    %s .%s%s", cursor, box, fn.Method, tagNote)
		}

		if i == m.treeCursor {
			lb.WriteString(styleSelectedRow.Render(line) + "\n")
		} else {
			lb.WriteString(line + "\n")
		}
	}

	var rb strings.Builder
	rb.WriteString(styleTitle.Render("Inspector") + "\n\n")
	if m.treeCursor < len(rows) {
		r := rows[m.treeCursor]
		sg := m.disc.Services[r.svcIdx]
		if r.isService {
			rb.WriteString(fmt.Sprintf("Service:  %s\nPackage:  %s\nMethods:  %d (%d annotated)\n", sg.Receiver, sg.RelPkg, len(sg.Methods), sg.AnnotatedCount()))
			if len(sg.Reasons) > 0 {
				rb.WriteString("Signals:  " + strings.Join(sg.Reasons, ", ") + "\n")
			}
			rb.WriteString("\nMethods:\n")
			for _, fn := range sg.Methods {
				t := "(unannotated)"
				if len(fn.Tags) > 0 {
					t = strings.Join(fn.Tags, ",")
				}
				rb.WriteString(fmt.Sprintf("  • %s  → %s\n", fn.Method, t))
			}
		} else {
			fn := sg.Methods[r.methodIdx]
			rb.WriteString(fmt.Sprintf("Method:   %s\nLocation: %s:%d\n", fn.FuncName, fn.File, fn.FuncLine))
			rb.WriteString("Sig:      " + truncateStr(fn.Signature, rightW-12) + "\n")
			if fn.Doc != "" {
				rb.WriteString("Doc:      " + truncateStr(fn.Doc, rightW-12) + "\n")
			}
			if len(fn.Tags) > 0 {
				rb.WriteString("Current:  //featuretag:" + strings.Join(fn.Tags, ",") + "\n")
			}
			if len(fn.Tickets) > 0 {
				rb.WriteString("Tickets:  " + strings.Join(fn.Tickets, ", ") + "\n")
			}
			if len(fn.ASTCallees) > 0 {
				rb.WriteString("\nDirect calls:\n")
				for _, c := range fn.ASTCallees {
					rb.WriteString("  → " + c + "\n")
				}
			}
		}
	}

	leftBox := stylePaneFocused.Width(leftW).Height(height).Render(lb.String())
	rightBox := stylePane.Width(rightW).Height(height).Render(rb.String())
	return lipgloss.JoinHorizontal(lipgloss.Top, leftBox, " ", rightBox)
}

func (m *Model) renderAnnotateCatalog(height int) string {
	var b strings.Builder
	b.WriteString(styleTitle.Render("Step 1/2 · Approve Feature Tag Catalog") + "\n")
	b.WriteString(styleMuted.Render("Toggle allowed feature tags (or press '+' to add one) before classifying handlers.") + "\n\n")

	if m.addingCatTag {
		b.WriteString("Add feature tag: " + m.catInput.View() + "\n\n")
	}

	maxLines := max(4, height-7)
	start, end := visibleWindow(m.catCursor, len(m.catItems), maxLines)
	for i := start; i < end; i++ {
		it := m.catItems[i]
		cursor := "  "
		if i == m.catCursor {
			cursor = "▸ "
		}
		box := "[ ]"
		if it.selected {
			box = "[x]"
		}
		line := fmt.Sprintf("%s%s %-18s  %s", cursor, box, it.tag, styleMuted.Render(it.desc))
		if i == m.catCursor {
			b.WriteString(styleSelectedRow.Render(fmt.Sprintf("%s%s %-18s", cursor, box, it.tag)) + "  " + styleMuted.Render(it.desc) + "\n")
		} else {
			b.WriteString(line + "\n")
		}
	}
	return stylePaneFocused.Width(max(40, m.width-4)).Height(height).Render(b.String())
}

func (m *Model) renderAnnotateReview(height int) string {
	leftW := max(44, (m.width*50)/100)
	rightW := max(38, m.width-leftW-4)

	acceptedCount := 0
	for _, it := range m.reviewItems {
		if it.accepted {
			acceptedCount++
		}
	}

	var lb strings.Builder
	lb.WriteString(styleTitle.Render(fmt.Sprintf("Review Proposals (%d/%d selected)", acceptedCount, len(m.reviewItems))) + "\n\n")

	maxLines := max(4, height-5)
	start, end := visibleWindow(m.reviewCursor, len(m.reviewItems), maxLines)
	for i := start; i < end; i++ {
		it := m.reviewItems[i]
		cursor := "  "
		if i == m.reviewCursor {
			cursor = "▸ "
		}
		box := "[ ]"
		if it.accepted {
			box = "[x]"
		}
		tagsStr := strings.Join(it.proposal.Tags, ",")
		if tagsStr == "" {
			tagsStr = "(none)"
		}
		badges := ""
		if len(it.proposal.NewTags) > 0 {
			badges += " " + styleNewBadge.Render("[NEW]")
		}
		if m.opts.RequireTicket && len(it.proposal.Tickets) == 0 {
			badges += " " + styleError.Render("[NO TICKET]")
		} else if len(it.proposal.Tickets) > 0 {
			badges += " " + styleMuted.Render("("+strings.Join(it.proposal.Tickets, " ")+")")
		}
		shortFn := it.dossier.Receiver + "." + it.dossier.Method
		row := fmt.Sprintf("%s%s %-26s → %s%s", cursor, box, truncateStr(shortFn, 26), styleTag.Render(tagsStr), badges)
		if i == m.reviewCursor {
			lb.WriteString(styleSelectedRow.Render(fmt.Sprintf("%s%s %-26s", cursor, box, truncateStr(shortFn, 26))) + " → " + styleTag.Render(tagsStr) + badges + "\n")
		} else {
			lb.WriteString(row + "\n")
		}
	}

	var rb strings.Builder
	if m.editingReview && m.reviewCursor < len(m.reviewItems) {
		it := m.reviewItems[m.reviewCursor]
		rb.WriteString(styleTitle.Render("Edit Annotation · "+it.dossier.FuncName) + "\n\n")
		rb.WriteString("Tags (comma-separated, lowercase):\n  " + m.editTagInput.View() + "\n\n")
		rb.WriteString("Jira Tickets (optional, e.g. PAY-123):\n  " + m.editTktInput.View() + "\n\n")
		rb.WriteString(styleMuted.Render("Tab/↑/↓: switch field · Enter: save · Esc: cancel"))
	} else if m.reviewCursor < len(m.reviewItems) {
		it := m.reviewItems[m.reviewCursor]
		rb.WriteString(styleTitle.Render(it.dossier.FuncName) + "  " + styleMuted.Render("["+strings.ToUpper(it.proposal.Confidence)+"]") + "\n")
		rb.WriteString(styleMuted.Render(fmt.Sprintf("%s:%d", it.dossier.File, it.dossier.FuncLine)) + "\n")
		if it.proposal.Rationale != "" {
			rb.WriteString("Why: " + truncateStr(it.proposal.Rationale, rightW-8) + "\n")
		}
		if len(it.dossier.DownstreamCallees) > 0 {
			rb.WriteString("Calls: " + truncateStr(strings.Join(it.dossier.DownstreamCallees, ", "), rightW-10) + "\n")
		}
		rb.WriteString("\n" + styleTitle.Render("AST Patch Preview") + "\n")
		rb.WriteString(colorizeUnifiedDiff(it.diff, max(4, height-10)))
	}

	leftBox := stylePaneFocused.Width(leftW).Height(height).Render(lb.String())
	rightBox := stylePane.Width(rightW).Height(height).Render(rb.String())
	return lipgloss.JoinHorizontal(lipgloss.Top, leftBox, " ", rightBox)
}

func colorizeUnifiedDiff(diff string, maxLines int) string {
	lines := strings.Split(strings.TrimRight(diff, "\n"), "\n")
	if len(lines) > maxLines {
		lines = append(lines[:maxLines-1], "...")
	}
	var b strings.Builder
	for _, line := range lines {
		switch {
		case strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++"):
			b.WriteString(styleDiffAdd.Render(line) + "\n")
		case strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---"):
			b.WriteString(styleDiffDel.Render(line) + "\n")
		case strings.HasPrefix(line, "@@"):
			b.WriteString(styleDiffHunk.Render(line) + "\n")
		default:
			b.WriteString(styleMuted.Render(line) + "\n")
		}
	}
	return b.String()
}

func visibleWindow(cursor, total, maxRows int) (int, int) {
	if total <= maxRows {
		return 0, total
	}
	start := cursor - maxRows/2
	if start < 0 {
		start = 0
	}
	end := start + maxRows
	if end > total {
		end = total
		start = end - maxRows
	}
	return start, end
}

func truncateStr(s string, limit int) string {
	if limit <= 4 || len(s) <= limit {
		return s
	}
	return s[:limit-3] + "..."
}
