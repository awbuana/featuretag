package featuretag

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"gopkg.in/yaml.v3"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var strictTicketRE = regexp.MustCompile(`^[A-Z][A-Z0-9_]+-[0-9]+$`)

// AnnotationPatch describes a deterministic //featuretag: update on one function.
type AnnotationPatch struct {
	File                string   `json:"file"`      // relative to Options.Dir (or absolute)
	FuncName            string   `json:"func_name"` // canonical name, e.g. "(*grpc.BillingServer).PayInvoice"
	Receiver            string   `json:"receiver,omitempty"`
	Method              string   `json:"method,omitempty"`
	FuncLine            int      `json:"func_line,omitempty"`
	Tags                []string `json:"tags"`
	Tickets             []string `json:"tickets,omitempty"`
	Note                string   `json:"note,omitempty"`
	MergeExisting       bool     `json:"merge_existing,omitempty"`
	KeepExistingTickets bool     `json:"keep_existing_tickets,omitempty"`
}

// FilePatchPreview holds the in-memory result and unified diff preview for one patched Go file.
type FilePatchPreview struct {
	File       string   `json:"file"` // relative to dir
	AbsPath    string   `json:"-"`
	Applied    []string `json:"applied_funcs"`
	Changed    bool     `json:"changed"`
	Unified    string   `json:"diff"`
	NewContent []byte   `json:"-"`
}

// ConfigInit holds settings written to .featuretag.yml by WriteConfigFile.
type ConfigInit struct {
	EntryPkgs     []string
	RequireTicket bool
	AllOn         []string
	Features      []string
	Agent         string
	Patterns      []string
	Ignore        []string
	Algo          string
	FailOpen      *bool
}

var goDirectiveLineRE = regexp.MustCompile(`^//[a-z0-9]+:`)

// FormatDirective validates tags and tickets and formats a canonical
// //featuretag: line with no space after "//".
func FormatDirective(tags, tickets []string, note string) (string, error) {
	var cleanTags []string
	seenTag := map[string]bool{}
	for _, raw := range tags {
		for _, part := range strings.Split(raw, ",") {
			t := strings.TrimSpace(part)
			if t == "" {
				continue
			}
			if !tagRE.MatchString(t) {
				return "", fmt.Errorf("invalid tag %q: use lowercase letters, digits, - and _ (starting with a-z or 0-9)", t)
			}
			if !seenTag[t] {
				seenTag[t] = true
				cleanTags = append(cleanTags, t)
			}
		}
	}
	if len(cleanTags) == 0 {
		return "", fmt.Errorf("at least one feature tag is required")
	}

	var cleanTickets []string
	seenTicket := map[string]bool{}
	for _, raw := range tickets {
		for _, tk := range ticketRE.FindAllString(strings.ToUpper(strings.TrimSpace(raw)), -1) {
			if !strictTicketRE.MatchString(tk) {
				continue
			}
			if !seenTicket[tk] {
				seenTicket[tk] = true
				cleanTickets = append(cleanTickets, tk)
			}
		}
	}

	line := Directive + strings.Join(cleanTags, ",")
	var tailParts []string
	if len(cleanTickets) > 0 {
		tailParts = append(tailParts, strings.Join(cleanTickets, " "))
	}
	if cleanNote := strings.TrimSpace(note); cleanNote != "" {
		tailParts = append(tailParts, cleanNote)
	}
	if len(tailParts) > 0 {
		line += " // " + strings.Join(tailParts, " ")
	}

	if _, _, prob := parseTags(strings.TrimPrefix(line, Directive)); prob != "" {
		return "", fmt.Errorf("generated directive %q failed validation: %s", line, prob)
	}
	return line, nil
}

