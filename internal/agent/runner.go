// Package agent drives headless Antigravity (`agy`) or Claude Code (`claude`)
// subprocesses in read-only JSON-schema mode to propose feature catalogs and
// entry-point //featuretag: classifications from pre-computed Go dossiers.
package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"

	"github.com/awbuana/featuretag"
)

// Kind identifies which AI CLI backend to invoke.
type Kind string

const (
	KindAuto   Kind = "auto"
	KindAgy    Kind = "agy"
	KindClaude Kind = "claude"
	KindNone   Kind = "none"
)

// DefaultBatchSize caps how many methods are classified in one AI CLI turn.
const DefaultBatchSize = 20

// ProposedFeature is one feature tag suggested during Guided catalog discovery.
type ProposedFeature struct {
	Tag         string `json:"tag"`
	Description string `json:"description"`
	Source      string `json:"source,omitempty"` // "existing", "signal", "ai"
}

// MethodProposal holds the proposed tags, tickets, confidence, and rationale for
// one entry-point method.
type MethodProposal struct {
	FuncName   string   `json:"func_name"`
	ServiceID  string   `json:"service_id"`
	File       string   `json:"file"`
	FuncLine   int      `json:"func_line"`
	Tags       []string `json:"tags"`
	NewTags    []string `json:"new_tags,omitempty"`
	Tickets    []string `json:"tickets,omitempty"`
	Confidence string   `json:"confidence"` // "high", "medium", "low", "manual"
	Rationale  string   `json:"rationale,omitempty"`
}

// Runner executes structured read-only prompts against agy or claude.
type Runner struct {
	Kind      Kind
	Binary    string
	Dir       string
	BatchSize int
	Model     string
}

var validTagRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// Detect resolves the AI CLI binary according to preferred ("auto", "agy",
// "claude", "none") or FEATURETAG_AGENT. In "auto" mode, it returns KindNone
// without error if neither agy nor claude is installed on PATH.
func Detect(preferred string) (Kind, string, error) {
	pref := strings.ToLower(strings.TrimSpace(preferred))
	if pref == "" {
		pref = strings.ToLower(strings.TrimSpace(os.Getenv("FEATURETAG_AGENT")))
	}
	if pref == "" {
		pref = string(KindAuto)
	}

	switch Kind(pref) {
	case KindNone:
		return KindNone, "", nil
	case KindAgy:
		bin, err := exec.LookPath("agy")
		if err != nil {
			return KindNone, "", fmt.Errorf("agy binary not found on PATH: %w", err)
		}
		return KindAgy, bin, nil
	case KindClaude:
		bin, err := exec.LookPath("claude")
		if err != nil {
			return KindNone, "", fmt.Errorf("claude binary not found on PATH: %w", err)
		}
		return KindClaude, bin, nil
	case KindAuto:
		if bin, err := exec.LookPath("agy"); err == nil {
			return KindAgy, bin, nil
		}
		if bin, err := exec.LookPath("claude"); err == nil {
			return KindClaude, bin, nil
		}
		return KindNone, "", nil
	default:
		return KindNone, "", fmt.Errorf("unknown --agent %q (want auto, agy, claude, or none)", preferred)
	}
}

// NewRunner constructs a Runner for workspace dir using preferred agent setting.
func NewRunner(dir, preferred string) (*Runner, error) {
	kind, bin, err := Detect(preferred)
	if err != nil {
		return nil, err
	}
	return &Runner{
		Kind:      kind,
		Binary:    bin,
		Dir:       dir,
		BatchSize: DefaultBatchSize,
	}, nil
}

const catalogSchema = `{"type":"object","properties":{"features":{"type":"array","items":{"type":"object","properties":{"tag":{"type":"string"},"description":{"type":"string"}},"required":["tag","description"]}}},"required":["features"]}`

const classifySchema = `{"type":"object","properties":{"proposals":{"type":"array","items":{"type":"object","properties":{"func_name":{"type":"string"},"tags":{"type":"array","items":{"type":"string"}},"confidence":{"type":"string","enum":["high","medium","low"]},"rationale":{"type":"string"}},"required":["func_name","tags","confidence","rationale"]}}},"required":["proposals"]}`

