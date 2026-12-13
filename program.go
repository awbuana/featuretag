package featuretag

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/tools/go/callgraph"
	"golang.org/x/tools/go/callgraph/cha"
	"golang.org/x/tools/go/callgraph/vta"
	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/ssa"
	"golang.org/x/tools/go/ssa/ssautil"
)

// program is the loaded module: its syntax, types, SSA form and an index of
// every top-level declaration by file and line.
type program struct {
	dir       string
	modPath   string
	fset      *token.FileSet
	pkgs      []*packages.Package
	ssa       *ssa.Program
	byFile    map[string][]*decl // real path -> declarations in source order
	funcs     map[*ssa.Function]*decl
	instances map[*ssa.Function][]*ssa.Function // generic function -> its instantiations
}

// decl is one top-level declaration: a function, or one type/var/const spec.
type decl struct {
	pkg        *packages.Package
	file       string
	start, end int // lines, doc comment included

	fn       *ssa.Function // function declarations
	ast      *ast.FuncDecl
	features []string
	tickets  []string
	featPos  token.Pos
	annoErrs []annoProblem

	objs []types.Object // type, var and const specs
}

func load(dir string, patterns []string) (*program, error) {
	fset := token.NewFileSet()
	cfg := &packages.Config{
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedCompiledGoFiles |
			packages.NeedImports | packages.NeedDeps | packages.NeedTypes |
			packages.NeedSyntax | packages.NeedTypesInfo | packages.NeedModule,
		Dir:  dir,
		Fset: fset,
	}
	pkgs, err := packages.Load(cfg, patterns...)
	if err != nil {
		return nil, err
	}
	if packages.PrintErrors(pkgs) > 0 {
		return nil, fmt.Errorf("packages failed to load")
	}
	if len(pkgs) == 0 {
		return nil, fmt.Errorf("no packages match %v in %s", patterns, dir)
	}
	prog, _ := ssautil.AllPackages(pkgs, ssa.InstantiateGenerics)
	prog.Build()

	p := &program{
		dir:    realPath(dir),
		fset:   fset,
		pkgs:   pkgs,
		ssa:    prog,
		byFile: map[string][]*decl{},
		funcs:  map[*ssa.Function]*decl{},
	}
	if m := pkgs[0].Module; m != nil {
		p.modPath = m.Path
	}
	for _, pkg := range pkgs {
		for _, f := range pkg.Syntax {
			p.index(pkg, f)
		}
	}
	return p, nil
}

func (p *program) index(pkg *packages.Package, f *ast.File) {
	file := realPath(p.fset.Position(f.Pos()).Filename)
	add := func(d *decl, doc *ast.CommentGroup, pos, end token.Pos) {
		if doc != nil {
			pos = doc.Pos()
		}
		d.pkg, d.file = pkg, file
		d.start, d.end = p.fset.Position(pos).Line, p.fset.Position(end).Line
		p.byFile[file] = append(p.byFile[file], d)
	}
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			obj, ok := pkg.TypesInfo.Defs[d.Name].(*types.Func)
			if !ok {
				continue
			}
			fn := p.ssa.FuncValue(obj)
			if fn == nil {
				continue
			}
			x := &decl{fn: fn, ast: d}
			a := parseAnnotation(d.Doc)
			x.features, x.tickets, x.featPos, x.annoErrs = a.tags, a.tickets, a.pos, a.problems
			add(x, d.Doc, d.Pos(), d.End())
			p.funcs[fn] = x
		case *ast.GenDecl:
			if d.Tok == token.IMPORT {
				continue
			}
			for _, spec := range d.Specs {
				x := &decl{}
				var doc *ast.CommentGroup
				switch s := spec.(type) {
				case *ast.TypeSpec:
					x.objs = append(x.objs, pkg.TypesInfo.Defs[s.Name])
					doc = s.Doc
				case *ast.ValueSpec:
					for _, n := range s.Names {
						x.objs = append(x.objs, pkg.TypesInfo.Defs[n])
					}
					doc = s.Doc
				}
				if d.Lparen.IsValid() {
					add(x, doc, spec.Pos(), spec.End())
				} else {
					add(x, d.Doc, d.Pos(), d.End())
				}
			}
		}
	}
}

