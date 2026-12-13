package testscope

import (
	"fmt"
	"go/types"
	"sort"
	"strings"
)

// Problem is an annotation error found by [Lint] or [Select].
type Problem struct {
	Pos     string // file:line:col, relative to Options.Dir
	Message string
}

func (p Problem) String() string { return p.Pos + ": " + p.Message }

// LintReport is the result of [Lint].
type LintReport struct {
	EntryPoints int // exported methods checked in Options.EntryPkgs
	Problems    []Problem
}

// Lint reports directives that name unknown features, and exported methods
// in opts.EntryPkgs with no directive. Without this check, a new RPC or
// consumer that nobody annotated would never trigger its tests.
func Lint(opts Options) (*LintReport, error) {
	dir, err := opts.absDir()
	if err != nil {
		return nil, err
	}
	p, err := load(dir, opts.Patterns)
	if err != nil {
		return nil, err
	}
	known, err := opts.knownFeatures(dir)
	if err != nil {
		return nil, err
	}

	report := &LintReport{Problems: p.validate(known)}
	entryPkgs := map[string]bool{}
	for _, e := range opts.EntryPkgs {
		entryPkgs[strings.Trim(e, "/")] = true
	}
	for _, d := range p.funcs {
		if d.ast.Recv == nil || !d.ast.Name.IsExported() || !receiverExported(d) {
			continue
		}
		if !entryPkgs[strings.TrimPrefix(d.pkg.PkgPath, p.modPath+"/")] {
			continue
		}
		report.EntryPoints++
		if len(d.features) == 0 {
			report.Problems = append(report.Problems, Problem{
				Pos:     p.pos(d.ast.Pos()),
				Message: fmt.Sprintf("%s has no %s directive", p.name(d.fn), DirectivePrefix),
			})
		}
	}
	sortProblems(report.Problems)
	return report, nil
}

func receiverExported(d *decl) bool {
	t := d.fn.Signature.Recv().Type()
	if ptr, ok := t.(*types.Pointer); ok {
		t = ptr.Elem()
	}
	named, ok := t.(*types.Named)
	return ok && named.Obj().Exported()
}

func sortProblems(ps []Problem) {
	sort.Slice(ps, func(i, j int) bool { return ps[i].String() < ps[j].String() })
}
