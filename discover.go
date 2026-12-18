package featuretag

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Discovery summarizes a Go module's entry-point packages, service receiver
// groups, exported handler methods, feature tag signals, and searchable symbols.
type Discovery struct {
	Dir            string          `json:"dir"`
	ModulePath     string          `json:"module_path"`
	SuggestedPkgs  []string        `json:"suggested_entry_pkgs"`
	CandidatePkgs  []CandidatePkg  `json:"candidate_pkgs"`
	Services       []ServiceGroup  `json:"services"`
	KnownFeatures  []string        `json:"known_features"`
	FeatureSignals []FeatureSignal `json:"feature_signals"`
	Symbols        []SymbolInfo    `json:"symbols"`
}

// CandidatePkg is a module package evaluated as an entry-point package.
type CandidatePkg struct {
	RelPkg      string   `json:"rel_pkg"`
	InEntryPkgs bool     `json:"in_entry_pkgs"`
	IsCandidate bool     `json:"is_candidate"`
	Score       int      `json:"score"`
	Reasons     []string `json:"reasons"`
	MethodCount int      `json:"method_count"`
	TaggedCount int      `json:"tagged_count"`
}

// ServiceGroup groups exported methods on a single exported receiver struct
// (e.g. grpc.BillingServer or worker.InvoicePaidConsumer).
type ServiceGroup struct {
	ID          string        `json:"id"` // e.g. "grpc.BillingServer"
	RelPkg      string        `json:"rel_pkg"`
	Receiver    string        `json:"receiver"`
	InEntryPkgs bool          `json:"in_entry_pkgs"`
	IsCandidate bool          `json:"is_candidate"`
	Reasons     []string      `json:"reasons"`
	Methods     []EntryMethod `json:"methods"`
}

// AnnotatedCount returns how many methods in g already carry a //featuretag: tag.
func (g ServiceGroup) AnnotatedCount() int {
	n := 0
	for _, m := range g.Methods {
		if len(m.Tags) > 0 {
			n++
		}
	}
	return n
}

// EntryMethod describes one exported method on an exported receiver type.
type EntryMethod struct {
	FuncName   string   `json:"func_name"`  // canonical name, e.g. "(*grpc.BillingServer).PayInvoice"
	ServiceID  string   `json:"service_id"` // e.g. "grpc.BillingServer"
	RelPkg     string   `json:"rel_pkg"`
	Receiver   string   `json:"receiver"`
	PtrRecv    bool     `json:"ptr_recv"`
	Method     string   `json:"method"`
	Signature  string   `json:"signature"`
	Doc        string   `json:"doc"`
	File       string   `json:"file"`       // relative to Options.Dir
	StartLine  int      `json:"start_line"` // includes doc comment
	FuncLine   int      `json:"func_line"`  // line of "func" keyword
	EndLine    int      `json:"end_line"`
	Tags       []string `json:"tags"`
	Tickets    []string `json:"tickets"`
	DocTickets []string `json:"doc_tickets"`
	ASTCallees []string `json:"ast_callees,omitempty"`
	Literals   []string `json:"literals,omitempty"`
}

// FeatureSignal records a feature name hint discovered in the repository.
type FeatureSignal struct {
	Tag    string `json:"tag"`
	Source string `json:"source"` // "features_file", "annotation", "test", "proto"
	Detail string `json:"detail"`
}

// SymbolInfo is a lightweight index entry for any function or method in the module,
// used by the blast-radius explorer's fuzzy finder.
type SymbolInfo struct {
	FuncName string   `json:"func_name"`
	RelPkg   string   `json:"rel_pkg"`
	File     string   `json:"file"`
	Line     int      `json:"line"`
	Tags     []string `json:"tags,omitempty"`
}

