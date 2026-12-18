package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/awbuana/featuretag"
)

func runBlast(args []string) error {
	fs := flag.NewFlagSet("blast", flag.ExitOnError)
	f := newOptionFlags(fs)
	base := fs.String("base", "origin/main", "git ref to compare against when no symbol/file target is given")
	head := fs.String("head", "HEAD", "git ref holding the change")
	worktree := fs.Bool("worktree", false, "compare --base with the working tree instead of --head")
	format := fs.String("format", "text", `output: "text" (human-readable blast radius) or "json"`)
	openTUI := fs.Bool("tui", false, "open interactive blast-radius explorer in the TUI")
	fs.StringVar(&f.o.Algo, "algo", f.o.Algo, "call graph: vta (precise) or cha (conservative)")
	fs.BoolVar(&f.o.FailOpen, "fail-open", f.o.FailOpen, `select "all" when a changed function reaches no annotated entry point`)
	fs.Var((*listFlag)(&f.o.AllOn), "all-on", "changed paths in --dir that select every feature (dir/ prefix, path or glob)")
	fs.Var((*listFlag)(&f.o.Ignore), "ignore", "changed paths in --dir to ignore (dir/ prefix, path or glob)")

	o, err := f.options(args)
	if err != nil {
		return err
	}

	target := ""
	if fs.NArg() > 0 {
		target = fs.Arg(0)
	}
	if *openTUI {
		return launchBlastTUI(o, target, *base, *head, *worktree)
	}

	var rep *featuretag.BlastReport
	if target != "" {
		rep, err = featuretag.BlastTarget(o, target)
	} else {
		var d *featuretag.Diff
		if *worktree {
			d, err = featuretag.GitWorktreeDiff(o.Dir, *base)
		} else {
			d, err = featuretag.GitDiff(o.Dir, *base, *head)
		}
		if err != nil {
			return err
		}
		rep, err = featuretag.BlastDiff(o, d)
	}
	if err != nil {
		return err
	}

	switch *format {
	case "text":
		rep.Explain(os.Stdout)
		return nil
	case "json":
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	default:
		return fmt.Errorf("unknown --format %q (want text or json)", *format)
	}
}
