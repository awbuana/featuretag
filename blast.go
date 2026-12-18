package featuretag

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"io"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/tools/go/callgraph/vta"
	"golang.org/x/tools/go/ssa"
)

// DefaultFanoutEntryThreshold is the minimum number of distinct entry points a
// non-entry helper must reach before Blast suggests considering //featuretag:all.
const DefaultFanoutEntryThreshold = 4

// BlastReport is the full blast-radius analysis of a diff or target symbol/package,
// surfacing both annotated features and unannotated root callers / entry points.
type BlastReport struct {
	Target      string              `json:"target"`
	Selected    string              `json:"selected"`
	All         bool                `json:"all"`
	AllReasons  []string            `json:"all_reasons"`
	Features    []string            `json:"features"`
	Details     []Feature           `json:"details"`
	Traces      []BlastTrace        `json:"traces"`
	Unannotated []UnannotatedCaller `json:"unannotated_entry_points"`
	HighFanout  []FanoutCandidate   `json:"high_fanout_candidates"`
}

// BlastTrace records how one changed or queried function reaches annotated and
// unannotated entry points.
type BlastTrace struct {
	Func             string     `json:"func"`
	Reason           string     `json:"reason"`
	Paths            []Path     `json:"paths,omitempty"`
	UnannotatedPaths [][]string `json:"unannotated_paths,omitempty"`
}

// UnannotatedCaller is an unannotated entry point or root caller reached by the
// reverse call-graph walk.
type UnannotatedCaller struct {
	Func        string   `json:"func"`
	RelPkg      string   `json:"rel_pkg"`
	Receiver    string   `json:"receiver,omitempty"`
	Method      string   `json:"method"`
	File        string   `json:"file"`
	Line        int      `json:"line"`
	InEntryPkgs bool     `json:"in_entry_pkgs"`
	ReachedFrom []string `json:"reached_from"`
	SampleChain []string `json:"sample_chain"`
}

// FanoutCandidate is a shared non-entry function with wide blast radius that may
// warrant //featuretag:all.
type FanoutCandidate struct {
	Func         string   `json:"func"`
	File         string   `json:"file"`
	Line         int      `json:"line"`
	FeatureCount int      `json:"feature_count"`
	EntryCount   int      `json:"entry_count"`
	Features     []string `json:"features,omitempty"`
	Reason       string   `json:"reason"`
}

// MethodDossier holds the pre-extracted static context of an entry method for
// fast, tool-free AI classification.
type MethodDossier struct {
	EntryMethod
	DownstreamCallees []string            `json:"downstream_callees,omitempty"`
	LiteralsAndConsts []string            `json:"literals_and_consts,omitempty"`
	SiblingTags       map[string][]string `json:"sibling_tags,omitempty"`
	MinedTickets      []string            `json:"mined_tickets,omitempty"`
}

// Explain writes a human-readable blast-radius summary to w.
func (r *BlastReport) Explain(w io.Writer) {
	for _, t := range r.Traces {
		fmt.Fprintf(w, "%s (%s)\n", t.Func, t.Reason)
		if len(t.Paths) == 0 && len(t.UnannotatedPaths) == 0 {
			fmt.Fprintln(w, "    no entry point or root caller reaches it")
		}
		for _, p := range t.Paths {
			tickets := ""
			if len(p.Tickets) > 0 {
				tickets = " (" + strings.Join(p.Tickets, " ") + ")"
			}
			fmt.Fprintf(w, "    [%s]%s %s\n", strings.Join(p.Features, ","), tickets, strings.Join(p.Chain, " → "))
		}
		for _, chain := range t.UnannotatedPaths {
			fmt.Fprintf(w, "    [UNANNOTATED] %s\n", strings.Join(chain, " → "))
		}
	}
	if len(r.Unannotated) > 0 {
		fmt.Fprintf(w, "\nunannotated callers reached (%d):\n", len(r.Unannotated))
		for _, u := range r.Unannotated {
			badge := ""
			if u.InEntryPkgs {
				badge = " [entry_pkgs]"
			}
			fmt.Fprintf(w, "  - %s (%s:%d)%s\n", u.Func, u.File, u.Line, badge)
		}
	}
	if len(r.HighFanout) > 0 {
		fmt.Fprintf(w, "\nhigh-fanout //featuretag:all candidates (%d):\n", len(r.HighFanout))
		for _, hf := range r.HighFanout {
			fmt.Fprintf(w, "  - %s (%s:%d): %s\n", hf.Func, hf.File, hf.Line, hf.Reason)
		}
	}
	for _, reason := range r.AllReasons {
		fmt.Fprintln(w, "all features: "+reason)
	}
	sel := r.Selected
	if sel == "" {
		sel = "(none)"
	}
	fmt.Fprintln(w, "selected: "+sel)
}

