package featuretag

import (
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/tools/go/ssa"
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
	Func   string `json:"func"`   // the changed function, e.g. (*store/pg.DB).GetUser
	Reason string `json:"reason"` // e.g. "changed at store/pg/user.go:14"
	Paths  []Path `json:"paths"`  // one per annotated entry point it reaches
}

// Path is a call chain from an annotated entry point down to a changed function.
type Path struct {
	Features []string `json:"features"`
	Tickets  []string `json:"tickets,omitempty"` // Jira keys on the entry point's annotation
	Chain    []string `json:"chain"`             // entry point first, changed function last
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
	if opts.Algo != "vta" && opts.Algo != "cha" {
		return fmt.Errorf("unknown --algo %q (want vta or cha)", opts.Algo)
	}
	meta, err := loadMeta(dir, opts.Patterns)
	if err != nil {
		return err
	}
	known, err := opts.knownFeatures(dir)
	if err != nil {
		return err
	}
	scan, err := meta.scanModule(known, nil, false)
	if err != nil {
		return err
	}
	if len(scan.problems) > 0 {
		return &AnnotationError{Problems: scan.problems}
	}

	astSeeds, changedPkgs, unmapped, hasNonFunc, err := meta.inspectChangedFiles(d, goFiles)
	if err != nil {
		return err
	}
	if opts.FailOpen {
		for _, u := range unmapped {
			sel.selectAll(u)
		}
	}
	if len(changedPkgs) == 0 {
		return nil
	}

	// Fast paths that need neither go/types nor SSA nor VTA/CHA.
	if !hasNonFunc {
		if len(astSeeds) == 0 {
			return nil
		}
		if canResolveFromAST(astSeeds, scan) {
			applyASTSeeds(sel, opts, astSeeds)
			return nil
		}
	}

	// Determine the upper-bound active package set and initial load subset.
	active := computeActiveSet(meta, changedPkgs, opts.Algo)
	loaded := computeInitialLoad(meta, changedPkgs, active, opts.Algo)

	var p *program
	var seeds []seed
	for {
		p, err = loadSubset(meta, sortedKeys(loaded))
		if err != nil {
			return err
		}
		seeds, _ = p.seeds(d, goFiles)
		if len(seeds) == 0 || allSeedsAnnotated(p, seeds) {
			break
		}
		if opts.Algo != "vta" || len(loaded) >= len(active) {
			break
		}
		frontier := p.findEscapingPackages(seeds, loaded, active)
		if len(frontier) == 0 {
			break
		}
		added := false
		for pkg := range meta.revClosure(frontier) {
			if active[pkg] && !loaded[pkg] {
				loaded[pkg] = true
				added = true
			}
		}
		if !added {
			break
		}
	}

	// Free AST and TypesInfo before building the call graph.
	p.releaseSyntax()

	var rev map[*ssa.Function][]*ssa.Function
	if len(seeds) > 0 && !allSeedsAnnotated(p, seeds) {
		rev, err = p.buildReverseGraph(opts.Algo)
		if err != nil {
			return err
		}
	}

	features := map[string]*featureAcc{}
	for _, s := range seeds {
		t := Trace{Func: p.name(s.fn), Reason: s.reason}
		hits := p.walk(rev, s.fn)
		if len(hits) == 0 && opts.FailOpen && !isMain(s.fn) {
			sel.selectAll(t.Func + " reaches no annotated entry point")
		}
		for _, h := range hits {
			path := Path{Features: h.features, Tickets: p.ticketsOf(h.entry)}
			for _, fn := range h.chain {
				path.Chain = append(path.Chain, p.name(fn))
			}
			t.Paths = append(t.Paths, path)
			recordFeatureHits(sel, features, p.name(h.entry), h.features, path.Tickets)
		}
		sel.Traces = append(sel.Traces, t)
	}
	finalizeFeatures(sel, features)
	return nil
}

