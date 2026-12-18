package featuretag

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	"golang.org/x/tools/go/packages"
)

// directiveNeedle is a byte substring present in every valid or malformed
// //featuretag: directive (including spaced variants like "// featuretag:").
// Files that do not contain it cannot carry an annotation and need not be
// parsed unless another check (such as Lint's entry_pkgs) inspects them.
var directiveNeedle = []byte("featuretag:")

// realPathCache avoids repeated filepath.EvalSymlinks syscalls on files in the
// same directory.
type realPathCache struct {
	mu   sync.RWMutex
	dirs map[string]string
}

func newRealPathCache() *realPathCache {
	return &realPathCache{dirs: map[string]string{}}
}

func (c *realPathCache) file(p string) string {
	dir, base := filepath.Split(p)
	if dir == "" {
		return realPath(p)
	}
	dir = filepath.Clean(dir)
	c.mu.RLock()
	rdir, ok := c.dirs[dir]
	c.mu.RUnlock()
	if !ok {
		rdir = realPath(dir)
		c.mu.Lock()
		c.dirs[dir] = rdir
		c.mu.Unlock()
	}
	return filepath.Join(rdir, base)
}

// pkgMeta is the lightweight metadata loaded by "go list" without parsing,
// type-checking, or loading dependency export data.
type pkgMeta struct {
	pkgPath string
	name    string
	files   []string // real paths of CompiledGoFiles
	imports []string // imported package paths
}

// moduleMeta is the package graph of the requested patterns.
type moduleMeta struct {
	dir     string
	modPath string
	pkgs    []*pkgMeta
	byPath  map[string]*pkgMeta
	byFile  map[string]*pkgMeta
	revDeps map[string][]string // pkgPath -> module packages that directly import it
	rc      *realPathCache
}

func loadMeta(dir string, patterns []string) (*moduleMeta, error) {
	cfg := &packages.Config{
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedCompiledGoFiles |
			packages.NeedImports | packages.NeedModule,
		Dir: dir,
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

	rc := newRealPathCache()
	m := &moduleMeta{
		dir:     realPath(dir),
		pkgs:    make([]*pkgMeta, 0, len(pkgs)),
		byPath:  make(map[string]*pkgMeta, len(pkgs)),
		byFile:  make(map[string]*pkgMeta, len(pkgs)*4),
		revDeps: make(map[string][]string, len(pkgs)),
		rc:      rc,
	}
	if pkgs[0].Module != nil {
		m.modPath = pkgs[0].Module.Path
	}
	for _, pkg := range pkgs {
		if m.modPath == "" && pkg.Module != nil {
			m.modPath = pkg.Module.Path
		}
		pm := &pkgMeta{
			pkgPath: pkg.PkgPath,
			name:    pkg.Name,
			files:   make([]string, len(pkg.CompiledGoFiles)),
			imports: make([]string, 0, len(pkg.Imports)),
		}
		for i, f := range pkg.CompiledGoFiles {
			rf := rc.file(f)
			pm.files[i] = rf
			m.byFile[rf] = pm
		}
		for impPath := range pkg.Imports {
			pm.imports = append(pm.imports, impPath)
		}
		m.pkgs = append(m.pkgs, pm)
		m.byPath[pm.pkgPath] = pm
	}
	for _, pm := range m.pkgs {
		for _, imp := range pm.imports {
			if _, ok := m.byPath[imp]; ok {
				m.revDeps[imp] = append(m.revDeps[imp], pm.pkgPath)
			}
		}
	}
	return m, nil
}

func (m *moduleMeta) relPkg(pkgPath string) string {
	if pkgPath == m.modPath {
		return "."
	}
	return strings.TrimPrefix(pkgPath, m.modPath+"/")
}

func (m *moduleMeta) rel(abs string) string {
	if r, err := filepath.Rel(m.dir, abs); err == nil {
		return filepath.ToSlash(r)
	}
	return abs
}

func (m *moduleMeta) pkgQualifier(pkgPath string) string {
	if m.modPath != "" {
		return strings.TrimPrefix(pkgPath, m.modPath+"/")
	}
	return pkgPath
}

// revClosure returns all module packages that transitively import any package
// in seeds, including seeds themselves.
func (m *moduleMeta) revClosure(seeds map[string]bool) map[string]bool {
	out := make(map[string]bool, len(seeds))
	queue := make([]string, 0, len(seeds))
	for p := range seeds {
		if m.byPath[p] != nil && !out[p] {
			out[p] = true
			queue = append(queue, p)
		}
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, imp := range m.revDeps[cur] {
			if !out[imp] {
				out[imp] = true
				queue = append(queue, imp)
			}
		}
	}
	return out
}

// depClosure returns all module packages transitively imported by any package
// in roots, including roots themselves.
func (m *moduleMeta) depClosure(roots map[string]bool) map[string]bool {
	out := make(map[string]bool, len(roots))
	queue := make([]string, 0, len(roots))
	for p := range roots {
		if m.byPath[p] != nil && !out[p] {
			out[p] = true
			queue = append(queue, p)
		}
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		pm := m.byPath[cur]
		if pm == nil {
			continue
		}
		for _, imp := range pm.imports {
			if m.byPath[imp] != nil && !out[imp] {
				out[imp] = true
				queue = append(queue, imp)
			}
		}
	}
	return out
}

// scanResult summarizes the fast AST scan across all module packages.
type scanResult struct {
	entryPoints   int
	problems      []Problem
	annotatedPkgs map[string]bool // packages containing at least one valid //featuretag:
	totalTagged   int             // total functions carrying at least one valid //featuretag:
}

// scanModule validates //featuretag: annotations across all packages in m
// using pure AST parsing with a fast byte pre-filter, discarding each syntax
// tree immediately after scanning. When entryPkgs is non-empty, it also checks
// exported methods on exported receivers in matching packages (for Lint).
func (m *moduleMeta) scanModule(known map[string]bool, entryPkgs []string, requireTicket bool) (*scanResult, error) {
	workers := runtime.GOMAXPROCS(0)
	if workers < 1 {
		workers = 1
	}
	if workers > len(m.pkgs) {
		workers = len(m.pkgs)
	}

	type pkgOut struct {
		entryPoints int
		problems    []Problem
		tagged      int
		err         error
	}
	results := make([]pkgOut, len(m.pkgs))
	jobs := make(chan int, len(m.pkgs))
	for i := range m.pkgs {
		jobs <- i
	}
	close(jobs)

	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for idx := range jobs {
				pm := m.pkgs[idx]
				isEntry := len(entryPkgs) > 0 && matchAnyPkg(entryPkgs, m.relPkg(pm.pkgPath))
				ep, probs, tagged, err := m.scanPackage(pm, known, isEntry, requireTicket)
				results[idx] = pkgOut{entryPoints: ep, problems: probs, tagged: tagged, err: err}
			}
		}()
	}
	wg.Wait()

	res := &scanResult{annotatedPkgs: map[string]bool{}}
	for i, r := range results {
		if r.err != nil {
			return nil, r.err
		}
		res.entryPoints += r.entryPoints
		res.problems = append(res.problems, r.problems...)
		if r.tagged > 0 {
			res.annotatedPkgs[m.pkgs[i].pkgPath] = true
			res.totalTagged += r.tagged
		}
	}
	sortProblems(res.problems)
	return res, nil
}