// PreviewPatches computes minimal line-level edits for patches without writing
// to disk, returning unified diffs and updated file buffers.
func PreviewPatches(dir string, patches []AnnotationPatch) ([]FilePatchPreview, error) {
	if len(patches) == 0 {
		return nil, nil
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	absDir = realPath(absDir)

	byFile := map[string][]AnnotationPatch{}
	var fileOrder []string
	for _, p := range patches {
		if strings.TrimSpace(p.File) == "" {
			return nil, fmt.Errorf("patch for %q missing file path", p.FuncName)
		}
		abs := p.File
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(absDir, p.File)
		}
		abs = realPath(abs)
		if _, ok := byFile[abs]; !ok {
			fileOrder = append(fileOrder, abs)
		}
		byFile[abs] = append(byFile[abs], p)
	}
	sort.Strings(fileOrder)

	var previews []FilePatchPreview
	for _, absFile := range fileOrder {
		prev, patchErr := previewSingleFile(absDir, absFile, byFile[absFile])
		if patchErr != nil {
			return nil, patchErr
		}
		previews = append(previews, prev)
	}
	return previews, nil
}

// ApplyPatches validates and writes all patches atomically to disk.
func ApplyPatches(dir string, patches []AnnotationPatch) ([]FilePatchPreview, error) {
	previews, err := PreviewPatches(dir, patches)
	if err != nil {
		return nil, err
	}
	for _, prev := range previews {
		if !prev.Changed {
			continue
		}
		info, statErr := os.Stat(prev.AbsPath)
		mode := os.FileMode(0o644)
		if statErr == nil {
			mode = info.Mode()
		}
		tmp := prev.AbsPath + ".featuretag.tmp"
		if err := os.WriteFile(tmp, prev.NewContent, mode); err != nil {
			return nil, err
		}
		if err := os.Rename(tmp, prev.AbsPath); err != nil {
			_ = os.Remove(tmp)
			return nil, err
		}
	}
	return previews, nil
}

type resolvedEdit struct {
	fd       *ast.FuncDecl
	funcLine int
	patch    AnnotationPatch
	fnLabel  string
}

func previewSingleFile(absDir, absFile string, filePatches []AnnotationPatch) (FilePatchPreview, error) {
	relFile := absFile
	if r, err := filepath.Rel(absDir, absFile); err == nil {
		relFile = filepath.ToSlash(r)
	}
	src, err := os.ReadFile(absFile)
	if err != nil {
		return FilePatchPreview{}, err
	}
	aliases := loadSameDirTypeAliases(filepath.Dir(absFile))

	fset := token.NewFileSet()
	af, err := parser.ParseFile(fset, absFile, src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return FilePatchPreview{}, err
	}

	var decls []*ast.FuncDecl
	for _, d := range af.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Name.Name != "_" {
			decls = append(decls, fd)
		}
	}

	usedDecl := map[*ast.FuncDecl]bool{}
	var edits []resolvedEdit
	for _, p := range filePatches {
		fd, label := findMatchingFuncDecl(fset, af.Name.Name, relFile, decls, aliases, p, usedDecl)
		if fd == nil {
			target := p.FuncName
			if target == "" {
				target = p.Method
			}
			return FilePatchPreview{}, fmt.Errorf("%s: function %q not found", relFile, target)
		}
		usedDecl[fd] = true
		edits = append(edits, resolvedEdit{
			fd:       fd,
			funcLine: fset.Position(fd.Pos()).Line,
			patch:    p,
			fnLabel:  label,
		})
	}

	// Sort bottom-to-top so splicing lines never invalidates earlier AST line numbers.
	sort.Slice(edits, func(i, j int) bool {
		return edits[i].funcLine > edits[j].funcLine
	})

	lineEnding := "\n"
	text := string(src)
	if strings.Contains(text, "\r\n") {
		lineEnding = "\r\n"
		text = strings.ReplaceAll(text, "\r\n", "\n")
	}
	hasTrailingNewline := strings.HasSuffix(text, "\n")
	if hasTrailingNewline {
		text = strings.TrimSuffix(text, "\n")
	}
	origLines := strings.Split(text, "\n")
	lines := append([]string(nil), origLines...)

	applied := make([]string, 0, len(edits))
	for _, e := range edits {
		updated, err := spliceFuncAnnotation(fset, lines, e.fd, e.patch)
		if err != nil {
			return FilePatchPreview{}, fmt.Errorf("%s (%s): %w", relFile, e.fnLabel, err)
		}
		lines = updated
		applied = append(applied, e.fnLabel)
	}
	// Reverse applied back into top-to-bottom source order.
	for i, j := 0, len(applied)-1; i < j; i, j = i+1, j-1 {
		applied[i], applied[j] = applied[j], applied[i]
	}

	newBody := strings.Join(lines, lineEnding)
	if hasTrailingNewline {
		newBody += lineEnding
	}
	newBytes := []byte(newBody)
	changed := string(src) != string(newBytes)

	var unified string
	if changed {
		unified = renderUnifiedLineDiff(relFile, origLines, lines)
	}
	return FilePatchPreview{
		File:       relFile,
		AbsPath:    absFile,
		Applied:    applied,
		Changed:    changed,
		Unified:    unified,
		NewContent: newBytes,
	}, nil
}

