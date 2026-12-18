package featuretag

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/tools/go/callgraph/vta"
	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/ssa"
	"golang.org/x/tools/go/types/typeutil"
)

// program is the loaded subset of the module: its SSA form and an index of
// declarations needed to map changed lines to functions and walk callers.
type program struct {
	dir          string
	modPath      string
	fset         *token.FileSet
	rc           *realPathCache
	pkgs         []*packages.Package
	ssa          *ssa.Program
	modSSAPkgs   []*ssa.Package
	modPkgSet    map[*types.Package]bool
	modFns       map[*ssa.Function]bool
	runtimeTypes []types.Type
	byFile       map[string][]*decl // real path -> declarations in source order
	funcs        map[*ssa.Function]*decl
	instances    map[*ssa.Function][]*ssa.Function // generic function -> its instantiations
	extCallers   map[*ssa.Function][]*ssa.Function // module callback passed to external call -> caller
}

// decl is one top-level declaration: a function, or one type/var/const spec.
type decl struct {
	file       string
	start, end int // lines, doc comment included

	fn       *ssa.Function // function declarations
	features []string
	tickets  []string

	objs []types.Object // type, var and const specs
}

// loadSubset loads ONLY the requested module packages from source (LoadSyntax,
// WITHOUT NeedDeps) and builds SSA ONLY for those packages. Standard library,
// third-party dependencies, and pruned module packages are loaded purely from
// compiled export data as bodyless stubs, avoiding both their memory/CPU cost
// and SSA builder panics on newer stdlib syntax (such as internal/poll on Linux).
func loadSubset(meta *moduleMeta, pkgPaths []string) (*program, error) {
	fset := token.NewFileSet()
	cfg := &packages.Config{
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedCompiledGoFiles |
			packages.NeedImports | packages.NeedTypes | packages.NeedSyntax |
			packages.NeedTypesInfo | packages.NeedModule,
		Dir:  meta.dir,
		Fset: fset,
	}
	pkgs, err := packages.Load(cfg, pkgPaths...)
	if err != nil {
		return nil, err
	}
	if packages.PrintErrors(pkgs) > 0 {
		return nil, fmt.Errorf("packages failed to load")
	}
	if len(pkgs) == 0 {
		return nil, fmt.Errorf("no packages match %v in %s", pkgPaths, meta.dir)
	}

	prog := ssa.NewProgram(fset, ssa.InstantiateGenerics)
	modPkgSet := make(map[*types.Package]bool, len(pkgs))
	modSSAPkgs := make([]*ssa.Package, 0, len(pkgs))
	for _, pkg := range pkgs {
		if pkg.Types == nil || pkg.IllTyped {
			continue
		}
		if modPkgSet[pkg.Types] {
			continue
		}
		modPkgSet[pkg.Types] = true
		sp := prog.CreatePackage(pkg.Types, pkg.Syntax, pkg.TypesInfo, true)
		modSSAPkgs = append(modSSAPkgs, sp)
	}

	// Create bodyless signature stubs for all transitive dependencies imported
	// by the loaded module packages so prog.Build can resolve external symbols
	// without ever parsing or building SSA for stdlib/3rd-party bodies.
	created := make(map[*types.Package]bool, len(modPkgSet)*4)
	for tp := range modPkgSet {
		created[tp] = true
	}
	var createDeps func(imps []*types.Package)
	createDeps = func(imps []*types.Package) {
		for _, dep := range imps {
			if created[dep] {
				continue
			}
			created[dep] = true
			prog.CreatePackage(dep, nil, nil, true)
			createDeps(dep.Imports())
		}
	}
	for _, pkg := range pkgs {
		if pkg.Types != nil {
			createDeps(pkg.Types.Imports())
		}
	}

	prog.Build()

	p := &program{
		dir:        meta.dir,
		modPath:    meta.modPath,
		fset:       fset,
		rc:         meta.rc,
		pkgs:       pkgs,
		ssa:        prog,
		modSSAPkgs: modSSAPkgs,
		modPkgSet:  modPkgSet,
		byFile:     make(map[string][]*decl, len(pkgs)*4),
		funcs:      make(map[*ssa.Function]*decl, len(pkgs)*8),
	}
	for _, pkg := range pkgs {
		for _, f := range pkg.Syntax {
			p.index(pkg, f)
		}
	}
	p.runtimeTypes = prog.RuntimeTypes()
	p.modFns = collectModuleFunctions(prog, modSSAPkgs, p.runtimeTypes)
	return p, nil
}