// BlastDiff analyzes the full blast radius of a git diff, including unannotated
// root callers / entry points and high-fanout //featuretag:all candidates.
func BlastDiff(opts Options, d *Diff) (*BlastReport, error) {
	dir, err := opts.absDir()
	if err != nil {
		return nil, err
	}
	rep := &BlastReport{
		Target:      "diff",
		AllReasons:  []string{},
		Features:    []string{},
		Details:     []Feature{},
		Traces:      []BlastTrace{},
		Unannotated: []UnannotatedCaller{},
		HighFanout:  []FanoutCandidate{},
	}
	sel := &Selection{}

	var goFiles []string
	for _, abs := range d.Files {
		rel, relErr := filepath.Rel(dir, abs)
		if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		rel = filepath.ToSlash(rel)
		switch {
		case matchAny(opts.Ignore, rel):
		case matchAny(opts.AllOn, rel):
			sel.selectAll(rel + " matches AllOn")
		case strings.HasSuffix(rel, "_test.go"):
		case strings.HasSuffix(rel, ".go"):
			goFiles = append(goFiles, abs)
		}
	}

	if len(goFiles) > 0 {
		if err := analyzeBlastDiff(rep, sel, opts, dir, d, goFiles); err != nil {
			return nil, err
		}
	}
	syncBlastFromSelection(rep, sel)
	return rep, nil
}

// BlastTarget analyzes the full blast radius of a symbol, method, type, file
// (optionally file.go:line), or package relative to opts.Dir.
func BlastTarget(opts Options, target string) (*BlastReport, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return nil, fmt.Errorf("empty blast target")
	}
	dir, err := opts.absDir()
	if err != nil {
		return nil, err
	}
	if opts.Algo != "vta" && opts.Algo != "cha" {
		return nil, fmt.Errorf("unknown --algo %q (want vta or cha)", opts.Algo)
	}
	patterns := opts.Patterns
	if len(patterns) == 0 {
		patterns = []string{"./..."}
	}
	meta, err := loadMeta(dir, patterns)
	if err != nil {
		return nil, err
	}
	known, err := opts.knownFeatures(dir)
	if err != nil {
		return nil, err
	}

	// Resolve target to matching packages and construct a synthetic Diff or symbol/field matcher.
	seedPkgs, fileDiff, pkgSet, symQuery, err := resolveTargetSeeds(meta, dir, target)
	if err != nil {
		return nil, err
	}

	active := computeActiveSet(meta, seedPkgs, opts.Algo)
	loaded := computeInitialLoad(meta, seedPkgs, active, opts.Algo)

	var p *program
	var seeds []seed
	for {
		p, err = loadSubset(meta, sortedKeys(loaded))
		if err != nil {
			return nil, err
		}
		switch {
		case fileDiff != nil:
			seeds, _ = p.seeds(fileDiff, fileDiff.Files)
		case len(pkgSet) > 0:
			seeds = matchPackageSeeds(p, pkgSet, target)
		default:
			seeds = matchSymbolOrFieldSeeds(p, meta, symQuery)
		}
		if len(seeds) == 0 {
			break
		}
		if opts.Algo != "vta" || len(loaded) >= len(active) {
			break
		}
		frontier := p.findEscapingPackages(seeds, loaded, active)
		if len(frontier) == 0 {
			break
		}
		added := false
		for pkg := range meta.revClosure(frontier) {
			if active[pkg] && !loaded[pkg] {
				loaded[pkg] = true
				added = true
			}
		}
		if !added {
			break
		}
	}
	if len(seeds) == 0 {
		return nil, fmt.Errorf("no Go function, struct field, type, file, or package matches %q (or nothing references it)", target)
	}

	p.releaseSyntax()
	rev, err := p.buildReverseGraph(opts.Algo)
	if err != nil {
		return nil, err
	}

	rep := &BlastReport{
		Target:      target,
		AllReasons:  []string{},
		Features:    []string{},
		Details:     []Feature{},
		Traces:      []BlastTrace{},
		Unannotated: []UnannotatedCaller{},
		HighFanout:  []FanoutCandidate{},
	}
	sel := &Selection{}
	collectBlastWalk(rep, sel, p, meta, rev, seeds, opts, len(known))
	syncBlastFromSelection(rep, sel)
	return rep, nil
}

