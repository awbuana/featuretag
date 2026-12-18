package featuretag

import (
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

// Lint reports malformed annotations, tags missing from the configured features,
// and handlers (exported methods taking a context.Context first) in
// opts.EntryPkgs with no annotation. Without this
// check, a new RPC or consumer that nobody annotated would never trigger its
// tests. With opts.RequireTicket, those entry points must also name a Jira
// ticket.
func Lint(opts Options) (*LintReport, error) {
	dir, err := opts.absDir()
	if err != nil {
		return nil, err
	}
	meta, err := loadMeta(dir, opts.Patterns)
	if err != nil {
		return nil, err
	}
	known := opts.knownFeatures()
	scan, err := meta.scanModule(known, opts.EntryPkgs, opts.RequireTicket)
	if err != nil {
		return nil, err
	}
	return &LintReport{
		EntryPoints: scan.entryPoints,
		Problems:    scan.problems,
	}, nil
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

// MatchPkg reports whether rel, a package directory relative to the module,
// matches an entry_pkgs pattern.
func MatchPkg(pattern, rel string) bool { return matchPkg(pattern, rel) }

func sortProblems(ps []Problem) {
	sort.Slice(ps, func(i, j int) bool { return ps[i].String() < ps[j].String() })
}
