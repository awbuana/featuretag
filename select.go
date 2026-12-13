package featuretag

import (
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"
)

// Selection is the result of [Select].
type Selection struct {
	// All is set when every feature must be tested; AllReasons says why.
	All        bool
	AllReasons []string

	// Features are the selected tags, sorted. Empty when All is set or when
	// the change reaches no feature.
	Features []string

	// Details describes each feature the change reaches, sorted by name,
	// with the entry points and Jira tickets behind it. Filled even when
	// All is set.
	Details []Feature

	// Traces explain the selection, one per changed function.
	Traces []Trace
}

// Trace records how one changed function maps to features.
type Trace struct {
	Func   string // the changed function, e.g. (*store/pg.DB).GetUser
	Reason string // e.g. "changed at store/pg/user.go:14"
	Paths  []Path // one per annotated entry point it reaches
}

// Path is a call chain from an annotated entry point down to a changed function.
type Path struct {
	Features []string
	Tickets  []string // Jira keys on the entry point's annotation
	Chain    []string // entry point first, changed function last
}

// Feature is one affected feature and what leads to it.
type Feature struct {
	Name        string   `json:"feature"`
	Tickets     []string `json:"tickets"`      // Jira keys on the reached entry points, sorted
	EntryPoints []string `json:"entry_points"` // reached entry points, sorted
}

// String returns "all", the comma-separated features, or "".
func (s *Selection) String() string {
	if s.All {
		return AllFeatures
	}
	return strings.Join(s.Features, ",")
}

// Explain writes a human-readable account of the selection.
func (s *Selection) Explain(w io.Writer) {
	for _, t := range s.Traces {
		fmt.Fprintf(w, "%s (%s)\n", t.Func, t.Reason)
		if len(t.Paths) == 0 {
			fmt.Fprintln(w, "    no annotated entry point reaches it")
		}
		for _, p := range t.Paths {
			tickets := ""
			if len(p.Tickets) > 0 {
				tickets = " (" + strings.Join(p.Tickets, " ") + ")"
			}
			fmt.Fprintf(w, "    [%s]%s %s\n", strings.Join(p.Features, ","), tickets, strings.Join(p.Chain, " → "))
		}
	}
	for _, r := range s.AllReasons {
		fmt.Fprintln(w, "all features: "+r)
	}
	sel := s.String()
	if sel == "" {
		sel = "(none)"
	}
	fmt.Fprintln(w, "selected: "+sel)
}

func (s *Selection) selectAll(reason string) {
	s.All = true
	s.AllReasons = append(s.AllReasons, reason)
}

// Select returns the features that the changes in d can affect. Changed files
// outside opts.Dir are ignored. The module is only loaded when Go files in it
// changed.
func Select(opts Options, d *Diff) (*Selection, error) {
	dir, err := opts.absDir()
	if err != nil {
		return nil, err
	}
	sel := &Selection{}
	var goFiles []string
	for _, abs := range d.Files {
		rel, err := filepath.Rel(dir, abs)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue // outside the module
		}
		rel = filepath.ToSlash(rel)
		switch {
		case matchAny(opts.Ignore, rel):
		case matchAny(opts.AllOn, rel):
			sel.selectAll(rel + " matches AllOn")
		case strings.HasSuffix(rel, "_test.go"):
		case strings.HasSuffix(rel, ".go"):
			goFiles = append(goFiles, abs)
		}
	}
	if len(goFiles) > 0 && !sel.All {
		if err := analyze(sel, opts, dir, d, goFiles); err != nil {
			return nil, err
		}
	}
	if sel.All {
		sel.Features = nil
	}
	return sel, nil
}

func analyze(sel *Selection, opts Options, dir string, d *Diff, goFiles []string) error {
	p, err := load(dir, opts.Patterns)
	if err != nil {
		return err
	}
	known, err := opts.knownFeatures(dir)
	if err != nil {
		return err
	}
	if problems := p.validate(known); len(problems) > 0 {
		return &AnnotationError{Problems: problems}
	}
	cg, err := p.callGraph(opts.Algo)
	if err != nil {
		return err
	}

	seeds, unmapped := p.seeds(d, goFiles)
	if opts.FailOpen {
		for _, u := range unmapped {
			sel.selectAll(u)
		}
	}
	features := map[string]*featureAcc{}
	for _, s := range seeds {
		t := Trace{Func: p.name(s.fn), Reason: s.reason}
		hits := p.walk(cg, s.fn)
		if len(hits) == 0 && opts.FailOpen && !isMain(s.fn) {
			sel.selectAll(t.Func + " reaches no annotated entry point")
		}
		for _, h := range hits {
			path := Path{Features: h.features, Tickets: p.ticketsOf(h.entry)}
			for _, fn := range h.chain {
				path.Chain = append(path.Chain, p.name(fn))
			}
			t.Paths = append(t.Paths, path)
			for _, f := range h.features {
				if f == AllFeatures {
					sel.selectAll(p.name(h.entry) + " is tagged " + Directive + AllFeatures)
					continue
				}
				acc := features[f]
				if acc == nil {
					acc = &featureAcc{tickets: map[string]bool{}, entries: map[string]bool{}}
					features[f] = acc
				}
				acc.entries[p.name(h.entry)] = true
				for _, tk := range path.Tickets {
					acc.tickets[tk] = true
				}
			}
		}
		sel.Traces = append(sel.Traces, t)
	}
	for f, acc := range features {
		sel.Features = append(sel.Features, f)
		sel.Details = append(sel.Details, Feature{Name: f, Tickets: sortedKeys(acc.tickets), EntryPoints: sortedKeys(acc.entries)})
	}
	sort.Strings(sel.Features)
	sort.Slice(sel.Details, func(i, j int) bool { return sel.Details[i].Name < sel.Details[j].Name })
	return nil
}

type featureAcc struct {
	tickets, entries map[string]bool
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// AnnotationError reports malformed annotations and tags missing from the features file.
type AnnotationError struct {
	Problems []Problem
}

func (e *AnnotationError) Error() string {
	lines := make([]string, len(e.Problems))
	for i, p := range e.Problems {
		lines[i] = p.String()
	}
	return "invalid annotations:\n  " + strings.Join(lines, "\n  ")
}