// canResolveFromAST reports whether every seed in astSeeds can be answered
// directly without type-checking, SSA, or a call graph:
//   - every seed already carries a //featuretag: directive (walk stops at depth 0),
//   - or every seed is in a package main that contains no directives at all
//     (nothing can import package main, and isMain exempts it from FailOpen),
//   - or no function in the entire module carries a //featuretag: directive.
func canResolveFromAST(seeds []astSeed, scan *scanResult) bool {
	if scan.totalTagged == 0 {
		return true
	}
	for _, s := range seeds {
		if len(s.features) > 0 {
			continue
		}
		if s.pkgName == "main" && !scan.annotatedPkgs[s.pkgPath] {
			continue
		}
		return false
	}
	return true
}

func applyASTSeeds(sel *Selection, opts Options, seeds []astSeed) {
	features := map[string]*featureAcc{}
	for _, s := range seeds {
		t := Trace{Func: s.funcName, Reason: s.reason}
		if len(s.features) > 0 {
			t.Paths = append(t.Paths, Path{
				Features: s.features,
				Tickets:  s.tickets,
				Chain:    []string{s.funcName},
			})
			recordFeatureHits(sel, features, s.funcName, s.features, s.tickets)
		} else if opts.FailOpen && s.pkgName != "main" {
			sel.selectAll(t.Func + " reaches no annotated entry point")
		}
		sel.Traces = append(sel.Traces, t)
	}
	finalizeFeatures(sel, features)
}

func allSeedsAnnotated(p *program, seeds []seed) bool {
	for _, s := range seeds {
		if len(p.featuresOf(s.fn)) == 0 {
			return false
		}
	}
	return true
}

func computeActiveSet(meta *moduleMeta, changedPkgs map[string]bool, algo string) map[string]bool {
	all := make(map[string]bool, len(meta.pkgs))
	hasMain := false
	for _, pm := range meta.pkgs {
		all[pm.pkgPath] = true
		if pm.name == "main" {
			hasMain = true
		}
	}
	if algo != "vta" {
		return all
	}
	rev := meta.revClosure(changedPkgs)
	if !hasMain {
		return all
	}
	return meta.depClosure(rev)
}

func computeInitialLoad(meta *moduleMeta, changedPkgs, active map[string]bool, algo string) map[string]bool {
	if algo != "vta" {
		return active
	}
	loaded := make(map[string]bool, len(changedPkgs)*4)
	for p := range meta.revClosure(changedPkgs) {
		if active[p] {
			loaded[p] = true
		}
	}
	// Predict domain interface packages imported directly by non-main packages
	// in RevDeps(changedPkgs) so common store->interface->service->grpc layouts
	// (including shared utility changes reaching multiple stores) finish in a
	// single packages.Load pass without pulling in mega-shared packages.
	const maxPredictedRevDeps = 32
	revChanged := meta.revClosure(changedPkgs)
	for c := range revChanged {
		pm := meta.byPath[c]
		if pm == nil || pm.name == "main" {
			continue
		}
		for _, imp := range pm.imports {
			impMeta := meta.byPath[imp]
			if impMeta == nil || !active[imp] || loaded[imp] {
				continue
			}
			if !pkgHasInterface(impMeta) {
				continue
			}
			rev := meta.revClosure(map[string]bool{imp: true})
			count := 0
			for r := range rev {
				if active[r] {
					count++
				}
			}
			if count <= maxPredictedRevDeps {
				for r := range rev {
					if active[r] {
						loaded[r] = true
					}
				}
			}
		}
	}
	return loaded
}

func recordFeatureHits(sel *Selection, features map[string]*featureAcc, entryName string, feats, tickets []string) {
	for _, f := range feats {
		if f == AllFeatures {
			sel.selectAll(entryName + " is tagged " + Directive + AllFeatures)
			continue
		}
		acc := features[f]
		if acc == nil {
			acc = &featureAcc{tickets: map[string]bool{}, entries: map[string]bool{}}
			features[f] = acc
		}
		acc.entries[entryName] = true
		for _, tk := range tickets {
			acc.tickets[tk] = true
		}
	}
}

func finalizeFeatures(sel *Selection, features map[string]*featureAcc) {
	for f, acc := range features {
		sel.Features = append(sel.Features, f)
		sel.Details = append(sel.Details, Feature{Name: f, Tickets: sortedKeys(acc.tickets), EntryPoints: sortedKeys(acc.entries)})
	}
	sort.Strings(sel.Features)
	sort.Slice(sel.Details, func(i, j int) bool { return sel.Details[i].Name < sel.Details[j].Name })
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