func (m *moduleMeta) scanPackage(pm *pkgMeta, known map[string]bool, isEntry, requireTicket bool) (entryPoints int, problems []Problem, tagged int, err error) {
	// If this is an entry package, we need to resolve same-package type aliases
	// (e.g. `type Exported = unexported`) so receiverExported matches go/types.
	var aliases map[string]string
	type parsedFile struct {
		fset *token.FileSet
		file *ast.File
		rel  string
	}
	var entryFiles []parsedFile

	qual := m.pkgQualifier(pm.pkgPath)
	posStr := func(fset *token.FileSet, rel string, pos token.Pos) string {
		p := fset.Position(pos)
		p.Filename = rel
		return p.String()
	}

	for _, filePath := range pm.files {
		src, readErr := os.ReadFile(filePath)
		if readErr != nil {
			return 0, nil, 0, readErr
		}
		hasDirective := bytes.Contains(src, directiveNeedle)
		if !isEntry && !hasDirective {
			continue
		}
		fset := token.NewFileSet()
		af, parseErr := parser.ParseFile(fset, filePath, src, parser.ParseComments|parser.SkipObjectResolution)
		if parseErr != nil {
			return 0, nil, 0, parseErr
		}
		rel := m.rel(filePath)

		if isEntry {
			for _, d := range af.Decls {
				gd, ok := d.(*ast.GenDecl)
				if !ok || gd.Tok != token.TYPE {
					continue
				}
				for _, spec := range gd.Specs {
					ts, ok := spec.(*ast.TypeSpec)
					if !ok || !ts.Assign.IsValid() {
						continue
					}
					if id, ok := ts.Type.(*ast.Ident); ok {
						if aliases == nil {
							aliases = map[string]string{}
						}
						aliases[ts.Name.Name] = id.Name
					}
				}
			}
			entryFiles = append(entryFiles, parsedFile{fset: fset, file: af, rel: rel})
			continue
		}

		// Non-entry package with a directive: validate immediately and drop AST.
		for _, d := range af.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok {
				continue
			}
			a := parseAnnotation(fd.Doc)
			if len(a.tags) > 0 {
				tagged++
			}
			for _, e := range a.problems {
				problems = append(problems, Problem{Pos: posStr(fset, rel, e.pos), Message: e.msg})
			}
			if known != nil {
				fnName := astFuncName(qual, fd, nil)
				for _, f := range a.tags {
					if f != AllFeatures && !known[f] {
						problems = append(problems, Problem{
							Pos:     posStr(fset, rel, a.pos),
							Message: fmt.Sprintf("unknown feature %q on %s (add it to the features file)", f, fnName),
						})
					}
				}
			}
		}
	}

	// Process entry package files now that all same-package type aliases are known.
	for _, pf := range entryFiles {
		for _, d := range pf.file.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok {
				continue
			}
			a := parseAnnotation(fd.Doc)
			if len(a.tags) > 0 {
				tagged++
			}
			for _, e := range a.problems {
				problems = append(problems, Problem{Pos: posStr(pf.fset, pf.rel, e.pos), Message: e.msg})
			}
			fnName := astFuncName(qual, fd, aliases)
			if known != nil {
				for _, f := range a.tags {
					if f != AllFeatures && !known[f] {
						problems = append(problems, Problem{
							Pos:     posStr(pf.fset, pf.rel, a.pos),
							Message: fmt.Sprintf("unknown feature %q on %s (add it to the features file)", f, fnName),
						})
					}
				}
			}
			if fd.Recv == nil || !fd.Name.IsExported() || !astReceiverExported(fd, aliases) {
				continue
			}
			entryPoints++
			switch {
			case len(a.tags) == 0:
				problems = append(problems, Problem{
					Pos:     posStr(pf.fset, pf.rel, fd.Pos()),
					Message: fmt.Sprintf("%s has no %s annotation", fnName, Directive),
				})
			case requireTicket && len(a.tickets) == 0:
				problems = append(problems, Problem{
					Pos: posStr(pf.fset, pf.rel, a.pos),
					Message: fmt.Sprintf("%s has no Jira ticket: add one after the tags, e.g. %s%s // PAY-123",
						fnName, Directive, strings.Join(a.tags, ",")),
				})
			}
		}
	}
	return entryPoints, problems, tagged, nil
}