func analyzeBlastDiff(rep *BlastReport, sel *Selection, opts Options, dir string, d *Diff, goFiles []string) error {
	if opts.Algo != "vta" && opts.Algo != "cha" {
		return fmt.Errorf("unknown --algo %q (want vta or cha)", opts.Algo)
	}
	patterns := opts.Patterns
	if len(patterns) == 0 {
		patterns = []string{"./..."}
	}
	meta, err := loadMeta(dir, patterns)
	if err != nil {
		return err
	}
	known, err := opts.knownFeatures(dir)
	if err != nil {
		return err
	}
	scan, err := meta.scanModule(known, nil, false)
	if err != nil {
		return err
	}
	if len(scan.problems) > 0 {
		return &AnnotationError{Problems: scan.problems}
	}

	_, changedPkgs, unmapped, _, err := meta.inspectChangedFiles(d, goFiles)
	if err != nil {
		return err
	}
	if opts.FailOpen {
		for _, u := range unmapped {
			sel.selectAll(u)
		}
	}
	if len(changedPkgs) == 0 {
		return nil
	}

	active := computeActiveSet(meta, changedPkgs, opts.Algo)
	loaded := computeInitialLoad(meta, changedPkgs, active, opts.Algo)

	var p *program
	var seeds []seed
	for {
		p, err = loadSubset(meta, sortedKeys(loaded))
		if err != nil {
			return err
		}
		seeds, _ = p.seeds(d, goFiles)
		if len(seeds) == 0 || allSeedsAnnotated(p, seeds) {
			break
		}
		if opts.Algo != "vta" || len(loaded) >= len(active) {
			break
		}
		frontier := p.findEscapingPackages(seeds, loaded, active)
		if len(frontier) == 0 {
			break
		}
		added := false
		for pkg := range meta.revClosure(frontier) {
			if active[pkg] && !loaded[pkg] {
				loaded[pkg] = true
				added = true
			}
		}
		if !added {
			break
		}
	}

	p.releaseSyntax()
	if len(seeds) == 0 {
		return nil
	}

	var rev map[*ssa.Function][]*ssa.Function
	if !allSeedsAnnotated(p, seeds) {
		rev, err = p.buildReverseGraph(opts.Algo)
		if err != nil {
			return err
		}
	}

	collectBlastWalk(rep, sel, p, meta, rev, seeds, opts, len(known))
	return nil
}

type unannotatedHit struct {
	fn          *ssa.Function
	inEntryPkgs bool
	chain       []*ssa.Function
}

func (p *program) walkFull(meta *moduleMeta, rev map[*ssa.Function][]*ssa.Function, fn *ssa.Function, entryPkgs []string) ([]hit, []unannotatedHit) {
	type item struct {
		fn   *ssa.Function
		next *item
	}
	buildChain := func(it *item) []*ssa.Function {
		var chain []*ssa.Function
		for x := it; x != nil; x = x.next {
			chain = append(chain, x.fn)
		}
		return chain
	}
	isEntryMethod := func(f *ssa.Function) bool {
		if len(entryPkgs) == 0 || f.Pkg == nil || f.Pkg.Pkg == nil {
			return false
		}
		relPkg := meta.relPkg(f.Pkg.Pkg.Path())
		if !matchAnyPkg(entryPkgs, relPkg) {
			return false
		}
		if !astIsExportedName(f.Name()) {
			return false
		}
		recv := f.Signature.Recv()
		if recv == nil {
			return false
		}
		named := derefNamed(recv.Type())
		return named != nil && astIsExportedName(named.Obj().Name())
	}
	isGeneratedOrMain := func(f *ssa.Function) bool {
		if isMain(f) {
			return true
		}
		if d := p.declOf(f); d != nil && strings.HasSuffix(d.file, ".pb.go") {
			return true
		}
		return false
	}

	seen := map[*ssa.Function]bool{fn: true}
	queue := []*item{{fn: fn}}
	var hits []hit
	var unannotated []unannotatedHit

	for len(queue) > 0 {
		it := queue[0]
		queue = queue[1:]

		if feats := p.featuresOf(it.fn); len(feats) > 0 {
			hits = append(hits, hit{entry: it.fn, features: feats, chain: buildChain(it)})
			continue
		}
		if isEntryMethod(it.fn) {
			unannotated = append(unannotated, unannotatedHit{
				fn:          it.fn,
				inEntryPkgs: true,
				chain:       buildChain(it),
			})
			continue
		}

		callers := p.callers(rev, it.fn)
		realCallers := 0
		for _, caller := range callers {
			if !isGeneratedOrMain(caller) {
				realCallers++
			}
			if !seen[caller] {
				seen[caller] = true
				queue = append(queue, &item{fn: caller, next: it})
			}
		}

		// If this function has no non-main/non-pb callers (and isn't itself main/init/pb),
		// record it as an unannotated terminal root caller.
		if realCallers == 0 && !isGeneratedOrMain(it.fn) && it.fn.Name() != "init" && !strings.HasPrefix(it.fn.Name(), "init#") {
			unannotated = append(unannotated, unannotatedHit{
				fn:          it.fn,
				inEntryPkgs: false,
				chain:       buildChain(it),
			})
		}
	}
	return hits, unannotated
}