// ProposeCatalog runs Step 1 of the Guided Day-0 flow: synthesizing a clean,
// coarse-grained product feature catalog from repository signals and selected handlers.
func (r *Runner) ProposeCatalog(ctx context.Context, disc *featuretag.Discovery, dossiers []featuretag.MethodDossier) ([]ProposedFeature, error) {
	seedFeatures := baselineCatalog(disc)
	if r == nil || r.Kind == KindNone {
		return seedFeatures, nil
	}

	prompt := buildCatalogPrompt(disc, dossiers)
	var resp struct {
		Features []ProposedFeature `json:"features"`
	}
	if err := r.invokeJSON(ctx, prompt, catalogSchema, false, &resp); err != nil {
		return nil, err
	}

	seen := map[string]bool{}
	var out []ProposedFeature
	// Always preserve already-configured features first.
	for _, f := range seedFeatures {
		if f.Source == "existing" && !seen[f.Tag] {
			seen[f.Tag] = true
			out = append(out, f)
		}
	}
	for _, f := range resp.Features {
		tag := NormalizeTag(f.Tag)
		if tag == "" || tag == featuretag.AllFeatures || seen[tag] {
			continue
		}
		seen[tag] = true
		src := "ai"
		for _, sf := range seedFeatures {
			if sf.Tag == tag {
				src = sf.Source
				break
			}
		}
		out = append(out, ProposedFeature{
			Tag:         tag,
			Description: strings.TrimSpace(f.Description),
			Source:      src,
		})
	}
	if len(out) == 0 {
		return seedFeatures, nil
	}
	return out, nil
}

// ClassifyDossiers classifies selected entry-point methods into feature tags,
// batching per service (capped at BatchSize) and reporting progress.
func (r *Runner) ClassifyDossiers(
	ctx context.Context,
	catalog []string,
	allowNewTags bool,
	dossiers []featuretag.MethodDossier,
	onProgress func(done, total int, serviceID string),
) ([]MethodProposal, error) {
	if len(dossiers) == 0 {
		return nil, nil
	}
	if r == nil || r.Kind == KindNone {
		return StaticFallbackProposals(catalog, dossiers), nil
	}

	knownSet := map[string]bool{}
	var cleanCatalog []string
	for _, c := range catalog {
		if t := NormalizeTag(c); t != "" && t != featuretag.AllFeatures && !knownSet[t] {
			knownSet[t] = true
			cleanCatalog = append(cleanCatalog, t)
		}
	}
	sort.Strings(cleanCatalog)

	batches := groupDossierBatches(dossiers, r.batchLimit())
	byFunc := make(map[string]MethodProposal, len(dossiers))
	done := 0
	for _, b := range batches {
		if onProgress != nil {
			onProgress(done, len(dossiers), b.serviceID)
		}
		prompt := buildClassifyPrompt(cleanCatalog, allowNewTags, b.items, false)
		var resp struct {
			Proposals []struct {
				FuncName   string   `json:"func_name"`
				Tags       []string `json:"tags"`
				Confidence string   `json:"confidence"`
				Rationale  string   `json:"rationale"`
			} `json:"proposals"`
		}
		if err := r.invokeJSON(ctx, prompt, classifySchema, false, &resp); err != nil {
			return nil, fmt.Errorf("classify %s: %w", b.serviceID, err)
		}
		for _, item := range b.items {
			matched := findProposalMatch(resp.Proposals, item)
			prop := buildValidatedProposal(item, matched.Tags, matched.Confidence, matched.Rationale, knownSet, allowNewTags)
			byFunc[item.FuncName] = prop
		}
		done += len(b.items)
		if onProgress != nil {
			onProgress(done, len(dossiers), b.serviceID)
		}
	}

	out := make([]MethodProposal, 0, len(dossiers))
	for _, d := range dossiers {
		if p, ok := byFunc[d.FuncName]; ok {
			out = append(out, p)
		}
	}
	return out, nil
}

// DeepInspectMethod runs a single-handler agent pass with read-only repository
// tools enabled so the agent can inspect deeper files in the workspace.
func (r *Runner) DeepInspectMethod(
	ctx context.Context,
	catalog []string,
	allowNewTags bool,
	dossier featuretag.MethodDossier,
) (MethodProposal, error) {
	if r == nil || r.Kind == KindNone {
		return MethodProposal{}, fmt.Errorf("no AI CLI binary (agy or claude) configured for deep inspect")
	}
	knownSet := map[string]bool{}
	var cleanCatalog []string
	for _, c := range catalog {
		if t := NormalizeTag(c); t != "" && !knownSet[t] {
			knownSet[t] = true
			cleanCatalog = append(cleanCatalog, t)
		}
	}
	sort.Strings(cleanCatalog)

	prompt := buildClassifyPrompt(cleanCatalog, allowNewTags, []featuretag.MethodDossier{dossier}, true)
	var resp struct {
		Proposals []struct {
			FuncName   string   `json:"func_name"`
			Tags       []string `json:"tags"`
			Confidence string   `json:"confidence"`
			Rationale  string   `json:"rationale"`
		} `json:"proposals"`
	}
	if err := r.invokeJSON(ctx, prompt, classifySchema, true, &resp); err != nil {
		return MethodProposal{}, err
	}
	matched := findProposalMatch(resp.Proposals, dossier)
	return buildValidatedProposal(dossier, matched.Tags, matched.Confidence, matched.Rationale, knownSet, allowNewTags), nil
}

