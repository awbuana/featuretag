// Command testscope prints the feature test suites a change needs, and checks
// that every entry point carries a //ci:feature directive.
//
//	go install github.com/awbuana/testscope/cmd/testscope@latest
//
//	testscope select --dir ./backend --base origin/main --explain
//	testscope lint   --dir ./backend   # entry_pkgs from ./backend/.testscope.yml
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
  testscope lint [--entry-pkgs grpc/...,worker] [flags]

Settings come from flags, then <dir>/.testscope.yml, then defaults.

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

// optionFlags binds the Options fields to flags. Settings come from, in
// order of precedence: flags given on the command line, the module's
// .testscope.yml (or --config), then testscope.DefaultOptions.
type optionFlags struct {
	fs     *flag.FlagSet
	config string
	o      testscope.Options // flag values; only the ones set are applied
}

func newOptionFlags(fs *flag.FlagSet) *optionFlags {
	f := &optionFlags{fs: fs, o: testscope.DefaultOptions()}
	fs.StringVar(&f.o.Dir, "dir", f.o.Dir, "Go module to analyze")
	fs.StringVar(&f.config, "config", "", "config file, relative to --dir (default "+testscope.ConfigFile+" if present)")
	fs.Var((*listFlag)(&f.o.Patterns), "pkgs", "comma-separated package patterns to load")
	fs.StringVar(&f.o.FeaturesFile, "features", f.o.FeaturesFile, "file in --dir listing the allowed feature tags (default: allow any tag)")
	fs.Var((*listFlag)(&f.o.EntryPkgs), "entry-pkgs", "packages whose exported methods must be annotated: grpc, grpc/..., internal/*/handler")
	return f
}

// options parses args and resolves the final Options.
func (f *optionFlags) options(args []string) (testscope.Options, error) {
	f.fs.Parse(args)
	o, err := testscope.LoadOptions(f.o.Dir, f.config)
	if err != nil {
		return o, err
	}
	f.fs.Visit(func(fl *flag.Flag) {
		switch fl.Name {
		case "pkgs":
			o.Patterns = f.o.Patterns
		case "features":
			o.FeaturesFile = f.o.FeaturesFile
		case "entry-pkgs":
			o.EntryPkgs = f.o.EntryPkgs
		case "algo":
			o.Algo = f.o.Algo
		case "fail-open":
			o.FailOpen = f.o.FailOpen
		case "all-on":
			o.AllOn = f.o.AllOn
		case "ignore":
			o.Ignore = f.o.Ignore
		}
	})
	return o, nil
}

func runSelect(args []string) error {
	fs := flag.NewFlagSet("select", flag.ExitOnError)
	f := newOptionFlags(fs)
	base := fs.String("base", "origin/main", "git ref to compare against; the merge base with --head is used")
	head := fs.String("head", "HEAD", "git ref holding the change")
	worktree := fs.Bool("worktree", false, "compare --base with the working tree instead of --head")
	explain := fs.Bool("explain", false, "print why each feature was selected, to stderr")
	fs.StringVar(&f.o.Algo, "algo", f.o.Algo, "call graph: vta (precise) or cha (conservative)")
	fs.BoolVar(&f.o.FailOpen, "fail-open", f.o.FailOpen, `select "all" when a changed function reaches no annotated entry point`)
	fs.Var((*listFlag)(&f.o.AllOn), "all-on", "changed paths in --dir that select every feature (dir/ prefix, path or glob)")
	fs.Var((*listFlag)(&f.o.Ignore), "ignore", "changed paths in --dir to ignore (dir/ prefix, path or glob)")
	o, err := f.options(args)
	if err != nil {
		return err
	}

	var d *testscope.Diff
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
	fs := flag.NewFlagSet("lint", flag.ExitOnError)
	o, err := newOptionFlags(fs).options(args)
	if err != nil {
		return err
	}
	if len(o.EntryPkgs) == 0 {
		fmt.Fprintln(os.Stderr, "testscope: no entry packages configured (entry_pkgs in "+testscope.ConfigFile+" or --entry-pkgs); only checking tags")
	}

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