func collectBlastWalk(
	rep *BlastReport,
	sel *Selection,
	p *program,
	meta *moduleMeta,
	rev map[*ssa.Function][]*ssa.Function,
	seeds []seed,
	opts Options,
	totalKnownFeatures int,
) {
	features := map[string]*featureAcc{}
	unannByFn := map[*ssa.Function]*UnannotatedCaller{}
	unannSeedSeen := map[*ssa.Function]map[string]bool{}

	for _, s := range seeds {
		seedName := p.name(s.fn)
		bt := BlastTrace{Func: seedName, Reason: s.reason}
		hits, unann := p.walkFull(meta, rev, s.fn, opts.EntryPkgs)

		if len(hits) == 0 && opts.FailOpen && !isMain(s.fn) {
			sel.selectAll(seedName + " reaches no annotated entry point")
		}

		seedFeatSet := map[string]bool{}
		seedEntrySet := map[string]bool{}
		hasAllTag := false

		for _, h := range hits {
			path := Path{Features: h.features, Tickets: p.ticketsOf(h.entry)}
			for _, fn := range h.chain {
				path.Chain = append(path.Chain, p.name(fn))
			}
			bt.Paths = append(bt.Paths, path)
			entryName := p.name(h.entry)
			seedEntrySet[entryName] = true
			for _, f := range h.features {
				if f == AllFeatures {
					hasAllTag = true
				} else {
					seedFeatSet[f] = true
				}
			}
			recordFeatureHits(sel, features, entryName, h.features, path.Tickets)
		}

		for _, u := range unann {
			var chain []string
			for _, fn := range u.chain {
				chain = append(chain, p.name(fn))
			}
			bt.UnannotatedPaths = append(bt.UnannotatedPaths, chain)
			uName := p.name(u.fn)
			seedEntrySet[uName] = true

			uc := unannByFn[u.fn]
			if uc == nil {
				relPkg, recv, method := splitSSAFunctionMeta(meta, u.fn)
				file, line := p.funcLocation(u.fn)
				uc = &UnannotatedCaller{
					Func:        uName,
					RelPkg:      relPkg,
					Receiver:    recv,
					Method:      method,
					File:        file,
					Line:        line,
					InEntryPkgs: u.inEntryPkgs,
					SampleChain: chain,
				}
				unannByFn[u.fn] = uc
				unannSeedSeen[u.fn] = map[string]bool{}
			}
			if !unannSeedSeen[u.fn][seedName] {
				unannSeedSeen[u.fn][seedName] = true
				uc.ReachedFrom = append(uc.ReachedFrom, seedName)
			}
		}

		rep.Traces = append(rep.Traces, bt)

		// Evaluate high-fanout //featuretag:all candidacy on non-entry, non-main helpers.
		if !hasAllTag && !isMain(s.fn) && len(p.featuresOf(s.fn)) == 0 && !isInEntryPkgs(meta, s.fn, opts.EntryPkgs) {
			featCount := len(seedFeatSet)
			entryCount := len(seedEntrySet)
			reachesAllKnown := totalKnownFeatures >= 3 && featCount >= totalKnownFeatures
			if reachesAllKnown || entryCount >= DefaultFanoutEntryThreshold || featCount >= 3 {
				file, line := p.funcLocation(s.fn)
				feats := sortedKeys(seedFeatSet)
				reason := fmt.Sprintf("reaches %d entry points across %d features", entryCount, featCount)
				if featCount == 0 {
					reason = fmt.Sprintf("reaches %d unannotated entry points", entryCount)
				}
				rep.HighFanout = append(rep.HighFanout, FanoutCandidate{
					Func:         seedName,
					File:         file,
					Line:         line,
					FeatureCount: featCount,
					EntryCount:   entryCount,
					Features:     feats,
					Reason:       reason,
				})
			}
		}
	}

	finalizeFeatures(sel, features)

	for _, uc := range unannByFn {
		sort.Strings(uc.ReachedFrom)
		rep.Unannotated = append(rep.Unannotated, *uc)
	}
	sort.Slice(rep.Unannotated, func(i, j int) bool {
		return rep.Unannotated[i].Func < rep.Unannotated[j].Func
	})
	sort.Slice(rep.HighFanout, func(i, j int) bool {
		if rep.HighFanout[i].EntryCount != rep.HighFanout[j].EntryCount {
			return rep.HighFanout[i].EntryCount > rep.HighFanout[j].EntryCount
		}
		return rep.HighFanout[i].Func < rep.HighFanout[j].Func
	})
}

func syncBlastFromSelection(rep *BlastReport, sel *Selection) {
	if sel.All {
		sel.Features = nil
	}
	rep.Selected = sel.String()
	rep.All = sel.All
	if len(sel.AllReasons) > 0 {
		rep.AllReasons = sel.AllReasons
	}
	if len(sel.Features) > 0 {
		rep.Features = sel.Features
	}
	if len(sel.Details) > 0 {
		rep.Details = sel.Details
	}
}

func (p *program) funcLocation(fn *ssa.Function) (string, int) {
	if d := p.declOf(fn); d != nil {
		pos := p.fset.Position(fn.Pos())
		line := pos.Line
		if line <= 0 {
			line = d.start
		}
		return p.rel(d.file), line
	}
	pos := p.fset.Position(fn.Pos())
	if pos.Filename != "" {
		return p.rel(pos.Filename), pos.Line
	}
	return "", 0
}

func splitSSAFunctionMeta(meta *moduleMeta, fn *ssa.Function) (relPkg, recv, method string) {
	method = fn.Name()
	if fn.Pkg != nil && fn.Pkg.Pkg != nil {
		relPkg = meta.relPkg(fn.Pkg.Pkg.Path())
	}
	if r := fn.Signature.Recv(); r != nil {
		if named := derefNamed(r.Type()); named != nil {
			recv = named.Obj().Name()
		}
	}
	return relPkg, recv, method
}