// collectModuleFunctions returns all SSA functions with bodies belonging to
// the loaded module packages (including closures, generic instantiations, and
// synthetic wrappers), excluding bodyless stdlib/3rd-party stubs.
func collectModuleFunctions(prog *ssa.Program, modPkgs []*ssa.Package, runtimeTypes []types.Type) map[*ssa.Function]bool {
	seen := make(map[*ssa.Function]bool, len(modPkgs)*16)

	var visit func(fn *ssa.Function)
	visit = func(fn *ssa.Function) {
		if fn == nil || seen[fn] || len(fn.Blocks) == 0 {
			return
		}
		seen[fn] = true
		var buf [10]*ssa.Value
		for _, b := range fn.Blocks {
			for _, instr := range b.Instrs {
				for _, op := range instr.Operands(buf[:0]) {
					if opFn, ok := (*op).(*ssa.Function); ok {
						visit(opFn)
					}
				}
			}
		}
	}

	methodsOf := func(T types.Type) {
		if types.IsInterface(T) {
			return
		}
		mset := prog.MethodSets.MethodSet(T)
		for sel := range mset.Methods() {
			if sel.Obj().(*types.Func).Signature().TypeParams() == nil {
				visit(prog.MethodValue(sel))
			}
		}
	}

	for _, sp := range modPkgs {
		for _, mem := range sp.Members {
			switch mem := mem.(type) {
			case *ssa.Function:
				visit(mem)
			case *ssa.Type:
				if !types.IsInterface(mem.Type()) {
					if named, ok := mem.Type().(*types.Named); ok && named.TypeParams() == nil {
						methodsOf(named)
						methodsOf(types.NewPointer(named))
					}
				}
			}
		}
	}
	for _, T := range runtimeTypes {
		methodsOf(T)
	}
	return seen
}