func spliceFuncAnnotation(fset *token.FileSet, lines []string, fd *ast.FuncDecl, p AnnotationPatch) ([]string, error) {
	existing := parseAnnotation(fd.Doc)

	tags := append([]string(nil), p.Tags...)
	tickets := append([]string(nil), p.Tickets...)
	if p.MergeExisting {
		tags = append(append([]string(nil), existing.tags...), tags...)
		tickets = append(append([]string(nil), existing.tickets...), tickets...)
	} else if p.KeepExistingTickets && len(tickets) == 0 && len(existing.tickets) > 0 {
		tickets = append([]string(nil), existing.tickets...)
	}

	directiveLine, err := FormatDirective(tags, tickets, p.Note)
	if err != nil {
		return nil, err
	}

	funcIdx := fset.Position(fd.Pos()).Line - 1
	if funcIdx < 0 || funcIdx >= len(lines) {
		return nil, fmt.Errorf("func line %d out of range", funcIdx+1)
	}
	indent := leadingWhitespace(lines[funcIdx])

	// Case 1: Function has no doc comment yet.
	if fd.Doc == nil || len(fd.Doc.List) == 0 {
		return insertLinesAt(lines, funcIdx, []string{indent + directiveLine}), nil
	}

	// Check for existing //featuretag: or malformed "// featuretag:" lines in fd.Doc.
	var directiveIdxs []int
	for _, c := range fd.Doc.List {
		if strings.HasPrefix(c.Text, Directive) || spaced(c.Text) {
			idx := fset.Position(c.Pos()).Line - 1
			if idx >= 0 && idx < len(lines) {
				directiveIdxs = append(directiveIdxs, idx)
			}
		}
	}

	// Case 3: Replace existing directive line(s) in place.
	if len(directiveIdxs) > 0 {
		firstIdx := directiveIdxs[0]
		lineIndent := leadingWhitespace(lines[firstIdx])
		lines[firstIdx] = lineIndent + directiveLine
		// Remove any extra directive lines bottom-to-top.
		for i := len(directiveIdxs) - 1; i >= 1; i-- {
			rm := directiveIdxs[i]
			lines = append(lines[:rm], lines[rm+1:]...)
		}
		return lines, nil
	}

	// Case 2: Existing doc comment without a //featuretag: line.
	lastComment := fd.Doc.List[len(fd.Doc.List)-1]
	lastIdx := fset.Position(lastComment.End()).Line - 1
	if lastIdx < 0 || lastIdx >= len(lines) {
		lastIdx = funcIdx - 1
	}
	docIndent := leadingWhitespace(lines[lastIdx])
	trimmedLast := strings.TrimSpace(lastComment.Text)
	if trimmedLast == "//" || goDirectiveLineRE.MatchString(trimmedLast) {
		return insertLinesAt(lines, lastIdx+1, []string{docIndent + directiveLine}), nil
	}
	return insertLinesAt(lines, lastIdx+1, []string{docIndent + "//", docIndent + directiveLine}), nil
}

func insertLinesAt(lines []string, idx int, add []string) []string {
	out := make([]string, 0, len(lines)+len(add))
	out = append(out, lines[:idx]...)
	out = append(out, add...)
	out = append(out, lines[idx:]...)
	return out
}