func isInEntryPkgs(meta *moduleMeta, fn *ssa.Function, entryPkgs []string) bool {
	if len(entryPkgs) == 0 || fn.Pkg == nil || fn.Pkg.Pkg == nil {
		return false
	}
	return matchAnyPkg(entryPkgs, meta.relPkg(fn.Pkg.Pkg.Path()))
}

func astIsExportedName(name string) bool {
	if name == "" {
		return false
	}
	ch := name[0]
	return ch >= 'A' && ch <= 'Z'
}

func resolveTargetSeeds(meta *moduleMeta, dir, target string) (seedPkgs map[string]bool, fileDiff *Diff, pkgSet map[string]bool, symQuery string, err error) {
	seedPkgs = map[string]bool{}

	// 1. Check file.go or file.go:line
	filePart, lineNum := target, 0
	if idx := strings.LastIndex(target, ":"); idx > 0 && strings.HasSuffix(target[:idx], ".go") {
		if n, convErr := strconv.Atoi(target[idx+1:]); convErr == nil && n > 0 {
			filePart = target[:idx]
			lineNum = n
		}
	}
	if strings.HasSuffix(filePart, ".go") {
		abs := filePart
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(dir, filePart)
		}
		rf := meta.rc.file(abs)
		if pm := meta.byFile[rf]; pm != nil {
			seedPkgs[pm.pkgPath] = true
			rng := LineRange{1, 1_000_000}
			if lineNum > 0 {
				rng = LineRange{lineNum, lineNum}
			}
			return seedPkgs, &Diff{
				Files: []string{rf},
				Lines: map[string][]LineRange{rf: {rng}},
			}, nil, "", nil
		}
	}

	// 2. Check package pattern (exact relative package path or pkg/...)
	cleanPkg := strings.TrimPrefix(strings.TrimSuffix(target, "/"), "./")
	for _, pm := range meta.pkgs {
		rel := meta.relPkg(pm.pkgPath)
		if rel == cleanPkg || matchPkg(cleanPkg, rel) {
			seedPkgs[pm.pkgPath] = true
		}
	}
	if len(seedPkgs) > 0 {
		targetPkgs := map[string]bool{}
		for k := range seedPkgs {
			targetPkgs[k] = true
		}
		return seedPkgs, nil, targetPkgs, "", nil
	}

	// 3. Symbol, Type, Struct.Field, Interface.Method, or Const/Var match across module packages.
	normTarget := strings.TrimSpace(target)
	for _, pm := range meta.pkgs {
		qual := meta.pkgQualifier(pm.pkgPath)
		aliases, files, parseErr := parsePkgFiles(meta, pm, true)
		if parseErr != nil {
			continue
		}
		for _, pf := range files {
			for _, d := range pf.file.Decls {
				switch decl := d.(type) {
				case *ast.FuncDecl:
					if decl.Name.Name == "_" {
						continue
					}
					fnName := astFuncName(qual, decl, aliases)
					if symbolMatchesQuery(fnName, decl.Name.Name, normTarget) {
						seedPkgs[pm.pkgPath] = true
					}
				case *ast.GenDecl:
					if decl.Tok != token.TYPE && decl.Tok != token.CONST && decl.Tok != token.VAR {
						continue
					}
					for _, spec := range decl.Specs {
						switch s := spec.(type) {
						case *ast.TypeSpec:
							typeFull := qual + "." + s.Name.Name
							if symbolMatchesQuery(typeFull, s.Name.Name, normTarget) {
								seedPkgs[pm.pkgPath] = true
							}
							switch ut := s.Type.(type) {
							case *ast.StructType:
								if ut.Fields != nil {
									for _, fl := range ut.Fields.List {
										for _, nm := range fl.Names {
											if symbolMatchesQuery(typeFull+"."+nm.Name, s.Name.Name+"."+nm.Name, normTarget) {
												seedPkgs[pm.pkgPath] = true
											}
										}
									}
								}
							case *ast.InterfaceType:
								if ut.Methods != nil {
									for _, ml := range ut.Methods.List {
										for _, nm := range ml.Names {
											if symbolMatchesQuery(typeFull+"."+nm.Name, s.Name.Name+"."+nm.Name, normTarget) {
												seedPkgs[pm.pkgPath] = true
											}
										}
									}
								}
							}
						case *ast.ValueSpec:
							for _, nm := range s.Names {
								if nm.Name != "_" && symbolMatchesQuery(qual+"."+nm.Name, nm.Name, normTarget) {
									seedPkgs[pm.pkgPath] = true
								}
							}
						}
					}
				}
			}
		}
	}
	if len(seedPkgs) == 0 {
		for _, pm := range meta.pkgs {
			seedPkgs[pm.pkgPath] = true
		}
	}
	return seedPkgs, nil, nil, normTarget, nil
}

