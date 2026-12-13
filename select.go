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
	Chain    []string // entry point first, changed function last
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
			fmt.Fprintf(w, "    [%s] %s\n", strings.Join(p.Features, ","), strings.Join(p.Chain, " → "))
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
	features := map[string]bool{}
	for _, s := range seeds {
		t := Trace{Func: p.name(s.fn), Reason: s.reason}
		hits := p.walk(cg, s.fn)
		if len(hits) == 0 && opts.FailOpen && !isMain(s.fn) {
			sel.selectAll(t.Func + " reaches no annotated entry point")
		}
		for _, h := range hits {
			path := Path{Features: h.features}
			for _, fn := range h.chain {
				path.Chain = append(path.Chain, p.name(fn))
			}
			t.Paths = append(t.Paths, path)
			for _, f := range h.features {
				if f == AllFeatures {
					sel.selectAll(p.name(h.entry) + " is tagged " + Directive + AllFeatures)
				} else {
					features[f] = true
				}
			}
		}
		sel.Traces = append(sel.Traces, t)
	}
	for f := range features {
		sel.Features = append(sel.Features, f)
	}
	sort.Strings(sel.Features)
	return nil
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
