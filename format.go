package featuretag

import (
	"fmt"
	"io"
	"strings"
)

// GrepMatchAll is what [Selection.Grep] returns when every feature is
// selected: a pattern that matches every test, tagged or not.
const GrepMatchAll = ".*"

// Grep returns a regular expression for Playwright's --grep that matches the
// tests tagged with the selected features, written as Playwright tags
// ("@billing"). It returns [GrepMatchAll] when All is set, and "" when no
// feature is selected, so callers can skip the run.
//
// A tag only matches as a whole: "@user" does not match "@user_admin".
func (s *Selection) Grep() string {
	if s.All {
		return GrepMatchAll
	}
	if len(s.Features) == 0 {
		return ""
	}
	// Tags hold only [a-z0-9_-], so they need no escaping. The lookahead
	// stops "@user" from matching a longer tag such as "@user-admin".
	return "@(?:" + strings.Join(s.Features, "|") + `)(?![\w-])`
}

// Markdown writes the selection as GitHub-flavored Markdown, for a pull
// request comment or a CI job summary: the selected features, why "all" was
// chosen, a table of features with their Jira tickets and entry points, and
// the call paths behind them in a collapsed section.
func (s *Selection) Markdown(w io.Writer) {
	sel := s.String()
	if sel == "" {
		fmt.Fprintln(w, "### featuretag: no feature affected")
		fmt.Fprintln(w)
		fmt.Fprintln(w, "The change reaches no annotated entry point, so no feature suite needs to run.")
	} else {
		fmt.Fprintf(w, "### featuretag: `%s`\n", sel)
	}

	if s.All {
		fmt.Fprintln(w)
		fmt.Fprintln(w, "**Every feature is selected because:**")
		fmt.Fprintln(w)
		for _, r := range s.AllReasons {
			fmt.Fprintf(w, "- %s\n", mdInline(r))
		}
	}

	if len(s.Details) > 0 {
		fmt.Fprintln(w)
		fmt.Fprintln(w, "| Feature | Jira tickets | Entry points |")
		fmt.Fprintln(w, "|---|---|---|")
		for _, f := range s.Details {
			tickets := "—"
			if len(f.Tickets) > 0 {
				tickets = mdCell(strings.Join(f.Tickets, ", "))
			}
			eps := make([]string, len(f.EntryPoints))
			for i, ep := range f.EntryPoints {
				eps[i] = mdCode(ep)
			}
			fmt.Fprintf(w, "| `%s` | %s | %s |\n", f.Name, tickets, mdCell(strings.Join(eps, "<br>")))
		}
	}

	if len(s.Traces) > 0 {
		fmt.Fprintln(w)
		fmt.Fprintf(w, "<details><summary>Why: %d changed %s</summary>\n\n", len(s.Traces), plural(len(s.Traces), "function", "functions"))
		for _, t := range s.Traces {
			fmt.Fprintf(w, "- %s (%s)\n", mdCode(t.Func), mdInline(t.Reason))
			if len(t.Paths) == 0 {
				fmt.Fprintln(w, "  - no annotated entry point reaches it")
			}
			for _, p := range t.Paths {
				tickets := ""
				if len(p.Tickets) > 0 {
					tickets = " (" + strings.Join(p.Tickets, " ") + ")"
				}
				chain := make([]string, len(p.Chain))
				for i, c := range p.Chain {
					chain[i] = mdCode(c)
				}
				fmt.Fprintf(w, "  - `[%s]`%s %s\n", strings.Join(p.Features, ","), tickets, strings.Join(chain, " → "))
			}
		}
		fmt.Fprintln(w)
		fmt.Fprintln(w, "</details>")
	}
}

// mdCode wraps s in a code span. Go identifiers hold no backticks, but a
// longer fence keeps the span intact if one ever does.
func mdCode(s string) string {
	if strings.Contains(s, "`") {
		return "`` " + s + " ``"
	}
	return "`" + s + "`"
}

// mdCell escapes the pipes that would split a table cell.
func mdCell(s string) string {
	return strings.ReplaceAll(s, "|", `\|`)
}

// mdInline keeps free text on one list line.
func mdInline(s string) string {
	return strings.ReplaceAll(s, "\n", " ")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