// resolveAlias follows same-package type aliases (e.g. type A = b).
func resolveAlias(name string, aliases map[string]string) string {
	for i := 0; i < len(aliases); i++ {
		next, ok := aliases[name]
		if !ok || next == name {
			break
		}
		name = next
	}
	return name
}

// astRecvBase extracts whether the receiver is a pointer, its base type name,
// and any generic type parameter suffix (e.g. "[T]").
func astRecvBase(fd *ast.FuncDecl, aliases map[string]string) (ptr bool, baseName string, ok bool) {
	if fd.Recv == nil || len(fd.Recv.List) == 0 {
		return false, "", false
	}
	expr := fd.Recv.List[0].Type
	if star, isStar := expr.(*ast.StarExpr); isStar {
		ptr = true
		expr = star.X
	}
	switch e := expr.(type) {
	case *ast.IndexExpr:
		expr = e.X
	case *ast.IndexListExpr:
		expr = e.X
	}
	id, isIdent := expr.(*ast.Ident)
	if !isIdent {
		return false, "", false
	}
	name := id.Name
	if len(aliases) > 0 {
		name = resolveAlias(name, aliases)
	}
	return ptr, name, true
}

func astReceiverExported(fd *ast.FuncDecl, aliases map[string]string) bool {
	_, name, ok := astRecvBase(fd, aliases)
	return ok && ast.IsExported(name)
}

// astFuncName formats fd identically to program.name(ssaFunc) (e.g.
// "(*grpc.BillingServer).PayInvoice", "(grpc.S).A", "service.formatAmount").
func astFuncName(pkgQual string, fd *ast.FuncDecl, aliases map[string]string) string {
	if fd.Recv == nil || len(fd.Recv.List) == 0 {
		return pkgQual + "." + fd.Name.Name
	}
	ptr, name, ok := astRecvBase(fd, aliases)
	if !ok {
		return pkgQual + "." + fd.Name.Name
	}
	if ptr {
		return "(*" + pkgQual + "." + name + ")." + fd.Name.Name
	}
	return "(" + pkgQual + "." + name + ")." + fd.Name.Name
}

// astSeed represents a changed function discovered directly from a changed
// file's AST without type-checking or SSA.
type astSeed struct {
	pkgPath  string
	pkgName  string
	funcName string
	reason   string
	features []string
	tickets  []string
}