var (
	entryPathSegments = map[string]string{
		"grpc":        "path segment 'grpc'",
		"rpc":         "path segment 'rpc'",
		"connect":     "path segment 'connect'",
		"twirp":       "path segment 'twirp'",
		"http":        "path segment 'http'",
		"rest":        "path segment 'rest'",
		"api":         "path segment 'api'",
		"graphql":     "path segment 'graphql'",
		"handler":     "path segment 'handler'",
		"handlers":    "path segment 'handlers'",
		"controller":  "path segment 'controller'",
		"controllers": "path segment 'controllers'",
		"worker":      "path segment 'worker'",
		"workers":     "path segment 'workers'",
		"consumer":    "path segment 'consumer'",
		"consumers":   "path segment 'consumers'",
		"subscriber":  "path segment 'subscriber'",
		"subscribers": "path segment 'subscribers'",
		"cron":        "path segment 'cron'",
		"job":         "path segment 'job'",
		"jobs":        "path segment 'jobs'",
		"webhook":     "path segment 'webhook'",
		"webhooks":    "path segment 'webhooks'",
	}

	entryImportHints = []struct {
		substr string
		reason string
	}{
		{"google.golang.org/grpc", "imports gRPC"},
		{"connectrpc.com/connect", "imports ConnectRPC"},
		{"net/http", "imports net/http"},
		{"github.com/gin-gonic/gin", "imports Gin"},
		{"github.com/labstack/echo", "imports Echo"},
		{"github.com/go-chi/chi", "imports Chi"},
		{"github.com/gofiber/fiber", "imports Fiber"},
		{"github.com/gorilla/mux", "imports Gorilla Mux"},
		{"kafka", "imports Kafka client"},
		{"nats", "imports NATS client"},
		{"pubsub", "imports Pub/Sub client"},
		{"amqp", "imports AMQP/RabbitMQ client"},
		{"robfig/cron", "imports Cron scheduler"},
	}

	receiverSuffixHints = []string{
		"Server", "Handler", "Controller", "Consumer", "Worker",
		"Subscriber", "Processor", "Job", "Cron", "Resolver", "Webhook",
	}

	generatedHeaderRE = regexp.MustCompile(`(?m)^// Code generated .* DO NOT EDIT\.\s*$`)
	requireFeatureRE  = regexp.MustCompile(`\brequireFeature\s*\([^,]+,\s*"([a-z0-9][a-z0-9_-]*)"\s*\)`)
	testDomainFuncRE  = regexp.MustCompile(`(?m)^func\s+Test([A-Z][a-zA-Z0-9]*)_[A-Za-z0-9_]+\s*\(`)
	protoPkgRE        = regexp.MustCompile(`(?m)^\s*package\s+([a-z][a-z0-9_]*)(?:\.[a-z0-9_.]+)?\s*;`)
)