func symbolMatchesQuery(canonical, shortName, query string) bool {
	if canonical == query || shortName == query {
		return true
	}
	// Normalize pointer/parens so "store/pg.DB.GetUser" or "DB.GetUser" matches "(*store/pg.DB).GetUser".
	clean := strings.NewReplacer("(*", "", "(", "", ")", "").Replace(canonical)
	cleanQuery := strings.NewReplacer("(*", "", "(", "", ")", "").Replace(query)
	if clean == cleanQuery || strings.HasSuffix(clean, "."+cleanQuery) || strings.HasSuffix(clean, "/"+cleanQuery) {
		return true
	}
	return false
}

func matchPackageSeeds(p *program, pkgSet map[string]bool, target string) []seed {
	var seeds []seed
	for fn, d := range p.funcs {
		if fn == nil || fn.Name() == "init" || strings.HasPrefix(fn.Name(), "init#") {
			continue
		}
		if fn.Pkg != nil && fn.Pkg.Pkg != nil && pkgSet[fn.Pkg.Pkg.Path()] {
			where := fmt.Sprintf("%s:%d", p.rel(d.file), d.start)
			seeds = append(seeds, seed{fn: fn, reason: fmt.Sprintf("in package %q at %s", target, where)})
		}
	}
	sort.Slice(seeds, func(i, j int) bool { return p.name(seeds[i].fn) < p.name(seeds[j].fn) })
	return seeds
}

type queriedStructField struct {
	named     *types.Named
	typeLabel string
	fieldName string
}

// matchSymbolOrFieldSeeds resolves target against:
//  1. Functions and methods (e.g. "DB.GetUser", "(*grpc.BillingServer).PayInvoice")
//  2. Struct fields (e.g. "PayInvoiceRequest.ID", "grpc.CreateInvoiceRequest.AmountCents"),
//     finding both functions that read/write the field AND composite literals that construct
//     the struct while omitting the field (crucial when making a field mandatory!)
//  3. Types, interface methods, constants, and package variables via TypesInfo.Uses.
func matchSymbolOrFieldSeeds(p *program, meta *moduleMeta, query string) []seed {
	byFn := map[*ssa.Function]string{}
	addSeed := func(fn *ssa.Function, reason string) {
		if fn == nil || fn.Name() == "init" || strings.HasPrefix(fn.Name(), "init#") {
			return
		}
		if _, exists := byFn[fn]; !exists {
			byFn[fn] = reason
		}
	}

	// 1. Direct function/method matches.
	for fn, d := range p.funcs {
		if fn == nil {
			continue
		}
		if symbolMatchesQuery(p.name(fn), fn.Name(), query) {
			where := fmt.Sprintf("%s:%d", p.rel(d.file), d.start)
			addSeed(fn, fmt.Sprintf("matched %q at %s", query, where))
		}
	}

	// 2. Type, Struct.Field, Interface.Method, Const, and Var matches across declarations.
	targetObjs := map[types.Object]string{}
	var queriedFields []queriedStructField

	for _, decls := range p.byFile {
		for _, d := range decls {
			for _, o := range d.objs {
				if o == nil || o.Pkg() == nil {
					continue
				}
				qual := meta.pkgQualifier(o.Pkg().Path())
				fullObj := qual + "." + o.Name()
				declWhere := fmt.Sprintf("%s:%d", p.rel(d.file), d.start)

				if tn, isType := o.(*types.TypeName); isType {
					if symbolMatchesQuery(fullObj, tn.Name(), query) {
						for _, eo := range expand([]types.Object{tn}) {
							targetObjs[eo] = fmt.Sprintf("uses %s (%s)", tn.Name(), declWhere)
						}
						continue
					}
					named, _ := tn.Type().(*types.Named)
					switch u := tn.Type().Underlying().(type) {
					case *types.Struct:
						for i := 0; i < u.NumFields(); i++ {
							fl := u.Field(i)
							fullField := fullObj + "." + fl.Name()
							shortField := tn.Name() + "." + fl.Name()
							if symbolMatchesQuery(fullField, shortField, query) {
								targetObjs[fl] = fmt.Sprintf("uses field %s", shortField)
								if named != nil {
									queriedFields = append(queriedFields, queriedStructField{
										named:     named,
										typeLabel: shortField,
										fieldName: fl.Name(),
									})
								}
							}
						}
					case *types.Interface:
						for i := 0; i < u.NumExplicitMethods(); i++ {
							im := u.ExplicitMethod(i)
							fullIM := fullObj + "." + im.Name()
							shortIM := tn.Name() + "." + im.Name()
							if symbolMatchesQuery(fullIM, shortIM, query) {
								targetObjs[im] = fmt.Sprintf("calls interface method %s", shortIM)
							}
						}
					}
					continue
				}

				// Const or Var
				if symbolMatchesQuery(fullObj, o.Name(), query) {
					targetObjs[o] = fmt.Sprintf("uses %s (%s)", o.Name(), declWhere)
				}
			}
		}
	}

	if len(targetObjs) > 0 {
		for _, pkg := range p.pkgs {
			if pkg.TypesInfo == nil {
				continue
			}
			for id, obj := range pkg.TypesInfo.Uses {
				baseReason, ok := targetObjs[obj]
				if !ok {
					continue
				}
				pos := p.fset.Position(id.Pos())
				rf := p.rc.file(pos.Filename)
				if enc := p.enclosingFunc(rf, pos.Line); enc != nil {
					addSeed(enc.fn, fmt.Sprintf("%s at %s:%d", baseReason, p.rel(rf), pos.Line))
				}
			}
		}
	}

	// 3. When a specific struct field T.X is queried (e.g. adjusting mandatory field X on RPC Y),
	// also find composite literals T{...} that construct T while OMITTING field X!
	if len(queriedFields) > 0 {
		for _, pkg := range p.pkgs {
			if pkg.TypesInfo == nil {
				continue
			}
			for _, af := range pkg.Syntax {
				ast.Inspect(af, func(n ast.Node) bool {
					cl, ok := n.(*ast.CompositeLit)
					if !ok {
						return true
					}
					tv, hasType := pkg.TypesInfo.Types[cl]
					if !hasType || tv.Type == nil {
						return true
					}
					litNamed := derefNamed(tv.Type)
					if litNamed == nil {
						return true
					}
					for _, qf := range queriedFields {
						if litNamed != qf.named {
							continue
						}
						if !compositeLitSetsField(cl, qf.named, qf.fieldName) {
							pos := p.fset.Position(cl.Pos())
							rf := p.rc.file(pos.Filename)
							if enc := p.enclosingFunc(rf, pos.Line); enc != nil {
								addSeed(enc.fn, fmt.Sprintf("constructs %s omitting field %s at %s:%d",
									qf.named.Obj().Name(), qf.fieldName, p.rel(rf), pos.Line))
							}
						}
					}
					return true
				})
			}
		}
	}

	var seeds []seed
	for fn, reason := range byFn {
		seeds = append(seeds, seed{fn: fn, reason: reason})
	}
	sort.Slice(seeds, func(i, j int) bool { return p.name(seeds[i].fn) < p.name(seeds[j].fn) })
	return seeds
}