func leadingWhitespace(s string) string {
	i := 0
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	return s[:i]
}

func findMatchingFuncDecl(
	fset *token.FileSet,
	pkgName string,
	relFile string,
	decls []*ast.FuncDecl,
	aliases map[string]string,
	p AnnotationPatch,
	used map[*ast.FuncDecl]bool,
) (*ast.FuncDecl, string) {
	pkgDir := filepath.ToSlash(filepath.Dir(relFile))
	if pkgDir == "." {
		pkgDir = pkgName
	}

	for _, fd := range decls {
		if used[fd] {
			continue
		}
		fullQualName := astFuncName(pkgDir, fd, aliases)
		shortQualName := astFuncName(pkgName, fd, aliases)
		_, recvName, _ := astRecvBase(fd, aliases)

		if p.FuncName != "" && (p.FuncName == fullQualName || p.FuncName == shortQualName || symbolMatchesQuery(fullQualName, fd.Name.Name, p.FuncName)) {
			// If Method or Receiver were also specified, verify they agree.
			if p.Method != "" && p.Method != fd.Name.Name {
				continue
			}
			if p.Receiver != "" && p.Receiver != recvName {
				continue
			}
			return fd, fullQualName
		}
		if p.FuncName == "" && p.Method != "" && fd.Name.Name == p.Method {
			if p.Receiver == "" || p.Receiver == recvName {
				return fd, fullQualName
			}
		}
		if p.FuncName == "" && p.Method == "" && p.FuncLine > 0 && fset.Position(fd.Pos()).Line == p.FuncLine {
			return fd, fullQualName
		}
	}
	return nil, ""
}

func loadSameDirTypeAliases(dirPath string) map[string]string {
	entries, err := os.ReadDir(dirPath)
	if err != nil {
		return nil
	}
	var aliases map[string]string
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".go") || strings.HasSuffix(ent.Name(), "_test.go") {
			continue
		}
		p := filepath.Join(dirPath, ent.Name())
		fset := token.NewFileSet()
		af, parseErr := parser.ParseFile(fset, p, nil, parser.SkipObjectResolution)
		if parseErr != nil {
			continue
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
	}
	return aliases
}

// renderUnifiedLineDiff generates a compact unified diff with 2 lines of context.
func renderUnifiedLineDiff(relFile string, oldLines, newLines []string) string {
	// Common prefix and suffix trimming per hunk using simple Myers/LCS on small files.
	ops := diffLines(oldLines, newLines)
	type editLine struct {
		kind byte // ' ', '-', '+'
		text string
		oldN int
		newN int
	}
	var stream []editLine
	oldN, newN := 1, 1
	for _, op := range ops {
		switch op.kind {
		case ' ':
			stream = append(stream, editLine{' ', op.text, oldN, newN})
			oldN++
			newN++
		case '-':
			stream = append(stream, editLine{'-', op.text, oldN, 0})
			oldN++
		case '+':
			stream = append(stream, editLine{'+', op.text, 0, newN})
			newN++
		}
	}

	const ctx = 2
	var b strings.Builder
	fmt.Fprintf(&b, "--- a/%s\n+++ b/%s\n", relFile, relFile)

	i := 0
	for i < len(stream) {
		if stream[i].kind == ' ' {
			i++
			continue
		}
		start := i - ctx
		if start < 0 {
			start = 0
		}
		end := i
		for end < len(stream) {
			if stream[end].kind != ' ' {
				end++
				continue
			}
			// Peek ahead up to 2*ctx to merge adjacent hunks.
			nextChange := -1
			for k := end; k < len(stream) && k <= end+2*ctx; k++ {
				if stream[k].kind != ' ' {
					nextChange = k
					break
				}
			}
			if nextChange >= 0 {
				end = nextChange + 1
			} else {
				break
			}
		}
		stop := end + ctx
		if stop > len(stream) {
			stop = len(stream)
		}

		oldStart, oldCount := 0, 0
		newStart, newCount := 0, 0
		for k := start; k < stop; k++ {
			if stream[k].kind != '+' {
				if oldStart == 0 {
					oldStart = stream[k].oldN
				}
				oldCount++
			}
			if stream[k].kind != '-' {
				if newStart == 0 {
					newStart = stream[k].newN
				}
				newCount++
			}
		}
		if oldStart == 0 {
			oldStart = 1
		}
		if newStart == 0 {
			newStart = 1
		}
		fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", oldStart, oldCount, newStart, newCount)
		for k := start; k < stop; k++ {
			fmt.Fprintf(&b, "%c%s\n", stream[k].kind, stream[k].text)
		}
		i = stop
	}
	return b.String()
}