// Discover inspects the module in opts.Dir and returns candidate entry packages,
// grouped services and exported methods, feature tag signals, and module symbols.
func Discover(opts Options) (*Discovery, error) {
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
	knownMap, err := opts.knownFeatures(dir)
	if err != nil && opts.FeaturesFile != "" {
		// During Day-0 discovery, tolerate a missing features file only if default/unset;
		// if explicitly configured and missing, surface the error just like Select/Lint.
		return nil, err
	}

	out := &Discovery{
		Dir:        dir,
		ModulePath: meta.modPath,
	}

	signalSeen := map[string]bool{}
	featureSet := map[string]bool{}
	addSignal := func(tag, source, detail string) {
		if tag == "" || tag == AllFeatures || !tagRE.MatchString(tag) {
			return
		}
		key := source + ":" + tag
		if signalSeen[key] {
			return
		}
		signalSeen[key] = true
		out.FeatureSignals = append(out.FeatureSignals, FeatureSignal{
			Tag:    tag,
			Source: source,
			Detail: detail,
		})
	}

	for tag := range knownMap {
		featureSet[tag] = true
		addSignal(tag, "features_file", opts.FeaturesFile)
	}

	// Scan every module package AST for candidate services, methods, and symbols.
	for _, pm := range meta.pkgs {
		if pm.name == "main" {
			// Index main symbols for blast explorer, but main is never an entry_pkg.
			syms := scanMainSymbols(meta, pm)
			out.Symbols = append(out.Symbols, syms...)
			continue
		}
		relPkg := meta.relPkg(pm.pkgPath)
		inEntry := len(opts.EntryPkgs) > 0 && matchAnyPkg(opts.EntryPkgs, relPkg)

		score, reasons := scorePackage(relPkg, pm.imports, inEntry)
		aliases, parsedFiles, err := parsePkgFiles(meta, pm, inEntry)
		if err != nil {
			return nil, err
		}

		byRecv := map[string]*ServiceGroup{}
		var recvOrder []string
		pkgMethods := 0
		pkgTagged := 0
		hasRecvHint := false
		hasSigHint := false

		qual := meta.pkgQualifier(pm.pkgPath)
		for _, pf := range parsedFiles {
			for _, decl := range pf.file.Decls {
				if gd, isGen := decl.(*ast.GenDecl); isGen && gd.Tok == token.TYPE {
					for _, spec := range gd.Specs {
						ts, ok := spec.(*ast.TypeSpec)
						if !ok || !ts.Name.IsExported() {
							continue
						}
						typeSym := qual + "." + ts.Name.Name
						out.Symbols = append(out.Symbols, SymbolInfo{
							FuncName: typeSym,
							RelPkg:   relPkg,
							File:     pf.rel,
							Line:     pf.fset.Position(ts.Pos()).Line,
						})
						if st, isStruct := ts.Type.(*ast.StructType); isStruct && st.Fields != nil {
							for _, fl := range st.Fields.List {
								for _, nm := range fl.Names {
									if nm.IsExported() {
										out.Symbols = append(out.Symbols, SymbolInfo{
											FuncName: typeSym + "." + nm.Name,
											RelPkg:   relPkg,
											File:     pf.rel,
											Line:     pf.fset.Position(nm.Pos()).Line,
										})
									}
								}
							}
						}
					}
					continue
				}
				fd, ok := decl.(*ast.FuncDecl)
				if !ok || fd.Name.Name == "_" {
					continue
				}
				fnName := astFuncName(qual, fd, aliases)
				ann := parseAnnotation(fd.Doc)
				for _, t := range ann.tags {
					if t != AllFeatures {
						featureSet[t] = true
						addSignal(t, "annotation", fnName)
					}
				}
				funcLine := pf.fset.Position(fd.Pos()).Line
				out.Symbols = append(out.Symbols, SymbolInfo{
					FuncName: fnName,
					RelPkg:   relPkg,
					File:     pf.rel,
					Line:     funcLine,
					Tags:     ann.tags,
				})

				// Entry methods are exported methods on exported receivers.
				if fd.Recv == nil || !fd.Name.IsExported() || !astReceiverExported(fd, aliases) {
					continue
				}
				if !inEntry && strings.HasPrefix(fd.Name.Name, "MustEmbedUnimplemented") {
					continue
				}
				ptr, recvName, ok := astRecvBase(fd, aliases)
				if !ok {
					continue
				}
				pkgMethods++
				if len(ann.tags) > 0 {
					pkgTagged++
				}
				if hasReceiverSuffix(recvName) {
					hasRecvHint = true
				}
				if looksLikeHandlerSig(fd.Type) {
					hasSigHint = true
				}

				sg := byRecv[recvName]
				if sg == nil {
					serviceID := relPkg + "." + recvName
					if relPkg == "." {
						serviceID = recvName
					}
					sg = &ServiceGroup{
						ID:          serviceID,
						RelPkg:      relPkg,
						Receiver:    recvName,
						InEntryPkgs: inEntry,
					}
					byRecv[recvName] = sg
					recvOrder = append(recvOrder, recvName)
				}

				startPos := fd.Pos()
				if fd.Doc != nil {
					startPos = fd.Doc.Pos()
				}
				callees, literals := extractASTBodyHints(fd.Body)
				docText, docTickets := cleanDocAndTickets(fd.Doc)

				sg.Methods = append(sg.Methods, EntryMethod{
					FuncName:   fnName,
					ServiceID:  sg.ID,
					RelPkg:     relPkg,
					Receiver:   recvName,
					PtrRecv:    ptr,
					Method:     fd.Name.Name,
					Signature:  formatFuncSignature(fd),
					Doc:        docText,
					File:       pf.rel,
					StartLine:  pf.fset.Position(startPos).Line,
					FuncLine:   funcLine,
					EndLine:    pf.fset.Position(fd.End()).Line,
					Tags:       ann.tags,
					Tickets:    ann.tickets,
					DocTickets: docTickets,
					ASTCallees: callees,
					Literals:   literals,
				})
			}
		}

		if pkgMethods == 0 {
			continue
		}
		if pkgTagged > 0 {
			score += 4
			reasons = appendUnique(reasons, "contains //featuretag: annotations")
		}
		if hasRecvHint {
			score += 2
			reasons = appendUnique(reasons, "service/handler receiver naming")
		}
		if hasSigHint {
			score += 2
			reasons = appendUnique(reasons, "RPC/HTTP/consumer method signatures")
		}
		// Reverse-dep check: true boundary packages rarely have internal non-main importers.
		nonMainImporters := 0
		for _, impPkgPath := range meta.revDeps[pm.pkgPath] {
			if impPM := meta.byPath[impPkgPath]; impPM != nil && impPM.name != "main" {
				nonMainImporters++
			}
		}
		if nonMainImporters == 0 {
			score++
			reasons = appendUnique(reasons, "top-level boundary package (only imported by main/tests)")
		}

		isCandidate := inEntry || score >= 3
		out.CandidatePkgs = append(out.CandidatePkgs, CandidatePkg{
			RelPkg:      relPkg,
			InEntryPkgs: inEntry,
			IsCandidate: isCandidate,
			Score:       score,
			Reasons:     reasons,
			MethodCount: pkgMethods,
			TaggedCount: pkgTagged,
		})

		sort.Strings(recvOrder)
		for _, recvName := range recvOrder {
			sg := byRecv[recvName]
			sg.IsCandidate = isCandidate || hasReceiverSuffix(recvName)
			sg.Reasons = reasons
			sort.Slice(sg.Methods, func(i, j int) bool {
				return sg.Methods[i].Method < sg.Methods[j].Method
			})
			// Include in Services if configured in entry_pkgs, or if we are discovering
			// candidates (either no entry_pkgs configured yet or package/struct looks like a handler).
			if inEntry || len(opts.EntryPkgs) == 0 && sg.IsCandidate || pkgTagged > 0 {
				out.Services = append(out.Services, *sg)
			}
		}
	}

	// Fallback: if neither entry_pkgs nor heuristics matched any service, expose all
	// discovered services with exported receiver methods so the user can still pick any struct.
	if len(out.Services) == 0 && len(out.CandidatePkgs) > 0 {
		out.Services, _ = collectAllServicesFallback(meta)
	}

	sort.Slice(out.CandidatePkgs, func(i, j int) bool {
		if out.CandidatePkgs[i].InEntryPkgs != out.CandidatePkgs[j].InEntryPkgs {
			return out.CandidatePkgs[i].InEntryPkgs
		}
		if out.CandidatePkgs[i].Score != out.CandidatePkgs[j].Score {
			return out.CandidatePkgs[i].Score > out.CandidatePkgs[j].Score
		}
		return out.CandidatePkgs[i].RelPkg < out.CandidatePkgs[j].RelPkg
	})
	for _, cp := range out.CandidatePkgs {
		if cp.IsCandidate {
			out.SuggestedPkgs = append(out.SuggestedPkgs, cp.RelPkg)
		}
	}
	sort.Strings(out.SuggestedPkgs)

	sort.Slice(out.Services, func(i, j int) bool {
		if out.Services[i].RelPkg != out.Services[j].RelPkg {
			return out.Services[i].RelPkg < out.Services[j].RelPkg
		}
		return out.Services[i].Receiver < out.Services[j].Receiver
	})
	sort.Slice(out.Symbols, func(i, j int) bool {
		return out.Symbols[i].FuncName < out.Symbols[j].FuncName
	})

	// Scan test and .proto files in dir for additional Day-0 feature signals.
	scanRepoFeatureSignals(dir, addSignal)

	for _, sig := range out.FeatureSignals {
		if sig.Source == "features_file" || sig.Source == "annotation" {
			featureSet[sig.Tag] = true
		}
	}
	// If no features_file or annotations exist yet, seed KnownFeatures from test/proto signals.
	if len(featureSet) == 0 {
		for _, sig := range out.FeatureSignals {
			featureSet[sig.Tag] = true
		}
	}
	out.KnownFeatures = sortedKeys(featureSet)
	return out, nil
}