func compositeLitSetsField(cl *ast.CompositeLit, named *types.Named, fieldName string) bool {
	if len(cl.Elts) == 0 {
		return false
	}
	// Keyed composite literal: T{FieldA: v1, FieldB: v2}
	if _, isKV := cl.Elts[0].(*ast.KeyValueExpr); isKV {
		for _, elt := range cl.Elts {
			if kv, ok := elt.(*ast.KeyValueExpr); ok {
				if id, ok := kv.Key.(*ast.Ident); ok && id.Name == fieldName {
					return true
				}
			}
		}
		return false
	}
	// Positional composite literal: T{v1, v2, ...} sets every field if len(Elts) > fieldIndex.
	st, ok := named.Underlying().(*types.Struct)
	if !ok {
		return true
	}
	for i := 0; i < st.NumFields(); i++ {
		if st.Field(i).Name() == fieldName {
			return i < len(cl.Elts)
		}
	}
	return false
}

// BuildDossiers enriches EntryMethods with 1-2 hop forward SSA call-graph
// callees, referenced string constants/SQL/topics, and sibling annotations on
// the same receiver struct.
func BuildDossiers(opts Options, methods []EntryMethod) ([]MethodDossier, error) {
	if len(methods) == 0 {
		return nil, nil
	}
	dir, err := opts.absDir()
	if err != nil {
		return nil, err
	}
	patterns := opts.Patterns
	if len(patterns) == 0 {
		patterns = []string{"./..."}
	}
	meta, err := loadMeta(dir, patterns)
	if err != nil {
		return nil, err
	}

	// Collect sibling tags across all discovered services in those packages.
	disc, err := Discover(opts)
	if err != nil {
		return nil, err
	}
	siblingsByService := map[string]map[string][]string{}
	for _, sg := range disc.Services {
		sibs := map[string][]string{}
		for _, m := range sg.Methods {
			if len(m.Tags) > 0 {
				sibs[m.Method] = m.Tags
			}
		}
		if len(sibs) > 0 {
			siblingsByService[sg.ID] = sibs
		}
	}

	// Load packages owning the selected methods + their transitive module dependencies
	// (plus main packages if present so VTA sees concrete interface wiring!).
	roots := map[string]bool{}
	for _, m := range methods {
		pkgPath := meta.modPath + "/" + m.RelPkg
		if m.RelPkg == "." {
			pkgPath = meta.modPath
		}
		if meta.byPath[pkgPath] != nil {
			roots[pkgPath] = true
		}
	}
	for _, pm := range meta.pkgs {
		if pm.name == "main" {
			roots[pm.pkgPath] = true
		}
	}
	subset := meta.depClosure(roots)

	out := make([]MethodDossier, len(methods))
	for i, m := range methods {
		d := MethodDossier{
			EntryMethod:       m,
			DownstreamCallees: append([]string(nil), m.ASTCallees...),
			LiteralsAndConsts: append([]string(nil), m.Literals...),
		}
		if sibs := siblingsByService[m.ServiceID]; len(sibs) > 0 {
			cp := make(map[string][]string, len(sibs))
			for k, v := range sibs {
				if k != m.Method {
					cp[k] = v
				}
			}
			if len(cp) > 0 {
				d.SiblingTags = cp
			}
		}
		out[i] = d
	}

	if len(subset) == 0 {
		return out, nil
	}
	p, err := loadSubset(meta, sortedKeys(subset))
	if err != nil {
		// Gracefully degrade to AST-level dossier if SSA fails.
		return out, nil
	}
	p.releaseSyntax()

	algo := opts.Algo
	if algo == "" {
		algo = "vta"
	}
	fwd := buildForwardGraph(p, algo)
	byName := map[string]*ssa.Function{}
	for fn := range p.funcs {
		byName[p.name(fn)] = fn
	}

	for i := range out {
		fn := byName[out[i].FuncName]
		if fn == nil {
			continue
		}
		callees, lits := collectForwardContext(p, fwd, fn, 2)
		if len(callees) > 0 {
			out[i].DownstreamCallees = callees
		}
		for _, lit := range lits {
			out[i].LiteralsAndConsts = appendUnique(out[i].LiteralsAndConsts, lit)
		}
	}
	return out, nil
}