// callGraph builds the call graph. VTA follows which concrete types flow into
// each interface value, so service -> store.UserStore -> (*pg.DB).GetUser
// resolves to the implementations actually wired in. CHA links an interface
// call to every implementation in the program: more edges, never fewer.
func (p *program) callGraph(algo string) (*callgraph.Graph, error) {
	var cg *callgraph.Graph
	switch algo {
	case "vta":
		cg = vta.CallGraph(ssautil.AllFunctions(p.ssa), cha.CallGraph(p.ssa))
	case "cha":
		cg = cha.CallGraph(p.ssa)
	default:
		return nil, fmt.Errorf("unknown --algo %q (want vta or cha)", algo)
	}
	cg.DeleteSyntheticNodes() // drop wrappers so paths go straight through them
	p.instances = map[*ssa.Function][]*ssa.Function{}
	for fn := range cg.Nodes {
		if fn != nil && fn.Origin() != nil {
			p.instances[fn.Origin()] = append(p.instances[fn.Origin()], fn)
		}
	}
	return cg, nil
}

// seed is a function the diff changed, directly or through a declaration it uses.
type seed struct {
	fn     *ssa.Function
	reason string
}

// seeds maps changed lines to the functions to start the walk from. A changed
// function is a seed; a changed type, var or const makes every function that
// references it (or, for a struct or interface, its fields or methods) a seed.
// Files the loaded packages do not contain come back in unmapped.
func (p *program) seeds(d *Diff, files []string) (seeds []seed, unmapped []string) {
	byFn := map[*ssa.Function]string{}
	addSeed := func(fn *ssa.Function, reason string) {
		if _, ok := byFn[fn]; !ok {
			byFn[fn] = reason
		}
	}
	changedObjs := map[types.Object]string{}

	for _, f := range files {
		decls, ok := p.byFile[f]
		if !ok {
			unmapped = append(unmapped, p.rel(f)+" is not in the loaded packages")
			continue
		}
		for _, r := range d.Lines[f] {
			for _, x := range decls {
				if x.start > r.End || x.end < r.Start {
					continue
				}
				where := fmt.Sprintf("%s:%d", p.rel(f), maxInt(x.start, r.Start))
				if x.fn != nil {
					addSeed(x.fn, "changed at "+where)
				}
				for _, o := range expand(x.objs) {
					changedObjs[o] = fmt.Sprintf("uses %s, changed at %s", o.Name(), where)
				}
			}
		}
	}

	if len(changedObjs) > 0 {
		for _, pkg := range p.pkgs {
			for id, obj := range pkg.TypesInfo.Uses {
				reason, ok := changedObjs[obj]
				if !ok {
					continue
				}
				pos := p.fset.Position(id.Pos())
				if d := p.enclosingFunc(realPath(pos.Filename), pos.Line); d != nil {
					addSeed(d.fn, reason)
				}
			}
		}
	}

	for fn, reason := range byFn {
		seeds = append(seeds, seed{fn, reason})
	}
	sort.Slice(seeds, func(i, j int) bool { return p.name(seeds[i].fn) < p.name(seeds[j].fn) })
	return seeds, unmapped
}

// expand adds the fields of a struct and the methods of an interface, so a
// change to either reaches the functions that use them.
func expand(objs []types.Object) []types.Object {
	var out []types.Object
	for _, o := range objs {
		if o == nil {
			continue
		}
		out = append(out, o)
		tn, ok := o.(*types.TypeName)
		if !ok {
			continue
		}
		switch u := tn.Type().Underlying().(type) {
		case *types.Struct:
			for i := 0; i < u.NumFields(); i++ {
				out = append(out, u.Field(i))
			}
		case *types.Interface:
			for i := 0; i < u.NumExplicitMethods(); i++ {
				out = append(out, u.ExplicitMethod(i))
			}
		}
	}
	return out
}

func (p *program) enclosingFunc(file string, line int) *decl {
	for _, d := range p.byFile[file] {
		if d.fn != nil && d.start <= line && line <= d.end {
			return d
		}
	}
	return nil
}

// hit is an annotated entry point a seed reaches, and the call chain from the
// entry point down to the seed.
type hit struct {
	entry    *ssa.Function
	features []string
	chain    []*ssa.Function
}