type rawAIItem struct {
	FuncName   string
	Tags       []string
	Confidence string
	Rationale  string
}

func findProposalMatch(list []struct {
	FuncName   string   `json:"func_name"`
	Tags       []string `json:"tags"`
	Confidence string   `json:"confidence"`
	Rationale  string   `json:"rationale"`
}, target featuretag.MethodDossier) rawAIItem {
	for _, p := range list {
		if p.FuncName == target.FuncName || strings.HasSuffix(p.FuncName, "."+target.Method) || p.FuncName == target.Method {
			return rawAIItem{
				FuncName:   p.FuncName,
				Tags:       p.Tags,
				Confidence: p.Confidence,
				Rationale:  p.Rationale,
			}
		}
	}
	if len(list) == 1 {
		p := list[0]
		return rawAIItem{FuncName: p.FuncName, Tags: p.Tags, Confidence: p.Confidence, Rationale: p.Rationale}
	}
	return rawAIItem{Confidence: "low", Rationale: "no proposal returned by agent"}
}

func buildValidatedProposal(
	d featuretag.MethodDossier,
	rawTags []string,
	confidence, rationale string,
	knownSet map[string]bool,
	allowNewTags bool,
) MethodProposal {
	var tags []string
	var newTags []string
	seen := map[string]bool{}
	for _, raw := range rawTags {
		for _, part := range strings.Split(raw, ",") {
			t := NormalizeTag(part)
			if t == "" || seen[t] {
				continue
			}
			isKnown := len(knownSet) == 0 || knownSet[t] || t == featuretag.AllFeatures
			if !isKnown && !allowNewTags {
				continue
			}
			seen[t] = true
			tags = append(tags, t)
			if len(knownSet) > 0 && !knownSet[t] && t != featuretag.AllFeatures {
				newTags = append(newTags, t)
			}
		}
	}
	conf := strings.ToLower(strings.TrimSpace(confidence))
	if conf != "high" && conf != "medium" && conf != "low" {
		conf = "medium"
	}
	if len(tags) == 0 {
		// Fall back to deterministic heuristic if AI returned no allowed tag.
		fb := heuristicTagsForMethod(knownSet, d)
		tags = fb
		conf = "low"
	}
	tickets := append([]string(nil), d.Tickets...)
	if len(tickets) == 0 {
		tickets = append([]string(nil), d.MinedTickets...)
	}
	return MethodProposal{
		FuncName:   d.FuncName,
		ServiceID:  d.ServiceID,
		File:       d.File,
		FuncLine:   d.FuncLine,
		Tags:       tags,
		NewTags:    newTags,
		Tickets:    tickets,
		Confidence: conf,
		Rationale:  strings.TrimSpace(rationale),
	}
}

// StaticFallbackProposals produces deterministic proposals without calling any AI
// CLI, using existing annotations, sibling methods, receiver/package names, and
// git-mined Jira tickets.
func StaticFallbackProposals(catalog []string, dossiers []featuretag.MethodDossier) []MethodProposal {
	knownSet := map[string]bool{}
	for _, c := range catalog {
		if t := NormalizeTag(c); t != "" {
			knownSet[t] = true
		}
	}
	out := make([]MethodProposal, 0, len(dossiers))
	for _, d := range dossiers {
		tags := append([]string(nil), d.Tags...)
		reason := "existing annotation"
		if len(tags) == 0 {
			tags = heuristicTagsForMethod(knownSet, d)
			reason = "heuristic match from receiver/package/siblings (static mode)"
		}
		tickets := append([]string(nil), d.Tickets...)
		if len(tickets) == 0 {
			tickets = append([]string(nil), d.MinedTickets...)
		}
		out = append(out, MethodProposal{
			FuncName:   d.FuncName,
			ServiceID:  d.ServiceID,
			File:       d.File,
			FuncLine:   d.FuncLine,
			Tags:       tags,
			Tickets:    tickets,
			Confidence: "manual",
			Rationale:  reason,
		})
	}
	return out
}