type discParsedFile struct {
	fset *token.FileSet
	file *ast.File
	rel  string
}

func parsePkgFiles(meta *moduleMeta, pm *pkgMeta, includeGenerated bool) (map[string]string, []discParsedFile, error) {
	var aliases map[string]string
	var files []discParsedFile
	for _, filePath := range pm.files {
		if !includeGenerated && strings.HasSuffix(filePath, ".pb.go") {
			continue
		}
		src, err := os.ReadFile(filePath)
		if err != nil {
			return nil, nil, err
		}
		if !includeGenerated && generatedHeaderRE.Match(src) {
			continue
		}
		fset := token.NewFileSet()
		af, err := parser.ParseFile(fset, filePath, src, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			return nil, nil, err
		}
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
		files = append(files, discParsedFile{fset: fset, file: af, rel: meta.rel(filePath)})
	}
	return aliases, files, nil
}

func scanMainSymbols(meta *moduleMeta, pm *pkgMeta) []SymbolInfo {
	var syms []SymbolInfo
	qual := meta.pkgQualifier(pm.pkgPath)
	relPkg := meta.relPkg(pm.pkgPath)
	for _, filePath := range pm.files {
		src, err := os.ReadFile(filePath)
		if err != nil {
			continue
		}
		fset := token.NewFileSet()
		af, err := parser.ParseFile(fset, filePath, src, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			continue
		}
		rel := meta.rel(filePath)
		for _, d := range af.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Name.Name == "_" {
				continue
			}
			ann := parseAnnotation(fd.Doc)
			syms = append(syms, SymbolInfo{
				FuncName: astFuncName(qual, fd, nil),
				RelPkg:   relPkg,
				File:     rel,
				Line:     fset.Position(fd.Pos()).Line,
				Tags:     ann.tags,
			})
		}
	}
	return syms
}