// walk searches breadth-first through callers of fn and stops at each
// function carrying featuretag, fn itself included.
func (p *program) walk(cg *callgraph.Graph, fn *ssa.Function) []hit {
	type item struct {
		fn   *ssa.Function
		next *item // one step closer to the seed
	}
	seen := map[*ssa.Function]bool{fn: true}
	queue := []*item{{fn: fn}}
	var hits []hit
	for len(queue) > 0 {
		it := queue[0]
		queue = queue[1:]
		if feats := p.featuresOf(it.fn); len(feats) > 0 {
			var chain []*ssa.Function
			for x := it; x != nil; x = x.next {
				chain = append(chain, x.fn)
			}
			hits = append(hits, hit{entry: it.fn, features: feats, chain: chain})
			continue
		}
		for _, caller := range p.callers(cg, it.fn) {
			if !seen[caller] {
				seen[caller] = true
				queue = append(queue, &item{fn: caller, next: it})
			}
		}
	}
	return hits
}

// callers returns who can call fn. A closure is attributed to the function
// that creates it rather than to whatever invokes it: the closure passed to
// withTx belongs to CreateUser, not to every other user of withTx.
func (p *program) callers(cg *callgraph.Graph, fn *ssa.Function) []*ssa.Function {
	if parent := fn.Parent(); parent != nil {
		return []*ssa.Function{parent}
	}
	nodes := []*callgraph.Node{cg.Nodes[fn]}
	for _, inst := range p.instances[fn] {
		nodes = append(nodes, cg.Nodes[inst])
	}
	var out []*ssa.Function
	for _, n := range nodes {
		if n == nil {
			continue
		}
		for _, e := range n.In {
			if e.Caller.Func != nil {
				out = append(out, e.Caller.Func)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].String() < out[j].String() })
	return out
}

func (p *program) featuresOf(fn *ssa.Function) []string {
	if d := p.declOf(fn); d != nil {
		return d.features
	}
	return nil
}

func (p *program) ticketsOf(fn *ssa.Function) []string {
	if d := p.declOf(fn); d != nil {
		return d.tickets
	}
	return nil
}

func (p *program) declOf(fn *ssa.Function) *decl {
	if o := fn.Origin(); o != nil {
		fn = o
	}
	return p.funcs[fn]
}

// validate reports malformed annotations, and tags missing from known when
// a features file is in use.
func (p *program) validate(known map[string]bool) []Problem {
	var problems []Problem
	for _, d := range p.funcs {
		for _, e := range d.annoErrs {
			problems = append(problems, Problem{Pos: p.pos(e.pos), Message: e.msg})
		}
		if known == nil {
			continue
		}
		for _, f := range d.features {
			if f != AllFeatures && !known[f] {
				problems = append(problems, Problem{
					Pos:     p.pos(d.featPos),
					Message: fmt.Sprintf("unknown feature %q on %s (add it to the features file)", f, p.name(d.fn)),
				})
			}
		}
	}
	sortProblems(problems)
	return problems
}

// pos prints a position relative to the analyzed directory.
func (p *program) pos(pos token.Pos) string {
	position := p.fset.Position(pos)
	position.Filename = p.rel(realPath(position.Filename))
	return position.String()
}

// relPkg returns a package path relative to the module path, "." for the
// module's root package.
func (p *program) relPkg(pkgPath string) string {
	if pkgPath == p.modPath {
		return "."
	}
	return strings.TrimPrefix(pkgPath, p.modPath+"/")
}

// rel returns an absolute path relative to the analyzed directory.
func (p *program) rel(abs string) string {
	if r, err := filepath.Rel(p.dir, abs); err == nil {
		return filepath.ToSlash(r)
	}
	return abs
}

// name prints fn without the module path: (*store/pg.DB).GetUser.
func (p *program) name(fn *ssa.Function) string {
	s := fn.RelString(nil)
	if p.modPath != "" {
		s = strings.ReplaceAll(s, p.modPath+"/", "")
	}
	return s
}

func realPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// isMain reports whether fn belongs to package main, whose wiring no feature
// test exercises on its own.
func isMain(fn *ssa.Function) bool {
	return fn.Pkg != nil && fn.Pkg.Pkg.Name() == "main"
}