func heuristicTagsForMethod(knownSet map[string]bool, d featuretag.MethodDossier) []string {
	// 1. Most common tag among sibling methods on the same service struct.
	counts := map[string]int{}
	for _, sibTags := range d.SiblingTags {
		for _, t := range sibTags {
			counts[t]++
		}
	}
	bestTag, bestCount := "", 0
	for t, n := range counts {
		if n > bestCount || (n == bestCount && (bestTag == "" || t < bestTag)) {
			bestTag, bestCount = t, n
		}
	}
	if bestTag != "" {
		return []string{bestTag}
	}

	// 2. Match receiver name against known features (e.g. BillingServer -> billing).
	lowerRecv := strings.ToLower(d.Receiver)
	for _, suf := range []string{"server", "handler", "controller", "consumer", "worker", "subscriber", "service"} {
		lowerRecv = strings.TrimSuffix(lowerRecv, suf)
	}
	for feat := range knownSet {
		if lowerRecv == feat || strings.Contains(lowerRecv, feat) || strings.Contains(strings.ToLower(d.Method), feat) {
			return []string{feat}
		}
	}
	if len(knownSet) == 0 {
		if t := NormalizeTag(lowerRecv); t != "" {
			return []string{t}
		}
	}
	return nil
}

// NormalizeTag cleans an arbitrary string into a valid lowercase feature tag
// matching ^[a-z0-9][a-z0-9_-]*$, or returns "" if nothing valid remains.
func NormalizeTag(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.TrimPrefix(s, "//featuretag:")
	replacer := strings.NewReplacer(" ", "-", "/", "-", ".", "-", ":", "-")
	s = replacer.Replace(s)
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || (b.Len() > 0 && (ch == '-' || ch == '_')) {
			b.WriteByte(ch)
		}
	}
	res := strings.TrimRight(b.String(), "-_")
	if !validTagRE.MatchString(res) {
		return ""
	}
	return res
}

func (r *Runner) batchLimit() int {
	if r.BatchSize > 0 {
		return r.BatchSize
	}
	return DefaultBatchSize
}

type dossierBatch struct {
	serviceID string
	items     []featuretag.MethodDossier
}

func groupDossierBatches(dossiers []featuretag.MethodDossier, limit int) []dossierBatch {
	var batches []dossierBatch
	i := 0
	for i < len(dossiers) {
		svc := dossiers[i].ServiceID
		j := i
		for j < len(dossiers) && dossiers[j].ServiceID == svc && (j-i) < limit {
			j++
		}
		batches = append(batches, dossierBatch{
			serviceID: svc,
			items:     dossiers[i:j],
		})
		i = j
	}
	return batches
}

func (r *Runner) invokeJSON(ctx context.Context, prompt, schema string, allowReadTools bool, dst any) error {
	var args []string
	var stdin io.Reader
	workDir := r.Dir
	if workDir == "" {
		workDir = "."
	}

	switch r.Kind {
	case KindAgy:
		args = []string{
			"--disable-slash-commands",
			"--sandbox",
			"--mode", "plan",
			"--output-format", "json",
			"--json-schema", schema,
		}
		if !allowReadTools {
			args = append(args, "--effort", "low")
			// Run pure static dossier prompts in os.TempDir() so agy answers
			// directly from the prompt without scanning workspace files.
			workDir = os.TempDir()
		}
		if r.Model != "" {
			args = append(args, "--model", r.Model)
		}
		// IMPORTANT: In agy, -p / --print is a string flag taking the prompt value!
		args = append(args, "-p", prompt)

	case KindClaude:
		args = []string{
			"-p",
			"--output-format", "json",
			"--json-schema", schema,
		}
		if allowReadTools {
			args = append(args, "--restricted", "--tools", "Read,Grep,Glob", "--allowedTools", "Read,Grep,Glob")
		} else {
			args = append(args, "--tools", "", "--setting-sources", "")
			workDir = os.TempDir()
		}
		if r.Model != "" {
			args = append(args, "--model", r.Model)
		}
		stdin = strings.NewReader(prompt)

	default:
		return fmt.Errorf("unsupported runner kind %q", r.Kind)
	}

	cmd := exec.CommandContext(ctx, r.Binary, args...)
	cmd.Dir = workDir
	if stdin != nil {
		cmd.Stdin = stdin
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		errMsg := strings.TrimSpace(stderr.String())
		if errMsg == "" {
			errMsg = strings.TrimSpace(stdout.String())
		}
		if len(errMsg) > 400 {
			errMsg = errMsg[:400] + "..."
		}
		return fmt.Errorf("%s failed: %w (%s)", r.Kind, err, errMsg)
	}
	return unwrapStructuredJSON(stdout.Bytes(), dst)
}