func collectAllServicesFallback(meta *moduleMeta) ([]ServiceGroup, error) {
	var groups []ServiceGroup
	for _, pm := range meta.pkgs {
		if pm.name == "main" {
			continue
		}
		relPkg := meta.relPkg(pm.pkgPath)
		qual := meta.pkgQualifier(pm.pkgPath)
		aliases, parsedFiles, err := parsePkgFiles(meta, pm, false)
		if err != nil {
			return nil, err
		}
		byRecv := map[string]*ServiceGroup{}
		var order []string
		for _, pf := range parsedFiles {
			for _, d := range pf.file.Decls {
				fd, ok := d.(*ast.FuncDecl)
				if !ok || fd.Recv == nil || !fd.Name.IsExported() || !astReceiverExported(fd, aliases) {
					continue
				}
				ptr, recvName, ok := astRecvBase(fd, aliases)
				if !ok {
					continue
				}
				sg := byRecv[recvName]
				if sg == nil {
					id := relPkg + "." + recvName
					if relPkg == "." {
						id = recvName
					}
					sg = &ServiceGroup{ID: id, RelPkg: relPkg, Receiver: recvName}
					byRecv[recvName] = sg
					order = append(order, recvName)
				}
				startPos := fd.Pos()
				if fd.Doc != nil {
					startPos = fd.Doc.Pos()
				}
				ann := parseAnnotation(fd.Doc)
				callees, literals := extractASTBodyHints(fd.Body)
				docText, docTickets := cleanDocAndTickets(fd.Doc)
				sg.Methods = append(sg.Methods, EntryMethod{
					FuncName:   astFuncName(qual, fd, aliases),
					ServiceID:  sg.ID,
					RelPkg:     relPkg,
					Receiver:   recvName,
					PtrRecv:    ptr,
					Method:     fd.Name.Name,
					Signature:  formatFuncSignature(fd),
					Doc:        docText,
					File:       pf.rel,
					StartLine:  pf.fset.Position(startPos).Line,
					FuncLine:   pf.fset.Position(fd.Pos()).Line,
					EndLine:    pf.fset.Position(fd.End()).Line,
					Tags:       ann.tags,
					Tickets:    ann.tickets,
					DocTickets: docTickets,
					ASTCallees: callees,
					Literals:   literals,
				})
			}
		}
		sort.Strings(order)
		for _, r := range order {
			groups = append(groups, *byRecv[r])
		}
	}
	return groups, nil
}

func scorePackage(relPkg string, imports []string, inEntry bool) (int, []string) {
	score := 0
	var reasons []string
	if inEntry {
		score += 10
		reasons = append(reasons, "configured in entry_pkgs")
	}
	for _, seg := range strings.Split(relPkg, "/") {
		if reason, ok := entryPathSegments[strings.ToLower(seg)]; ok {
			score += 3
			reasons = appendUnique(reasons, reason)
		}
	}
	for _, imp := range imports {
		for _, hint := range entryImportHints {
			if strings.Contains(imp, hint.substr) {
				score += 2
				reasons = appendUnique(reasons, hint.reason)
			}
		}
	}
	return score, reasons
}

func hasReceiverSuffix(recv string) bool {
	for _, suf := range receiverSuffixHints {
		if strings.HasSuffix(recv, suf) {
			return true
		}
	}
	return false
}

func looksLikeHandlerSig(ft *ast.FuncType) bool {
	if ft == nil || ft.Params == nil || len(ft.Params.List) == 0 {
		return false
	}
	var buf bytes.Buffer
	_ = format.Node(&buf, token.NewFileSet(), ft)
	sig := buf.String()
	if strings.Contains(sig, "http.ResponseWriter") || strings.Contains(sig, "*http.Request") {
		return true
	}
	if strings.Contains(sig, "context.Context") && (ft.Results != nil && len(ft.Results.List) > 0) {
		return true
	}
	return false
}

