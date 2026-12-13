// Command testscope prints the feature test suites a change needs, and checks
// that every entry point carries a //ci:feature directive.
//
//	go install github.com/awbuana/testscope/cmd/testscope@latest
//
//	testscope select --dir ./backend --base origin/main --explain
//	testscope lint   --dir ./backend --entry-pkgs grpc,worker
package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/awbuana/testscope"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "select":
		err = runSelect(os.Args[2:])
	case "lint":
		err = runLint(os.Args[2:])
	case "help", "-h", "--help":
		usage()
		return
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "testscope:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `usage:
  testscope select [--base ref] [--head ref | --worktree] [--explain] [flags]
  testscope lint [--entry-pkgs grpc,worker] [flags]

select prints the features to test: a comma-separated list, "all", or an
empty line when the change reaches no feature. Run "testscope <cmd> -h" for flags.
`)
}

// listFlag is a comma-separated list flag.
type listFlag []string

func (l *listFlag) String() string { return strings.Join(*l, ",") }

func (l *listFlag) Set(s string) error {
	*l = nil
	for _, f := range strings.Split(s, ",") {
		if f = strings.TrimSpace(f); f != "" {
			*l = append(*l, f)
		}
	}
	return nil
}

func commonFlags(fs *flag.FlagSet, o *testscope.Options) {
	fs.StringVar(&o.Dir, "dir", o.Dir, "Go module to analyze")
	fs.Var((*listFlag)(&o.Patterns), "pkgs", "comma-separated package patterns to load")
	fs.StringVar(&o.FeaturesFile, "features", o.FeaturesFile, "file in --dir listing known feature tags (missing file skips the check)")
}

func runSelect(args []string) error {
	o := testscope.DefaultOptions()
	fs := flag.NewFlagSet("select", flag.ExitOnError)
	commonFlags(fs, &o)
	base := fs.String("base", "origin/main", "git ref to compare against; the merge base with --head is used")
	head := fs.String("head", "HEAD", "git ref holding the change")
	worktree := fs.Bool("worktree", false, "compare --base with the working tree instead of --head")
	explain := fs.Bool("explain", false, "print why each feature was selected, to stderr")
	fs.StringVar(&o.Algo, "algo", o.Algo, "call graph: vta (precise) or cha (conservative)")
	fs.BoolVar(&o.FailOpen, "fail-open", o.FailOpen, `select "all" when a changed function reaches no annotated entry point`)
	fs.Var((*listFlag)(&o.AllOn), "all-on", "changed paths in --dir that select every feature (dir/ prefix, path or glob)")
	fs.Var((*listFlag)(&o.Ignore), "ignore", "changed paths in --dir to ignore (dir/ prefix, path or glob)")
	fs.Parse(args)

	var d *testscope.Diff
	var err error
	if *worktree {
		d, err = testscope.GitWorktreeDiff(o.Dir, *base)
	} else {
		d, err = testscope.GitDiff(o.Dir, *base, *head)
	}
	if err != nil {
		return err
	}
	sel, err := testscope.Select(o, d)
	if err != nil {
		return err
	}
	if *explain {
		sel.Explain(os.Stderr)
	}
	fmt.Println(sel)
	return nil
}

func runLint(args []string) error {
	o := testscope.DefaultOptions()
	fs := flag.NewFlagSet("lint", flag.ExitOnError)
	commonFlags(fs, &o)
	fs.Var((*listFlag)(&o.EntryPkgs), "entry-pkgs", "packages, relative to the module path, whose exported methods must be annotated")
	fs.Parse(args)

	report, err := testscope.Lint(o)
	if err != nil {
		return err
	}
	for _, p := range report.Problems {
		fmt.Fprintln(os.Stderr, p)
	}
	if n := len(report.Problems); n > 0 {
		return fmt.Errorf("%d annotation problem(s)", n)
	}
	fmt.Fprintf(os.Stderr, "testscope: %d entry points annotated\n", report.EntryPoints)
	return nil
}
