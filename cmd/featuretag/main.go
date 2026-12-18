// Command featuretag prints the features a change affects, and checks
// that every entry point carries a //featuretag: annotation.
//
//	go install github.com/awbuana/featuretag/cmd/featuretag@latest
//
//	featuretag select --dir ./backend --base origin/main --explain
//	featuretag select --dir ./backend --base origin/main --format json   # with Jira tickets
//	featuretag select --dir ./backend --base origin/main --format grep   # Playwright --grep pattern
//	featuretag select --dir ./backend --base origin/main --format markdown   # pull request comment
//	featuretag lint   --dir ./backend   # entry_pkgs from ./backend/.featuretag.yml
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/awbuana/featuretag"
)

func main() {
	if len(os.Args) < 2 {
		if isInteractiveTTY() {
			if err := runTUI(nil); err != nil {
				fmt.Fprintln(os.Stderr, "featuretag:", err)
				os.Exit(1)
			}
			return
		}
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "tui", "ui", "wizard":
		err = runTUI(os.Args[2:])
	case "init":
		err = runInit(os.Args[2:])
	case "annotate":
		err = runAnnotate(os.Args[2:])
	case "select":
		err = runSelect(os.Args[2:])
	case "lint":
		err = runLint(os.Args[2:])
	case "blast":
		err = runBlast(os.Args[2:])
	case "skill":
		err = runSkill(os.Args[2:])
	case "help", "-h", "--help":
		usage()
		return
	default:
		if len(os.Args[1]) > 0 && os.Args[1][0] == '-' && isInteractiveTTY() {
			err = runTUI(os.Args[1:])
			break
		}
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "featuretag:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `usage:
  featuretag [tui] [flags]
  featuretag init [--one-shot] [--apply] [flags]
  featuretag annotate [--service Name] [--one-shot] [--apply] [flags]
  featuretag blast [symbol|file|pkg] [--base ref] [--head ref | --worktree] [flags]
  featuretag select [--base ref] [--head ref | --worktree] [--explain] [flags]
  featuretag lint [--entry-pkgs grpc/...,worker] [flags]
  featuretag skill [install | show | stop-hook] [flags]

Settings come from flags, then <dir>/.featuretag.yml, then defaults.

select prints the features to test: a comma-separated list, "all", or an
empty line when the change reaches no feature. --format grep prints a Playwright
--grep pattern instead, and --format markdown a pull request comment. Run
"featuretag <cmd> -h" for flags.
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
// .featuretag.yml (or --config), then featuretag.DefaultOptions.
type optionFlags struct {
	fs     *flag.FlagSet
	config string
	o      featuretag.Options // flag values; only the ones set are applied
}

func newOptionFlags(fs *flag.FlagSet) *optionFlags {
	f := &optionFlags{fs: fs, o: featuretag.DefaultOptions()}
	fs.StringVar(&f.o.Dir, "dir", f.o.Dir, "Go module to analyze")
	fs.StringVar(&f.config, "config", "", "config file, relative to --dir (default "+featuretag.ConfigFile+" if present)")
	fs.Var((*listFlag)(&f.o.Patterns), "pkgs", "comma-separated package patterns to load")
	fs.Var((*listFlag)(&f.o.EntryPkgs), "entry-pkgs", "packages whose handlers must be annotated: grpc, grpc/..., internal/*/handler")
	fs.BoolVar(&f.o.RequireTicket, "require-ticket", f.o.RequireTicket, "lint: entry points in --entry-pkgs must name a Jira ticket")
	return f
}

// options parses args and resolves the final Options.
func (f *optionFlags) options(args []string) (featuretag.Options, error) {
	f.fs.Parse(reorderFlagsFirst(f.fs, args))
	o, err := featuretag.LoadOptions(f.o.Dir, f.config)
	if err != nil {
		return o, err
	}
	f.fs.Visit(func(fl *flag.Flag) {
		switch fl.Name {
		case "pkgs":
			o.Patterns = f.o.Patterns
		case "entry-pkgs":
			o.EntryPkgs = f.o.EntryPkgs
		case "require-ticket":
			o.RequireTicket = f.o.RequireTicket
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
	format := fs.String("format", "text", `output: "text" (comma-separated features or "all"), "json" (features with their entry points and Jira tickets), "grep" (a Playwright --grep pattern such as "@(?:billing|payment)(?![\w-])"; ".*" for all, empty for none) or "markdown" (a pull request comment)`)
	summary := fs.String("summary", "", `also append the "markdown" output to this file, e.g. "$GITHUB_STEP_SUMMARY"`)
	fs.StringVar(&f.o.Algo, "algo", f.o.Algo, "call graph: vta (precise) or cha (conservative)")
	fs.BoolVar(&f.o.FailOpen, "fail-open", f.o.FailOpen, `select "all" when a changed function reaches no annotated entry point`)
	fs.Var((*listFlag)(&f.o.AllOn), "all-on", "changed paths in --dir that select every feature (dir/ prefix, path or glob)")
	fs.Var((*listFlag)(&f.o.Ignore), "ignore", "changed paths in --dir to ignore (dir/ prefix, path or glob)")
	o, err := f.options(args)
	if err != nil {
		return err
	}

	var d *featuretag.Diff
	if *worktree {
		d, err = featuretag.GitWorktreeDiff(o.Dir, *base)
	} else {
		d, err = featuretag.GitDiff(o.Dir, *base, *head)
	}
	if err != nil {
		return err
	}
	sel, err := featuretag.Select(o, d)
	if err != nil {
		return err
	}
	if *explain {
		sel.Explain(os.Stderr)
	}
	if *summary != "" {
		if err := appendMarkdown(*summary, sel); err != nil {
			return err
		}
	}
	switch *format {
	case "text":
		fmt.Println(sel)
	case "json":
		return writeJSON(sel)
	case "grep":
		fmt.Println(sel.Grep())
	case "markdown":
		sel.Markdown(os.Stdout)
	default:
		return fmt.Errorf("unknown --format %q (want text, json, grep or markdown)", *format)
	}
	return nil
}

// appendMarkdown appends the Markdown summary of sel to path, creating it if
// needed, so several steps can share a file such as $GITHUB_STEP_SUMMARY.
func appendMarkdown(path string, sel *featuretag.Selection) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("--summary: %w", err)
	}
	sel.Markdown(f)
	if err := f.Close(); err != nil {
		return fmt.Errorf("--summary: %w", err)
	}
	return nil
}

// selectJSON is the --format json output.
type selectJSON struct {
	Selected   string               `json:"selected"` // as in text output: "all", "a,b" or ""
	Grep       string               `json:"grep"`     // as in grep output: a Playwright --grep pattern, ".*" or ""
	All        bool                 `json:"all"`
	AllReasons []string             `json:"all_reasons"`
	Features   []string             `json:"features"`
	Details    []featuretag.Feature `json:"details"`
}

func writeJSON(sel *featuretag.Selection) error {
	out := selectJSON{
		Selected:   sel.String(),
		Grep:       sel.Grep(),
		All:        sel.All,
		AllReasons: nonNil(sel.AllReasons),
		Features:   nonNil(sel.Features),
		Details:    sel.Details,
	}
	if out.Details == nil {
		out.Details = []featuretag.Feature{}
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// reorderFlagsFirst moves known flags before positional arguments so callers
// can write either "featuretag blast --format json DB.GetUser" or
// "featuretag blast DB.GetUser --format json".
func reorderFlagsFirst(fs *flag.FlagSet, args []string) []string {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i:]...)
			break
		}
		if len(a) > 1 && a[0] == '-' {
			flags = append(flags, a)
			if strings.Contains(a, "=") {
				continue
			}
			name := strings.TrimLeft(a, "-")
			fl := fs.Lookup(name)
			if fl == nil {
				continue
			}
			if bf, ok := fl.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
				continue
			}
			if i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
			continue
		}
		pos = append(pos, a)
	}
	return append(flags, pos...)
}

func runLint(args []string) error {
	fs := flag.NewFlagSet("lint", flag.ExitOnError)
	o, err := newOptionFlags(fs).options(args)
	if err != nil {
		return err
	}
	if len(o.EntryPkgs) == 0 {
		fmt.Fprintln(os.Stderr, "featuretag: no entry packages configured (entry_pkgs in "+featuretag.ConfigFile+" or --entry-pkgs); only checking tags")
	}

	report, err := featuretag.Lint(o)
	if err != nil {
		return err
	}
	for _, p := range report.Problems {
		fmt.Fprintln(os.Stderr, p)
	}
	if n := len(report.Problems); n > 0 {
		return fmt.Errorf("%d annotation problem(s)", n)
	}
	fmt.Fprintf(os.Stderr, "featuretag: %d entry points annotated\n", report.EntryPoints)
	return nil
}

// agentChoice resolves --agent: the flag if given, else the configured agent.
func agentChoice(flagValue, configured string) string {
	if flagValue == "auto" && configured != "" {
		return configured
	}
	return flagValue
}