// inspectChangedFiles parses ONLY the changed Go files and checks which
// top-level declarations overlap d.Lines. If any non-function declaration
// (type, var, or const) was touched, hasNonFunc is true (meaning go/types is
// needed to find all references across RevDeps).
func (m *moduleMeta) inspectChangedFiles(d *Diff, goFiles []string) (seeds []astSeed, changedPkgs map[string]bool, unmapped []string, hasNonFunc bool, err error) {
	changedPkgs = map[string]bool{}
	seenFn := map[string]bool{}

	for _, f := range goFiles {
		rf := m.rc.file(f)
		pm := m.byFile[rf]
		if pm == nil {
			unmapped = append(unmapped, m.rel(rf)+" is not in the loaded packages")
			continue
		}
		ranges := d.Lines[f]
		if len(ranges) == 0 && rf != f {
			ranges = d.Lines[rf]
		}
		if len(ranges) == 0 {
			continue
		}
		src, readErr := os.ReadFile(rf)
		if readErr != nil {
			return nil, nil, nil, false, readErr
		}
		fset := token.NewFileSet()
		af, parseErr := parser.ParseFile(fset, rf, src, parser.ParseComments|parser.SkipObjectResolution)
		if parseErr != nil {
			return nil, nil, nil, false, parseErr
		}

		// Collect same-package type aliases only if needed; check this file first.
		var aliases map[string]string
		for _, decl := range af.Decls {
			if gd, ok := decl.(*ast.GenDecl); ok && gd.Tok == token.TYPE {
				for _, spec := range gd.Specs {
					if ts, ok := spec.(*ast.TypeSpec); ok && ts.Assign.IsValid() {
						if id, ok := ts.Type.(*ast.Ident); ok {
							if aliases == nil {
								aliases = map[string]string{}
							}
							aliases[ts.Name.Name] = id.Name
						}
					}
				}
			}
		}

		qual := m.pkgQualifier(pm.pkgPath)
		relFile := m.rel(rf)
		overlaps := func(doc *ast.CommentGroup, pos, end token.Pos) (int, bool) {
			if doc != nil {
				pos = doc.Pos()
			}
			startLine, endLine := fset.Position(pos).Line, fset.Position(end).Line
			for _, r := range ranges {
				if startLine <= r.End && endLine >= r.Start {
					return maxInt(startLine, r.Start), true
				}
			}
			return 0, false
		}

		for _, decl := range af.Decls {
			switch decl := decl.(type) {
			case *ast.FuncDecl:
				if decl.Name.Name == "_" {
					continue
				}
				line, hit := overlaps(decl.Doc, decl.Pos(), decl.End())
				if !hit {
					continue
				}
				changedPkgs[pm.pkgPath] = true
				fnName := astFuncName(qual, decl, aliases)
				// Differentiate multiple init() functions if needed.
				if decl.Name.Name == "init" {
					// init functions are numbered init#1, init#2 in SSA; fall back to SSA if annotated/needed.
					hasNonFunc = true
					continue
				}
				if seenFn[fnName] {
					continue
				}
				seenFn[fnName] = true
				a := parseAnnotation(decl.Doc)
				seeds = append(seeds, astSeed{
					pkgPath:  pm.pkgPath,
					pkgName:  pm.name,
					funcName: fnName,
					reason:   fmt.Sprintf("changed at %s:%d", relFile, line),
					features: a.tags,
					tickets:  a.tickets,
				})
			case *ast.GenDecl:
				if decl.Tok == token.IMPORT {
					continue
				}
				for _, spec := range decl.Specs {
					var doc *ast.CommentGroup
					switch s := spec.(type) {
					case *ast.TypeSpec:
						doc = s.Doc
					case *ast.ValueSpec:
						doc = s.Doc
					default:
						continue
					}
					var hit bool
					if decl.Lparen.IsValid() {
						_, hit = overlaps(doc, spec.Pos(), spec.End())
					} else {
						_, hit = overlaps(decl.Doc, decl.Pos(), decl.End())
					}
					if hit {
						changedPkgs[pm.pkgPath] = true
						hasNonFunc = true
					}
				}
			}
		}
	}

	sort.Slice(seeds, func(i, j int) bool { return seeds[i].funcName < seeds[j].funcName })
	return seeds, changedPkgs, unmapped, hasNonFunc, nil
}

// pkgHasInterface reports whether any source file in pm appears to declare a
// Go interface type (used as a fast hint for initial package prediction,
// always verified soundly by SSA taint expansion).
func pkgHasInterface(pm *pkgMeta) bool {
	needle := []byte("interface")
	for _, f := range pm.files {
		src, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		if bytes.Contains(src, needle) {
			return true
		}
	}
	return false
}
