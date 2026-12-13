package featuretag

import (
	"fmt"
	"go/types"
	"path"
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

// Lint reports malformed annotations, tags missing from the features file,
// and exported methods in opts.EntryPkgs with no annotation. Without this
// check, a new RPC or consumer that nobody annotated would never trigger its
// tests. With opts.RequireTicket, those entry points must also name a Jira
// ticket.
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
	for _, d := range p.funcs {
		if d.ast.Recv == nil || !d.ast.Name.IsExported() || !receiverExported(d) {
			continue
		}
		if !matchAnyPkg(opts.EntryPkgs, p.relPkg(d.pkg.PkgPath)) {
			continue
		}
		report.EntryPoints++
		switch {
		case len(d.features) == 0:
			report.Problems = append(report.Problems, Problem{
				Pos:     p.pos(d.ast.Pos()),
				Message: fmt.Sprintf("%s has no %s annotation", p.name(d.fn), Directive),
			})
		case opts.RequireTicket && len(d.tickets) == 0:
			report.Problems = append(report.Problems, Problem{
				Pos: p.pos(d.featPos),
				Message: fmt.Sprintf("%s has no Jira ticket: add one after the tags, e.g. %s%s // PAY-123",
					p.name(d.fn), Directive, strings.Join(d.features, ",")),
			})
		}
	}
	sortProblems(report.Problems)
	return report, nil
}

// matchPkg reports whether rel, a package path relative to the module ("."
// for the module root), matches pattern:
//
//	grpc                 exactly grpc
//	grpc/...             grpc and every package below it
//	internal/*/handler   a glob, matched per path segment
//	internal/*/...       globs combine with /...
//	...                  every package
func matchPkg(pattern, rel string) bool {
	pattern = strings.Trim(pattern, "/")
	if pattern == "..." {
		return true
	}
	if prefix, ok := strings.CutSuffix(pattern, "/..."); ok {
		n := strings.Count(prefix, "/") + 1
		segs := strings.Split(rel, "/")
		if len(segs) < n {
			return false
		}
		ok, _ := path.Match(prefix, strings.Join(segs[:n], "/"))
		return ok
	}
	ok, _ := path.Match(pattern, rel)
	return ok
}

func matchAnyPkg(patterns []string, rel string) bool {
	for _, p := range patterns {
		if matchPkg(p, rel) {
			return true
		}
	}
	return false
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
