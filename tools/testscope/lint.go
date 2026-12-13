package main

import (
	"flag"
	"fmt"
	"go/types"
	"os"
	"sort"
	"strings"
)

// runLint fails when an entry point has no //ci:feature directive or a
// directive names an unknown feature. Without it, a new consumer or RPC that
// nobody annotated would silently never trigger its tests.
func runLint(args []string) error {
	fs := flag.NewFlagSet("lint", flag.ExitOnError)
	entry := fs.String("entry-pkgs", "grpc,worker", "module-relative packages whose exported methods are entry points")
	c := addCommon(fs)
	fs.Parse(args)

	_, dir, err := c.resolve()
	if err != nil {
		return err
	}
	p, err := load(dir, splitList(c.patterns))
	if err != nil {
		return err
	}
	known, err := c.knownFeatures(dir)
	if err != nil {
		return err
	}

	problems := p.validate(known)
	entryPkgs := map[string]bool{}
	for _, e := range splitList(*entry) {
		entryPkgs[e] = true
	}
	var checked int
	for _, d := range p.funcs {
		if d.ast.Recv == nil || !d.ast.Name.IsExported() || !receiverExported(d) {
			continue
		}
		if !entryPkgs[strings.TrimPrefix(d.pkg.PkgPath, p.modPath+"/")] {
			continue
		}
		checked++
		if len(d.features) == 0 {
			problems = append(problems, fmt.Sprintf("%s: %s has no //ci:feature directive",
				p.pos(d.ast.Pos()), p.name(d.fn)))
		}
	}
	sort.Strings(problems)
	for _, pr := range problems {
		fmt.Fprintln(os.Stderr, pr)
	}
	if len(problems) > 0 {
		return fmt.Errorf("%d annotation problem(s)", len(problems))
	}
	fmt.Fprintf(os.Stderr, "testscope: %d entry points annotated\n", checked)
	return nil
}

func receiverExported(d *decl) bool {
	t := d.fn.Signature.Recv().Type()
	if ptr, ok := t.(*types.Pointer); ok {
		t = ptr.Elem()
	}
	named, ok := t.(*types.Named)
	return ok && named.Obj().Exported()
}