func buildForwardGraph(p *program, algo string) map[*ssa.Function][]*ssa.Function {
	fwd := make(map[*ssa.Function][]*ssa.Function, len(p.modFns))
	if algo == "vta" {
		cg := vta.CallGraph(p.modFns, nil)
		for fn, node := range cg.Nodes {
			if fn == nil || len(node.Out) == 0 {
				continue
			}
			seen := map[*ssa.Function]bool{}
			for _, e := range node.Out {
				if e.Callee != nil && e.Callee.Func != nil && p.modFns[e.Callee.Func] && !seen[e.Callee.Func] {
					seen[e.Callee.Func] = true
					fwd[fn] = append(fwd[fn], e.Callee.Func)
				}
			}
		}
		return fwd
	}
	rev := p.buildReverseCHA()
	for callee, callers := range rev {
		for _, caller := range callers {
			fwd[caller] = append(fwd[caller], callee)
		}
	}
	return fwd
}

func collectForwardContext(p *program, fwd map[*ssa.Function][]*ssa.Function, root *ssa.Function, maxDepth int) (callees, lits []string) {
	type qItem struct {
		fn    *ssa.Function
		depth int
	}
	seen := map[*ssa.Function]bool{root: true}
	queue := []qItem{{fn: root, depth: 0}}
	seenName := map[string]bool{}
	seenLit := map[string]bool{}

	harvestLiterals := func(fn *ssa.Function) {
		var buf [10]*ssa.Value
		for _, b := range fn.Blocks {
			for _, instr := range b.Instrs {
				for _, op := range instr.Operands(buf[:0]) {
					if op == nil || *op == nil {
						continue
					}
					switch v := (*op).(type) {
					case *ssa.Const:
						if v.Value != nil && v.Value.Kind() == constant.String {
							s := constant.StringVal(v.Value)
							if isInterestingLiteral(s) && !seenLit[s] && len(lits) < 10 {
								seenLit[s] = true
								if len(s) > 72 {
									s = s[:69] + "..."
								}
								lits = append(lits, s)
							}
						}
					case *ssa.Function:
						// Follow closures created inside this function (such as withTx callbacks)!
						if v.Parent() == fn && !seen[v] {
							seen[v] = true
							queue = append(queue, qItem{fn: v, depth: 0})
						}
					}
				}
			}
		}
	}

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		harvestLiterals(cur.fn)
		if cur.depth >= maxDepth {
			continue
		}
		nexts := expandForwardCallees(fwd, cur.fn)
		for _, callee := range nexts {
			if seen[callee] {
				continue
			}
			seen[callee] = true
			if !isSyntheticWrapper(callee) && callee.Parent() == nil {
				name := p.name(callee)
				if !seenName[name] && len(callees) < 16 {
					seenName[name] = true
					callees = append(callees, name)
				}
			}
			queue = append(queue, qItem{fn: callee, depth: cur.depth + 1})
		}
	}
	sort.Strings(callees)
	return callees, lits
}

func expandForwardCallees(fwd map[*ssa.Function][]*ssa.Function, fn *ssa.Function) []*ssa.Function {
	raw := append([]*ssa.Function(nil), fwd[fn]...)
	var out []*ssa.Function
	seen := map[*ssa.Function]bool{}
	seenWrap := map[*ssa.Function]bool{}
	for len(raw) > 0 {
		c := raw[0]
		raw = raw[1:]
		if c == nil {
			continue
		}
		if isSyntheticWrapper(c) {
			if !seenWrap[c] {
				seenWrap[c] = true
				raw = append(raw, fwd[c]...)
			}
			continue
		}
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	return out
}