func formatFuncSignature(fd *ast.FuncDecl) string {
	cpy := *fd
	cpy.Doc = nil
	cpy.Body = nil
	var buf bytes.Buffer
	if err := format.Node(&buf, token.NewFileSet(), &cpy); err != nil {
		return fd.Name.Name
	}
	return strings.TrimSpace(buf.String())
}

func cleanDocAndTickets(doc *ast.CommentGroup) (string, []string) {
	if doc == nil {
		return "", nil
	}
	var lines []string
	var tickets []string
	seen := map[string]bool{}
	for _, c := range doc.List {
		for _, tk := range ticketRE.FindAllString(c.Text, -1) {
			if !seen[tk] {
				seen[tk] = true
				tickets = append(tickets, tk)
			}
		}
		if strings.HasPrefix(c.Text, Directive) || spaced(c.Text) {
			continue
		}
		txt := strings.TrimSpace(strings.TrimPrefix(c.Text, "//"))
		if txt != "" {
			lines = append(lines, txt)
		}
	}
	return strings.Join(lines, " "), tickets
}

func extractASTBodyHints(body *ast.BlockStmt) (callees, literals []string) {
	if body == nil {
		return nil, nil
	}
	seenCall := map[string]bool{}
	seenLit := map[string]bool{}
	ast.Inspect(body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.CallExpr:
			name := renderCallTarget(x.Fun)
			if name != "" && !isTrivialCall(name) && !seenCall[name] && len(callees) < 12 {
				seenCall[name] = true
				callees = append(callees, name)
			}
		case *ast.BasicLit:
			if x.Kind == token.STRING && len(x.Value) >= 5 && len(literals) < 8 {
				val := strings.Trim(x.Value, "`\"")
				if isInterestingLiteral(val) && !seenLit[val] {
					seenLit[val] = true
					if len(val) > 64 {
						val = val[:61] + "..."
					}
					literals = append(literals, val)
				}
			}
		}
		return true
	})
	return callees, literals
}

func renderCallTarget(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		left := renderCallTarget(e.X)
		if left == "" {
			return e.Sel.Name
		}
		return left + "." + e.Sel.Name
	default:
		return ""
	}
}

func isTrivialCall(name string) bool {
	switch name {
	case "len", "cap", "make", "new", "append", "copy", "delete", "close", "panic",
		"fmt.Errorf", "fmt.Sprintf", "errors.New", "errors.Is", "errors.As",
		"strings.TrimSpace", "strconv.ParseInt", "strconv.Itoa", "strconv.FormatInt":
		return true
	}
	return false
}

func isInterestingLiteral(s string) bool {
	s = strings.TrimSpace(s)
	if len(s) < 3 || strings.HasPrefix(s, "%") {
		return false
	}
	upper := strings.ToUpper(s)
	for _, kw := range []string{"SELECT ", "INSERT ", "UPDATE ", "DELETE ", " HTTP", "/V1/", "/API/", "."} {
		if strings.Contains(upper, kw) {
			return true
		}
	}
	return strings.HasPrefix(s, "/") && len(s) > 2
}

func scanRepoFeatureSignals(dir string, addSignal func(tag, source, detail string)) {
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if name == "vendor" || name == "node_modules" || (strings.HasPrefix(name, ".") && path != dir) {
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		rel, relErr := filepath.Rel(dir, path)
		if relErr != nil {
			rel = name
		}
		rel = filepath.ToSlash(rel)

		switch {
		case strings.HasSuffix(name, "_test.go"):
			data, readErr := os.ReadFile(path)
			if readErr != nil {
				return nil
			}
			for _, m := range requireFeatureRE.FindAllSubmatch(data, -1) {
				addSignal(string(m[1]), "test", fmt.Sprintf("requireFeature in %s", rel))
			}
			for _, m := range testDomainFuncRE.FindAllSubmatch(data, -1) {
				tag := strings.ToLower(string(m[1]))
				if len(tag) >= 3 && tag != "select" && tag != "lint" && tag != "all" {
					addSignal(tag, "test", fmt.Sprintf("Test%s_* in %s", string(m[1]), rel))
				}
			}
		case strings.HasSuffix(name, ".proto"):
			data, readErr := os.ReadFile(path)
			if readErr != nil {
				return nil
			}
			if m := protoPkgRE.FindSubmatch(data); m != nil {
				addSignal(strings.ToLower(string(m[1])), "proto", fmt.Sprintf("proto package in %s", rel))
			}
		}
		return nil
	})
}

func appendUnique(list []string, s string) []string {
	if !contains(list, s) {
		return append(list, s)
	}
	return list
}