// unwrapStructuredJSON extracts the target JSON payload from either:
//  1. A direct JSON object matching dst
//  2. Claude Code / Antigravity JSON envelopes (structured_output, result, response, output, content)
//  3. Markdown-fenced ```json ... ``` strings inside an envelope field or raw stdout
func unwrapStructuredJSON(raw []byte, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return fmt.Errorf("empty JSON response from agent CLI")
	}

	var top map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &top); err == nil {
		// If top-level already holds our schema fields ("features" or "proposals"), decode directly.
		if _, hasFeatures := top["features"]; hasFeatures {
			return json.Unmarshal(trimmed, dst)
		}
		if _, hasProposals := top["proposals"]; hasProposals {
			return json.Unmarshal(trimmed, dst)
		}

		// Check structured_output / structuredOutput first (Claude Code & agy --json-schema).
		for _, key := range []string{"structured_output", "structuredOutput", "data"} {
			if field, ok := top[key]; ok && len(field) > 0 && string(field) != "null" {
				if err := decodeEmbeddedField(field, dst); err == nil {
					return nil
				}
			}
		}
		// Check text/object result wrappers.
		for _, key := range []string{"result", "response", "output", "content", "text", "message"} {
			if field, ok := top[key]; ok && len(field) > 0 && string(field) != "null" {
				if err := decodeEmbeddedField(field, dst); err == nil {
					return nil
				}
			}
		}
	}

	// Final fallback: extract outermost {...} block from raw text (e.g. stream/prose prefix).
	extracted := extractJSONObject(string(trimmed))
	if extracted == "" {
		return fmt.Errorf("could not parse structured JSON from agent output: %s", truncateForErr(string(trimmed), 240))
	}
	return json.Unmarshal([]byte(extracted), dst)
}

func decodeEmbeddedField(field json.RawMessage, dst any) error {
	ft := bytes.TrimSpace(field)
	if len(ft) == 0 {
		return fmt.Errorf("empty field")
	}
	if ft[0] == '{' {
		return json.Unmarshal(ft, dst)
	}
	var s string
	if err := json.Unmarshal(ft, &s); err == nil {
		obj := extractJSONObject(s)
		if obj != "" {
			return json.Unmarshal([]byte(obj), dst)
		}
	}
	return fmt.Errorf("not a valid embedded JSON object")
}

func extractJSONObject(s string) string {
	s = strings.TrimSpace(s)
	if idx := strings.Index(s, "```json"); idx >= 0 {
		rest := s[idx+len("```json"):]
		if end := strings.Index(rest, "```"); end >= 0 {
			s = strings.TrimSpace(rest[:end])
		}
	} else if idx := strings.Index(s, "```"); idx >= 0 {
		rest := s[idx+3:]
		if end := strings.Index(rest, "```"); end >= 0 {
			s = strings.TrimSpace(rest[:end])
		}
	}
	start := strings.IndexByte(s, '{')
	end := strings.LastIndexByte(s, '}')
	if start >= 0 && end > start {
		return s[start : end+1]
	}
	return ""
}

func truncateForErr(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}

func baselineCatalog(disc *featuretag.Discovery) []ProposedFeature {
	if disc == nil {
		return nil
	}
	var out []ProposedFeature
	seen := map[string]bool{}
	for _, sig := range disc.FeatureSignals {
		if seen[sig.Tag] {
			continue
		}
		seen[sig.Tag] = true
		src := "signal"
		if sig.Source == "config" || sig.Source == "annotation" {
			src = "existing"
		}
		out = append(out, ProposedFeature{
			Tag:         sig.Tag,
			Description: fmt.Sprintf("Discovered from %s (%s)", sig.Source, sig.Detail),
			Source:      src,
		})
	}
	return out
}