type diffOp struct {
	kind byte
	text string
}

func diffLines(a, b []string) []diffOp {
	// Trim identical prefix & suffix first so DP stays tiny even on huge Go files.
	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		prefix++
	}
	suffix := 0
	for prefix+suffix < len(a) && prefix+suffix < len(b) && a[len(a)-1-suffix] == b[len(b)-1-suffix] {
		suffix++
	}

	var ops []diffOp
	for i := 0; i < prefix; i++ {
		ops = append(ops, diffOp{' ', a[i]})
	}

	midA := a[prefix : len(a)-suffix]
	midB := b[prefix : len(b)-suffix]
	m, n := len(midA), len(midB)
	if m*n > 250_000 {
		for _, line := range midA {
			ops = append(ops, diffOp{'-', line})
		}
		for _, line := range midB {
			ops = append(ops, diffOp{'+', line})
		}
	} else {
		dp := make([][]int, m+1)
		for i := range dp {
			dp[i] = make([]int, n+1)
		}
		for i := m - 1; i >= 0; i-- {
			for j := n - 1; j >= 0; j-- {
				if midA[i] == midB[j] {
					dp[i][j] = dp[i+1][j+1] + 1
				} else if dp[i+1][j] >= dp[i][j+1] {
					dp[i][j] = dp[i+1][j]
				} else {
					dp[i][j] = dp[i][j+1]
				}
			}
		}
		i, j := 0, 0
		for i < m && j < n {
			if midA[i] == midB[j] {
				ops = append(ops, diffOp{' ', midA[i]})
				i++
				j++
			} else if dp[i+1][j] >= dp[i][j+1] {
				ops = append(ops, diffOp{'-', midA[i]})
				i++
			} else {
				ops = append(ops, diffOp{'+', midB[j]})
				j++
			}
		}
		for ; i < m; i++ {
			ops = append(ops, diffOp{'-', midA[i]})
		}
		for ; j < n; j++ {
			ops = append(ops, diffOp{'+', midB[j]})
		}
	}

	for i := len(a) - suffix; i < len(a); i++ {
		ops = append(ops, diffOp{' ', a[i]})
	}
	return ops
}

// SetConfig sets one key of an existing configuration file, keeping the rest of
// the file and its comments.
func SetConfig(dir, relFile, key string, value any) error {
	if relFile == "" {
		relFile = ConfigFile
	}
	target := relFile
	if !filepath.IsAbs(target) {
		target = filepath.Join(dir, relFile)
	}
	data, err := os.ReadFile(target)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("%s: %w", relFile, err)
	}
	if len(doc.Content) == 0 {
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode}}}
	}
	root := doc.Content[0]
	var val yaml.Node
	if err := val.Encode(value); err != nil {
		return err
	}
	if val.Kind == yaml.SequenceNode {
		val.Style = yaml.FlowStyle
	}
	found := false
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == key {
			val.HeadComment, val.LineComment = root.Content[i+1].HeadComment, root.Content[i+1].LineComment
			root.Content[i+1] = &val
			found = true
		}
	}
	if !found {
		root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: key}, &val)
	}
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return err
	}
	return os.WriteFile(target, out.Bytes(), 0o644)
}

