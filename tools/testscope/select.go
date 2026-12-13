package main

import (
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
)

func runSelect(args []string) error {
	fs := flag.NewFlagSet("select", flag.ExitOnError)
	base := fs.String("base", "origin/main", "git ref to compare against; the merge base with --head is used")
	head := fs.String("head", "HEAD", "git ref holding the change")
	worktree := fs.Bool("worktree", false, "compare --base with the working tree instead of --head")
	explain := fs.Bool("explain", false, "print why each feature was selected, to stderr")
	algo := fs.String("algo", "vta", "call graph: vta (precise) or cha (conservative)")
	failOpen := fs.Bool("fail-open", true, `select "all" when a changed function reaches no annotated entry point`)
	allOn := fs.String("all-on", "go.mod,go.sum,store/pg/migrations/,*.proto", "changed paths that select all features (dir/ prefix or glob)")
	ignore := fs.String("ignore", "tools/,e2e/,.github/,*.md", "changed paths to ignore (dir/ prefix or glob)")
	c := addCommon(fs)
	fs.Parse(args)

	repo, dir, err := c.resolve()
	if err != nil {
		return err
	}
	changes, err := gitChanges(repo, *base, *head, *worktree)
	if err != nil {
		return err
	}

	sel := &selection{features: map[string]bool{}}
	var goFiles []string
	for _, f := range changes.files {
		switch {
		case matchAny(splitList(*ignore), f):
		case matchAny(splitList(*allOn), f):
			sel.selectAll(f + " matches --all-on")
		case strings.HasSuffix(f, "_test.go"):
		case strings.HasSuffix(f, ".go"):
			goFiles = append(goFiles, f)
		}
	}

	if len(goFiles) > 0 && !sel.all {
		if err := analyze(sel, c, repo, dir, changes, goFiles, *algo, *failOpen); err != nil {
			return err
		}
	}

	if *explain {
		sel.explain(os.Stderr)
	}
	fmt.Println(sel.String())
	return nil
}

func analyze(sel *selection, c *common, repo, dir string, changes *changeSet, goFiles []string, algo string, failOpen bool) error {
	p, err := load(dir, splitList(c.patterns))
	if err != nil {
		return err
	}
	known, err := c.knownFeatures(dir)
	if err != nil {
		return err
	}
	if problems := p.validate(known); len(problems) > 0 {
		return fmt.Errorf("invalid annotations:\n  %s", strings.Join(problems, "\n  "))
	}
	cg, err := p.callGraph(algo)
	if err != nil {
		return err
	}

	seeds, unmapped := p.seeds(repo, changes, goFiles)
	for _, u := range unmapped {
		if failOpen {
			sel.selectAll(u)
		}
	}
	for _, s := range seeds {
		t := trace{fn: p.name(s.fn), reason: s.reason}
		hits := p.walk(cg, s.fn)
		if len(hits) == 0 && failOpen && !isMain(p, s) {
			sel.selectAll(t.fn + " reaches no //ci:feature entry point")
		}
		for _, h := range hits {
			var chain []string
			for _, fn := range h.chain {
				chain = append(chain, p.name(fn))
			}
			t.paths = append(t.paths, fmt.Sprintf("[%s] %s", strings.Join(h.features, ","), strings.Join(chain, " → ")))
			for _, f := range h.features {
				if f == allFeatures {
					sel.selectAll(p.name(h.entry) + " is tagged //ci:feature all")
				}
				sel.features[f] = true
			}
		}
		sel.traces = append(sel.traces, t)
	}
	return nil
}

// isMain reports whether the seed only feeds package main's wiring, which no
// feature test exercises on its own.
func isMain(p *program, s seed) bool {
	return s.fn.Pkg != nil && s.fn.Pkg.Pkg.Name() == "main"
}

type selection struct {
	all       bool
	allReason []string
	features  map[string]bool
	traces    []trace
}

type trace struct {
	fn, reason string
	paths      []string
}

func (s *selection) selectAll(reason string) {
	s.all = true
	s.allReason = append(s.allReason, reason)
}

func (s *selection) String() string {
	if s.all {
		return allFeatures
	}
	var out []string
	for f := range s.features {
		out = append(out, f)
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}

func (s *selection) explain(w *os.File) {
	for _, t := range s.traces {
		fmt.Fprintf(w, "%s (%s)\n", t.fn, t.reason)
		if len(t.paths) == 0 {
			fmt.Fprintln(w, "    no annotated entry point reaches it")
		}
		for _, p := range t.paths {
			fmt.Fprintln(w, "    "+p)
		}
	}
	for _, r := range s.allReason {
		fmt.Fprintln(w, "all features: "+r)
	}
	sel := s.String()
	if sel == "" {
		sel = "(none)"
	}
	fmt.Fprintln(w, "selected: "+sel)
}