func buildCatalogPrompt(disc *featuretag.Discovery, dossiers []featuretag.MethodDossier) string {
	var b strings.Builder
	b.WriteString("You are designing a concise product feature tag catalog for `featuretag` in a Go backend.\n")
	b.WriteString("Feature tags gate integration/e2e test suites and PR blast-radius reports.\n\n")
	b.WriteString("Rules for tags:\n")
	b.WriteString("- Lowercase ASCII matching ^[a-z0-9][a-z0-9_-]*$ (e.g. `user`, `billing`, `payment`, `notification`).\n")
	b.WriteString("- Coarse product domains (typically 3 to 15 tags total), NEVER one tag per endpoint and NEVER include `all`.\n")
	b.WriteString("- Preserve any existing tags from the configured features or test suites when they represent real domains.\n\n")

	if disc != nil && len(disc.FeatureSignals) > 0 {
		b.WriteString("Existing repository signals:\n")
		for _, sig := range disc.FeatureSignals {
			fmt.Fprintf(&b, "- %s (from %s: %s)\n", sig.Tag, sig.Source, sig.Detail)
		}
		b.WriteByte('\n')
	}

	b.WriteString("Entry-point services and handlers:\n")
	limit := len(dossiers)
	if limit > 120 {
		limit = 120
	}
	for i := 0; i < limit; i++ {
		d := dossiers[i]
		fmt.Fprintf(&b, "- %s (%s)", d.FuncName, d.File)
		if d.Doc != "" {
			fmt.Fprintf(&b, " — %s", d.Doc)
		}
		if len(d.DownstreamCallees) > 0 {
			fmt.Fprintf(&b, " | calls: %s", strings.Join(d.DownstreamCallees, ", "))
		}
		b.WriteByte('\n')
	}
	b.WriteString("\nReturn JSON matching the schema with `features` (each having `tag` and short `description`).")
	return b.String()
}

func buildClassifyPrompt(catalog []string, allowNewTags bool, dossiers []featuretag.MethodDossier, deepInspect bool) string {
	var b strings.Builder
	b.WriteString("Classify each Go entry-point handler/consumer into one or more `featuretag` product feature tags.\n")
	b.WriteString("A handler may carry multiple tags ONLY when its execution path genuinely exercises multiple features (e.g. paying an invoice exercises both `billing` and `payment`).\n\n")
	b.WriteString("Tag format rules:\n")
	b.WriteString("- Every tag MUST match ^[a-z0-9][a-z0-9_-]*$ (lowercase only, no spaces). Do NOT invent Jira tickets.\n")

	if len(catalog) > 0 {
		fmt.Fprintf(&b, "- Existing feature catalog: [%s]\n", strings.Join(catalog, ", "))
		if allowNewTags {
			b.WriteString("- Prefer tags from the catalog above; propose a new tag ONLY if no catalog tag fits the domain.\n")
		} else {
			b.WriteString("- Choose ONLY from the existing feature catalog above.\n")
		}
	} else {
		b.WriteString("- Propose clean, coarse-grained domain tags (e.g. `billing`, `user`, `payment`, `notification`).\n")
	}
	if deepInspect {
		b.WriteString("- You may use read-only file/grep tools to inspect the handler and its callees in the repo before deciding. Do NOT edit any files.\n")
	}
	b.WriteString("\nHandlers to classify:\n")

	for _, d := range dossiers {
		fmt.Fprintf(&b, "\n### %s\n", d.FuncName)
		fmt.Fprintf(&b, "- File: %s:%d\n", d.File, d.FuncLine)
		fmt.Fprintf(&b, "- Signature: %s\n", d.Signature)
		if d.Doc != "" {
			fmt.Fprintf(&b, "- Doc: %s\n", d.Doc)
		}
		if len(d.Tags) > 0 {
			fmt.Fprintf(&b, "- Current tags: %s\n", strings.Join(d.Tags, ","))
		}
		if len(d.SiblingTags) > 0 {
			var sibs []string
			for m, t := range d.SiblingTags {
				sibs = append(sibs, fmt.Sprintf("%s=[%s]", m, strings.Join(t, ",")))
			}
			sort.Strings(sibs)
			fmt.Fprintf(&b, "- Annotated siblings on %s: %s\n", d.Receiver, strings.Join(sibs, ", "))
		}
		if len(d.DownstreamCallees) > 0 {
			fmt.Fprintf(&b, "- Downstream callees: %s\n", strings.Join(d.DownstreamCallees, ", "))
		}
		if len(d.LiteralsAndConsts) > 0 {
			fmt.Fprintf(&b, "- Queries / topics / literals: %s\n", strings.Join(d.LiteralsAndConsts, " | "))
		}
	}

	b.WriteString("\nReturn JSON matching the schema with one `proposals` entry per handler (`func_name` must match the heading above).")
	return b.String()
}