// AddFeatures merges tags (ignoring "all") into the features list of the
// configuration file and returns the newly added ones.
func AddFeatures(dir, relFile string, tags []string) ([]string, error) {
	o, err := LoadOptions(dir, relFile)
	if err != nil {
		return nil, err
	}
	have := o.knownFeatures()
	list := append([]string(nil), o.Features...)
	var added []string
	for _, t := range tags {
		t = strings.TrimSpace(t)
		if t == "" || t == AllFeatures || have[t] {
			continue
		}
		if !tagRE.MatchString(t) {
			return nil, fmt.Errorf("invalid feature tag %q", t)
		}
		if have == nil {
			have = map[string]bool{}
		}
		have[t] = true
		list = append(list, t)
		added = append(added, t)
	}
	if len(added) == 0 {
		return nil, nil
	}
	return added, SetConfig(dir, relFile, "features", list)
}

// WriteConfigFile writes a clean, commented .featuretag.yml in dir and verifies
// it loads cleanly through LoadOptions.
func WriteConfigFile(dir, relFile string, cfg ConfigInit) error {
	if relFile == "" {
		relFile = ConfigFile
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	target := relFile
	if !filepath.IsAbs(target) {
		target = filepath.Join(absDir, relFile)
	}

	var b strings.Builder
	b.WriteString("# featuretag configuration (command-line flags override these settings).\n\n")

	if len(cfg.EntryPkgs) > 0 {
		b.WriteString("# Exported methods taking a context.Context first, in these packages, must carry //featuretag:.\n")
		b.WriteString("entry_pkgs:\n")
		for _, p := range cfg.EntryPkgs {
			fmt.Fprintf(&b, "  - %s\n", yamlQuoteIfNeeded(p))
		}
		b.WriteByte('\n')
	}

	b.WriteString("# Require a Jira ticket on every entry point in entry_pkgs (e.g. //featuretag:billing // BILL-201).\n")
	fmt.Fprintf(&b, "jira:\n  require_ticket: %t\n\n", cfg.RequireTicket)

	allOn := cfg.AllOn
	if len(allOn) == 0 {
		allOn = DefaultOptions().AllOn
	}
	b.WriteString("# Changed paths that select every feature.\n")
	b.WriteString("all_on:\n")
	for _, p := range allOn {
		fmt.Fprintf(&b, "  - %s\n", yamlQuoteIfNeeded(p))
	}
	b.WriteByte('\n')

	if len(cfg.Features) > 0 {
		b.WriteString("# Allowed feature tags. Remove the list to allow any tag.\n")
		b.WriteString("features:\n")
		for _, f := range cfg.Features {
			fmt.Fprintf(&b, "  - %s\n", f)
		}
	}
	if cfg.Agent != "" {
		fmt.Fprintf(&b, "\n# Coding agent that annotates this repository.\nagent: %s\n", cfg.Agent)
	}
	if len(cfg.Patterns) > 0 && !(len(cfg.Patterns) == 1 && cfg.Patterns[0] == "./...") {
		b.WriteString("\npatterns:\n")
		for _, p := range cfg.Patterns {
			fmt.Fprintf(&b, "  - %s\n", yamlQuoteIfNeeded(p))
		}
	}
	if len(cfg.Ignore) > 0 {
		b.WriteString("\nignore:\n")
		for _, p := range cfg.Ignore {
			fmt.Fprintf(&b, "  - %s\n", yamlQuoteIfNeeded(p))
		}
	}
	if cfg.Algo != "" && cfg.Algo != "vta" {
		fmt.Fprintf(&b, "\nalgo: %s\n", yamlQuoteIfNeeded(cfg.Algo))
	}
	if cfg.FailOpen != nil && !*cfg.FailOpen {
		b.WriteString("\nfail_open: false\n")
	}

	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(target, []byte(b.String()), 0o644); err != nil {
		return err
	}
	_, err = LoadOptions(absDir, relFile)
	return err
}

func yamlQuoteIfNeeded(s string) string {
	if strings.ContainsAny(s, "*?[]{}#&!|>%@`:\"'\t ") {
		return fmt.Sprintf("%q", s)
	}
	return s
}