func (p *program) index(pkg *packages.Package, f *ast.File) {
	file := p.rc.file(p.fset.Position(f.Pos()).Filename)
	add := func(d *decl, doc *ast.CommentGroup, pos, end token.Pos) {
		if doc != nil {
			pos = doc.Pos()
		}
		d.file = file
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
			x := &decl{fn: fn}
			a := parseAnnotation(d.Doc)
			x.features, x.tickets = a.tags, a.tickets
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

// releaseSyntax drops AST and TypesInfo references once SSA is built and seeds
// are computed, so Go's GC can reclaim them before VTA/CHA runs.
func (p *program) releaseSyntax() {
	for _, pkg := range p.pkgs {
		pkg.Syntax = nil
		pkg.TypesInfo = nil
	}
	p.pkgs = nil
	p.byFile = nil
	p.runtimeTypes = nil
}

// collectExtCallbacks records reverse edges for module functions and bound
// method wrappers passed as arguments to external (bodyless) functions such as
// errgroup.Group.Go(s.helper) or http.HandleFunc("/x", s.Pay). Anonymous
// closures already map directly to fn.Parent() in walk().
func (p *program) collectExtCallbacks() {
	p.extCallers = map[*ssa.Function][]*ssa.Function{}
	for caller := range p.modFns {
		for _, b := range caller.Blocks {
			for _, instr := range b.Instrs {
				site, ok := instr.(ssa.CallInstruction)
				if !ok {
					continue
				}
				cc := site.Common()
				callee := cc.StaticCallee()
				if callee == nil || len(callee.Blocks) > 0 {
					continue
				}
				for _, arg := range cc.Args {
					if cb := unwrapCallbackFunc(arg); cb != nil && len(cb.Blocks) > 0 && cb.Parent() == nil {
						p.extCallers[cb] = append(p.extCallers[cb], caller)
					}
				}
			}
		}
	}
}

func unwrapCallbackFunc(v ssa.Value) *ssa.Function {
	for {
		switch x := v.(type) {
		case *ssa.Function:
			return x
		case *ssa.MakeClosure:
			fn, _ := x.Fn.(*ssa.Function)
			return fn
		case *ssa.ChangeType:
			v = x.X
		case *ssa.Convert:
			v = x.X
		case *ssa.MakeInterface:
			v = x.X
		default:
			return nil
		}
	}
}

// buildReverseGraph computes the deduplicated reverse call graph (callee ->
// callers) using either VTA (with nil initial graph so VTA uses its internal
// lazy CHA instead of materializing a full CHA graph) or lean reverse CHA.
// Synthetic wrapper nodes are NOT eagerly expanded across the whole graph;
// walk() skips them lazily on the tiny subset of nodes it visits.
func (p *program) buildReverseGraph(algo string) (map[*ssa.Function][]*ssa.Function, error) {
	p.collectExtCallbacks()
	p.instances = map[*ssa.Function][]*ssa.Function{}
	for fn := range p.modFns {
		if fn.Origin() != nil {
			p.instances[fn.Origin()] = append(p.instances[fn.Origin()], fn)
		}
	}

	switch algo {
	case "vta":
		cg := vta.CallGraph(p.modFns, nil)
		rev := make(map[*ssa.Function][]*ssa.Function, len(cg.Nodes))
		for fn, node := range cg.Nodes {
			if fn == nil {
				continue
			}
			if fn.Origin() != nil && !p.modFns[fn] {
				p.instances[fn.Origin()] = append(p.instances[fn.Origin()], fn)
			}
			if len(node.In) == 0 {
				continue
			}
			seen := make(map[*ssa.Function]bool, len(node.In))
			callers := make([]*ssa.Function, 0, len(node.In))
			for _, e := range node.In {
				if e.Caller.Func != nil && !seen[e.Caller.Func] {
					seen[e.Caller.Func] = true
					callers = append(callers, e.Caller.Func)
				}
			}
			if len(callers) > 0 {
				rev[fn] = callers
			}
		}
		return rev, nil

	case "cha":
		return p.buildReverseCHA(), nil

	default:
		return nil, fmt.Errorf("unknown --algo %q (want vta or cha)", algo)
	}
}

// buildReverseCHA builds a deduplicated reverse call graph directly over
// p.modFns without materializing millions of callgraph.Edge structs.
func (p *program) buildReverseCHA() map[*ssa.Function][]*ssa.Function {
	var funcsBySig typeutil.Map // *types.Signature -> []*ssa.Function
	methodsByID := make(map[string][]*ssa.Function)

	for f := range p.modFns {
		if f.Signature.Recv() == nil {
			if f.Name() == "init" && f.Synthetic == "package initializer" {
				continue
			}
			fns, _ := funcsBySig.At(f.Signature).([]*ssa.Function)
			funcsBySig.Set(f.Signature, append(fns, f))
		} else if obj := f.Object(); obj != nil {
			id := obj.(*types.Func).Id()
			methodsByID[id] = append(methodsByID[id], f)
		}
	}

	type imethod struct {
		I  *types.Interface
		id string
	}
	methodsMemo := make(map[imethod][]*ssa.Function)
	lookupMethods := func(I *types.Interface, m *types.Func) []*ssa.Function {
		key := imethod{I, m.Id()}
		if ms, ok := methodsMemo[key]; ok {
			return ms
		}
		var ms []*ssa.Function
		for _, f := range methodsByID[key.id] {
			if types.Implements(f.Signature.Recv().Type(), I) {
				ms = append(ms, f)
			}
		}
		methodsMemo[key] = ms
		return ms
	}

	rev := make(map[*ssa.Function][]*ssa.Function, len(p.modFns))
	for caller := range p.modFns {
		seenCallee := make(map[*ssa.Function]bool)
		addEdge := func(callee *ssa.Function) {
			if callee == nil || !p.modFns[callee] || seenCallee[callee] {
				return
			}
			seenCallee[callee] = true
			rev[callee] = append(rev[callee], caller)
		}
		for _, b := range caller.Blocks {
			for _, instr := range b.Instrs {
				site, ok := instr.(ssa.CallInstruction)
				if !ok {
					continue
				}
				cc := site.Common()
				if cc.IsInvoke() {
					iface := cc.Value.Type().Underlying().(*types.Interface)
					for _, g := range lookupMethods(iface, cc.Method) {
						addEdge(g)
					}
				} else if g := cc.StaticCallee(); g != nil {
					addEdge(g)
				} else if _, isBuiltin := cc.Value.(*ssa.Builtin); !isBuiltin {
					fns, _ := funcsBySig.At(cc.Signature()).([]*ssa.Function)
					for _, g := range fns {
						addEdge(g)
					}
				}
			}
		}
	}
	return rev
}

// findEscapingPackages performs sound forward taint analysis over the SSA of
// the currently loaded packages to find any unloaded module package in active
// that receives a concrete type or function value capable of reaching a seed.
// When this returns empty, no call path or VTA type flow reaching any seed can
// cross into active \ loaded, so VTA on loaded is exact.
func (p *program) findEscapingPackages(seeds []seed, loaded, active map[string]bool) map[string]bool {
	// Step 1: Compute the set of functions in loaded that can reach a seed
	// (statically, via closure parent, or via interface dispatch on a tainted
	// concrete type) and the set of concrete named types carrying those methods.
	taintedFns := make(map[*ssa.Function]bool, len(seeds)*4)
	taintedNamed := make(map[*types.Named]*types.Pointer) // named -> *named

	markNamed := func(named *types.Named) bool {
		if named == nil || taintedNamed[named] != nil {
			return false
		}
		taintedNamed[named] = types.NewPointer(named)
		return true
	}

	markFn := func(fn *ssa.Function) bool {
		if fn == nil || taintedFns[fn] {
			return false
		}
		taintedFns[fn] = true
		if recv := fn.Signature.Recv(); recv != nil {
			markNamed(derefNamed(recv.Type()))
		}
		return true
	}

	for _, s := range seeds {
		markFn(s.fn)
		for fn := range p.modFns {
			if fn.Origin() == s.fn {
				markFn(fn)
			}
		}
	}

	// Collect all named struct types in loaded packages to propagate field containment.
	var loadedNamed []*types.Named
	for _, sp := range p.modSSAPkgs {
		for _, mem := range sp.Members {
			if t, ok := mem.(*ssa.Type); ok {
				if named, ok := t.Type().(*types.Named); ok {
					loadedNamed = append(loadedNamed, named)
				}
			}
		}
	}

	// Pre-extract per-function static references and invoked interfaces once
	// so the fixpoint loop does zero instruction re-scanning or repeated
	// types.Implements calls.
	type fnSummary struct {
		fn       *ssa.Function
		refs     []*ssa.Function
		invokes  []*types.Interface
	}
	summaries := make([]fnSummary, 0, len(p.modFns))
	for fn := range p.modFns {
		if taintedFns[fn] {
			continue
		}
		var refs []*ssa.Function
		var invokes []*types.Interface
		var buf [10]*ssa.Value
		for _, b := range fn.Blocks {
			for _, instr := range b.Instrs {
				for _, op := range instr.Operands(buf[:0]) {
					if opFn, ok := (*op).(*ssa.Function); ok && p.modFns[opFn] {
						refs = append(refs, opFn)
					}
				}
				if site, ok := instr.(ssa.CallInstruction); ok {
					cc := site.Common()
					if cc.IsInvoke() {
						invokes = append(invokes, cc.Value.Type().Underlying().(*types.Interface))
					}
				}
			}
		}
		summaries = append(summaries, fnSummary{fn: fn, refs: refs, invokes: invokes})
	}

	// Memoize interface satisfaction against taintedNamed; invalidate only when
	// taintedNamed grows.
	ifaceHit := make(map[*types.Interface]bool)
	namedVersion := 0
	ifaceVersion := -1
	ifaceMatchesTainted := func(iface *types.Interface) bool {
		if ifaceVersion != namedVersion {
			clear(ifaceHit)
			ifaceVersion = namedVersion
		}
		if hit, ok := ifaceHit[iface]; ok {
			return hit
		}
		hit := false
		for named, ptr := range taintedNamed {
			if types.Implements(named, iface) || types.Implements(ptr, iface) {
				hit = true
				break
			}
		}
		ifaceHit[iface] = hit
		return hit
	}

	for changed := true; changed; {
		changed = false

		// Any struct type containing a tainted type is also tainted.
		for _, named := range loadedNamed {
			if taintedNamed[named] == nil && typeMentionsNamed(named.Underlying(), taintedNamed, nil) {
				if markNamed(named) {
					namedVersion++
					changed = true
				}
			}
		}

		// Propagate closure parents.
		for fn := range taintedFns {
			if parent := fn.Parent(); parent != nil && markFn(parent) {
				namedVersion++
				changed = true
			}
		}

		for i := range summaries {
			s := &summaries[i]
			if taintedFns[s.fn] {
				continue
			}
			hit := false
			for _, ref := range s.refs {
				if taintedFns[ref] {
					hit = true
					break
				}
			}
			if !hit {
				for _, iface := range s.invokes {
					if ifaceMatchesTainted(iface) {
						hit = true
						break
					}
				}
			}
			if hit && markFn(s.fn) {
				namedVersion++
				changed = true
			}
		}
	}

	// Step 2: Forward taint propagation over SSA values in loaded packages.
	taintedVal := make(map[ssa.Value]bool, len(taintedFns)*4)
	taintedGlobal := make(map[*ssa.Global]bool)
	type fieldKey struct {
		st  types.Type
		idx int
	}
	taintedField := make(map[fieldKey]bool)
	var taintedContainer typeutil.Map // container element/map/chan type -> bool

	// canCarryTaint reports whether a value of type t can carry a tainted
	// concrete type or function value in Go (e.g. a tainted named type, a
	// function type, an interface satisfied by a tainted type or empty
	// interface, or a composite containing one). Pure primitive/data types such
	// as string, int, []byte, or structs of primitives (like proto messages and
	// DTOs) cannot carry concrete implementations or callbacks across packages.
	canCarryCache := make(map[types.Type]bool, 64)

	var canCarryTaint func(t types.Type, seen map[types.Type]bool) bool
	canCarryTaint = func(t types.Type, seen map[types.Type]bool) bool {
		if t == nil {
			return false
		}
		if res, ok := canCarryCache[t]; ok {
			return res
		}
		if seen == nil {
			seen = make(map[types.Type]bool, 8)
		} else if seen[t] {
			return false
		}
		seen[t] = true
		var res bool
		switch u := t.(type) {
		case *types.Basic:
			res = u.Kind() == types.UnsafePointer
		case *types.Signature:
			res = true // function values can carry tainted callbacks
		case *types.Interface:
			if u.NumMethods() == 0 {
				res = true // any / interface{} can hold anything
			} else {
				res = ifaceMatchesTainted(u)
			}
		case *types.Alias:
			res = canCarryTaint(types.Unalias(u), seen)
		case *types.Named:
			if taintedNamed[u] != nil {
				res = true
			} else {
				if targs := u.TypeArgs(); targs != nil {
					for i := 0; i < targs.Len(); i++ {
						if canCarryTaint(targs.At(i), seen) {
							res = true
							break
						}
					}
				}
				if !res {
					res = canCarryTaint(u.Underlying(), seen)
				}
			}
		case *types.Pointer:
			res = canCarryTaint(u.Elem(), seen)
		case *types.Slice:
			res = canCarryTaint(u.Elem(), seen)
		case *types.Array:
			res = canCarryTaint(u.Elem(), seen)
		case *types.Map:
			res = canCarryTaint(u.Key(), seen) || canCarryTaint(u.Elem(), seen)
		case *types.Chan:
			res = canCarryTaint(u.Elem(), seen)
		case *types.Struct:
			for i := 0; i < u.NumFields(); i++ {
				if canCarryTaint(u.Field(i).Type(), seen) {
					res = true
					break
				}
			}
		case *types.Tuple:
			for i := 0; i < u.Len(); i++ {
				if canCarryTaint(u.At(i).Type(), seen) {
					res = true
					break
				}
			}
		case *types.TypeParam:
			res = true
		}
		canCarryCache[t] = res
		return res
	}

	taintValue := func(v ssa.Value) bool {
		if v == nil || taintedVal[v] {
			return false
		}
		t := v.Type()
		if ok, cached := canCarryCache[t]; cached {
			if !ok {
				return false
			}
		} else if !canCarryTaint(t, nil) {
			return false
		}
		taintedVal[v] = true
		return true
	}

	// taintUnloadedReturn marks the return value of a tainted call to an
	// unloaded package (e.g. svc := svc_md0.New(db)): its concrete return type
	// may wrap the tainted argument even though its struct fields live in an
	// unloaded package, so mark that return type as tainted too.
	taintUnloadedReturn := func(v ssa.Value) bool {
		if v == nil || taintedVal[v] {
			return false
		}
		force := false
		inspect := func(t types.Type) {
			if n := derefNamed(t); n != nil {
				if _, isIface := n.Underlying().(*types.Interface); isIface {
					if n.Obj().Pkg() != nil { // non-builtin interface (excludes builtin error)
						force = true
					}
				} else if markNamed(n) {
					namedVersion++
					clear(canCarryCache)
				}
			}
		}
		if tup, ok := v.Type().(*types.Tuple); ok {
			for i := 0; i < tup.Len(); i++ {
				inspect(tup.At(i).Type())
			}
		} else {
			inspect(v.Type())
		}
		if force {
			taintedVal[v] = true
			return true
		}
		return taintValue(v)
	}

	// Seed initial tainted SSA values: tainted functions and any value whose
	// static type mentions a taintedNamed type.
	typeCheckCache := make(map[types.Type]bool, 64)
	hasTaintedType := func(t types.Type) bool {
		if t == nil {
			return false
		}
		if res, ok := typeCheckCache[t]; ok {
			return res
		}
		res := typeMentionsNamed(t, taintedNamed, nil)
		typeCheckCache[t] = res
		return res
	}

	var opBuf [10]*ssa.Value
	for fn := range p.modFns {
		if taintedFns[fn] {
			taintValue(fn)
		}
		for _, param := range fn.Params {
			if hasTaintedType(param.Type()) {
				taintValue(param)
			}
		}
		for _, fv := range fn.FreeVars {
			if hasTaintedType(fv.Type()) {
				taintValue(fv)
			}
		}
		for _, b := range fn.Blocks {
			for _, instr := range b.Instrs {
				if v, ok := instr.(ssa.Value); ok && hasTaintedType(v.Type()) {
					taintValue(v)
				}
				for _, op := range instr.Operands(opBuf[:0]) {
					if *op != nil && hasTaintedType((*op).Type()) {
						taintValue(*op)
					}
				}
			}
		}
	}

	frontier := map[string]bool{}
	addFrontier := func(pkgPath string) {
		if pkgPath != "" && active[pkgPath] && !loaded[pkgPath] {
			frontier[pkgPath] = true
		}
	}

	// Precompute runtime types belonging to unloaded active packages ONCE
	// outside the fixpoint loop (Program.RuntimeTypes() recomputes the
	// transitive type closure on every call).
	type unloadedRT struct {
		rt      types.Type
		pkgPath string
	}
	var unloadedRTs []unloadedRT
	for _, rt := range p.runtimeTypes {
		if types.IsInterface(rt) {
			continue
		}
		if named := derefNamed(rt); named != nil && named.Obj().Pkg() != nil {
			pkgPath := named.Obj().Pkg().Path()
			if active[pkgPath] && !loaded[pkgPath] {
				unloadedRTs = append(unloadedRTs, unloadedRT{rt: rt, pkgPath: pkgPath})
			}
		}
	}

	// Track return taint per loaded function.
	taintedReturn := make(map[*ssa.Function]bool)

	for changed := true; changed; {
		changed = false
		for fn := range p.modFns {
			for _, b := range fn.Blocks {
				for _, instr := range b.Instrs {
					switch ins := instr.(type) {
					case *ssa.MakeInterface:
						if taintedVal[ins.X] && taintValue(ins) {
							changed = true
						}
					case *ssa.ChangeInterface:
						if taintedVal[ins.X] && taintValue(ins) {
							changed = true
						}
					case *ssa.ChangeType:
						if taintedVal[ins.X] && taintValue(ins) {
							changed = true
						}
					case *ssa.Convert:
						if taintedVal[ins.X] && taintValue(ins) {
							changed = true
						}
					case *ssa.TypeAssert:
						if taintedVal[ins.X] && taintValue(ins) {
							changed = true
						}
					case *ssa.Extract:
						if taintedVal[ins.Tuple] && taintValue(ins) {
							changed = true
						}
					case *ssa.Phi:
						for _, e := range ins.Edges {
							if taintedVal[e] {
								if taintValue(ins) {
									changed = true
								}
								break
							}
						}
					case *ssa.MakeClosure:
						t := taintedVal[ins.Fn]
						if !t {
							for _, bind := range ins.Bindings {
								if taintedVal[bind] {
									t = true
									break
								}
							}
						}
						if t {
							if taintValue(ins) {
								changed = true
							}
							if cfn, ok := ins.Fn.(*ssa.Function); ok {
								for i, bind := range ins.Bindings {
									if taintedVal[bind] && i < len(cfn.FreeVars) {
										if taintValue(cfn.FreeVars[i]) {
											changed = true
										}
									}
								}
							}
						}
					case *ssa.FieldAddr:
						fk := fieldKey{derefType(ins.X.Type()), ins.Field}
						if (taintedVal[ins.X] || taintedField[fk]) && taintValue(ins) {
							changed = true
						}
					case *ssa.Field:
						fk := fieldKey{ins.X.Type(), ins.Field}
						if (taintedVal[ins.X] || taintedField[fk]) && taintValue(ins) {
							changed = true
						}
					case *ssa.IndexAddr:
						if (taintedVal[ins.X] || taintedContainer.At(ins.X.Type()) != nil) && taintValue(ins) {
							changed = true
						}
					case *ssa.Index:
						if (taintedVal[ins.X] || taintedContainer.At(ins.X.Type()) != nil) && taintValue(ins) {
							changed = true
						}
					case *ssa.Slice:
						if taintedVal[ins.X] && taintValue(ins) {
							changed = true
						}
					case *ssa.Lookup:
						if (taintedVal[ins.X] || taintedContainer.At(ins.X.Type()) != nil) && taintValue(ins) {
							changed = true
						}
					case *ssa.Next:
						if taintedVal[ins.Iter] && taintValue(ins) {
							changed = true
						}
					case *ssa.Range:
						if taintedVal[ins.X] && taintValue(ins) {
							changed = true
						}
					case *ssa.UnOp:
						if taintedVal[ins.X] {
							if taintValue(ins) {
								changed = true
							}
						} else if g, ok := ins.X.(*ssa.Global); ok && taintedGlobal[g] {
							if taintValue(ins) {
								changed = true
							}
						} else if ins.Op == token.ARROW && taintedContainer.At(ins.X.Type()) != nil {
							if taintValue(ins) {
								changed = true
							}
						}
					case *ssa.Store:
						if !taintedVal[ins.Val] {
							continue
						}
						if taintValue(ins.Addr) {
							changed = true
						}
						switch addr := ins.Addr.(type) {
						case *ssa.Global:
							if !taintedGlobal[addr] {
								taintedGlobal[addr] = true
								changed = true
							}
							if addr.Pkg != nil {
								addFrontier(addr.Pkg.Pkg.Path())
							}
						case *ssa.FieldAddr:
							if taintValue(addr.X) {
								changed = true
							}
							st := derefType(addr.X.Type())
							fk := fieldKey{st, addr.Field}
							if !taintedField[fk] {
								taintedField[fk] = true
								changed = true
							}
							if named := derefNamed(addr.X.Type()); named != nil && named.Obj().Pkg() != nil {
								addFrontier(named.Obj().Pkg().Path())
							}
						case *ssa.IndexAddr:
							if taintValue(addr.X) {
								changed = true
							}
							if taintedContainer.At(addr.X.Type()) == nil {
								taintedContainer.Set(addr.X.Type(), true)
								changed = true
							}
						}
					case *ssa.MapUpdate:
						if taintedVal[ins.Key] || taintedVal[ins.Value] {
							if taintValue(ins.Map) {
								changed = true
							}
							if taintedContainer.At(ins.Map.Type()) == nil {
								taintedContainer.Set(ins.Map.Type(), true)
								changed = true
							}
						}
					case *ssa.Send:
						if taintedVal[ins.X] {
							if taintValue(ins.Chan) {
								changed = true
							}
							if taintedContainer.At(ins.Chan.Type()) == nil {
								taintedContainer.Set(ins.Chan.Type(), true)
								changed = true
							}
						}
					case *ssa.Return:
						if !taintedReturn[fn] {
							for _, r := range ins.Results {
								if taintedVal[r] {
									taintedReturn[fn] = true
									changed = true
									break
								}
							}
						}
					case ssa.CallInstruction:
						cc := ins.Common()
						argTainted := taintedVal[cc.Value]
						if !argTainted {
							for _, a := range cc.Args {
								if taintedVal[a] {
									argTainted = true
									break
								}
							}
						}
						callVal, hasCallVal := ins.(ssa.Value)
						if callee := cc.StaticCallee(); callee != nil {
							if p.modFns[callee] {
								if argTainted {
									for i, a := range cc.Args {
										if taintedVal[a] && i < len(callee.Params) {
											if taintValue(callee.Params[i]) {
												changed = true
											}
										}
									}
								}
								if hasCallVal && taintedReturn[callee] && taintValue(callVal) {
									changed = true
								}
							} else if argTainted {
								if callee.Pkg != nil {
									addFrontier(callee.Pkg.Pkg.Path())
								}
								// Conservatively taint return value so chained
								// wiring (e.g. grpc.New(svc.New(pg.New(db))))
								// discovers downstream packages in the same pass.
								if hasCallVal && taintUnloadedReturn(callVal) {
									changed = true
								}
							}
						} else if argTainted {
							if hasCallVal && taintValue(callVal) {
								changed = true
							}
							if cc.IsInvoke() && len(unloadedRTs) > 0 {
								iface := cc.Value.Type().Underlying().(*types.Interface)
								for _, urt := range unloadedRTs {
									if !frontier[urt.pkgPath] && types.Implements(urt.rt, iface) {
										addFrontier(urt.pkgPath)
									}
								}
							}
						}
					}
				}
			}
		}
	}

	return frontier
}

func derefType(t types.Type) types.Type {
	if ptr, ok := t.(*types.Pointer); ok {
		return ptr.Elem()
	}
	return t
}

func derefNamed(t types.Type) *types.Named {
	t = derefType(t)
	if alias, ok := t.(*types.Alias); ok {
		t = types.Unalias(alias)
	}
	n, _ := t.(*types.Named)
	return n
}

func typeMentionsNamed(t types.Type, targets map[*types.Named]*types.Pointer, seen map[types.Type]bool) bool {
	if t == nil || len(targets) == 0 {
		return false
	}
	if seen == nil {
		seen = make(map[types.Type]bool, 8)
	} else if seen[t] {
		return false
	}
	seen[t] = true
	switch u := t.(type) {
	case *types.Alias:
		return typeMentionsNamed(types.Unalias(u), targets, seen)
	case *types.Named:
		if targets[u] != nil {
			return true
		}
		if targs := u.TypeArgs(); targs != nil {
			for i := 0; i < targs.Len(); i++ {
				if typeMentionsNamed(targs.At(i), targets, seen) {
					return true
				}
			}
		}
		return typeMentionsNamed(u.Underlying(), targets, seen)
	case *types.Pointer:
		return typeMentionsNamed(u.Elem(), targets, seen)
	case *types.Slice:
		return typeMentionsNamed(u.Elem(), targets, seen)
	case *types.Array:
		return typeMentionsNamed(u.Elem(), targets, seen)
	case *types.Map:
		return typeMentionsNamed(u.Key(), targets, seen) || typeMentionsNamed(u.Elem(), targets, seen)
	case *types.Chan:
		return typeMentionsNamed(u.Elem(), targets, seen)
	case *types.Struct:
		for i := 0; i < u.NumFields(); i++ {
			if typeMentionsNamed(u.Field(i).Type(), targets, seen) {
				return true
			}
		}
	case *types.Tuple:
		for i := 0; i < u.Len(); i++ {
			if typeMentionsNamed(u.At(i).Type(), targets, seen) {
				return true
			}
		}
	}
	return false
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
		rf := p.rc.file(f)
		decls, ok := p.byFile[rf]
		if !ok {
			unmapped = append(unmapped, p.rel(rf)+" is not in the loaded packages")
			continue
		}
		ranges := d.Lines[f]
		if len(ranges) == 0 && rf != f {
			ranges = d.Lines[rf]
		}
		for _, r := range ranges {
			for _, x := range decls {
				if x.start > r.End || x.end < r.Start {
					continue
				}
				where := fmt.Sprintf("%s:%d", p.rel(rf), maxInt(x.start, r.Start))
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
				if d := p.enclosingFunc(p.rc.file(pos.Filename), pos.Line); d != nil {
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
func (p *program) walk(rev map[*ssa.Function][]*ssa.Function, fn *ssa.Function) []hit {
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
		for _, caller := range p.callers(rev, it.fn) {
			if !seen[caller] {
				seen[caller] = true
				queue = append(queue, &item{fn: caller, next: it})
			}
		}
	}
	return hits
}

// isSyntheticWrapper matches callgraph.DeleteSyntheticNodes: wrappers with no
// source syntax (bound methods, thunks, promoted methods), keeping init funcs.
func isSyntheticWrapper(fn *ssa.Function) bool {
	if fn.Syntax() != nil {
		return false
	}
	if fn.Pkg != nil && fn.Pkg.Func("init") == fn {
		return false
	}
	return true
}

// callers returns who can call fn, lazily bypassing synthetic wrapper nodes
// (bound methods, promoted methods, thunks) without paying for whole-graph
// DeleteSyntheticNodes(). A closure is attributed to the function that creates
// it rather than to whatever invokes it.
func (p *program) callers(rev map[*ssa.Function][]*ssa.Function, fn *ssa.Function) []*ssa.Function {
	if parent := fn.Parent(); parent != nil {
		return []*ssa.Function{parent}
	}

	raw := make([]*ssa.Function, 0, 8)
	pushRaw := func(f *ssa.Function) {
		raw = append(raw, rev[f]...)
		raw = append(raw, p.extCallers[f]...)
	}
	pushRaw(fn)
	for _, inst := range p.instances[fn] {
		pushRaw(inst)
	}

	var out []*ssa.Function
	seenOut := map[*ssa.Function]bool{}
	seenWrap := map[*ssa.Function]bool{}
	for len(raw) > 0 {
		c := raw[0]
		raw = raw[1:]
		if c == nil {
			continue
		}
		if isSyntheticWrapper(c) {
			if seenWrap[c] {
				continue
			}
			seenWrap[c] = true
			pushRaw(c)
			continue
		}
		if !seenOut[c] {
			seenOut[c] = true
			out = append(out, c)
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
