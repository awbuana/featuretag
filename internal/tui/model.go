// Package tui implements the interactive Charm Bubble Tea interface for
// onboarding (.featuretag.yml + skills), service/handler AI annotation, and
// call-graph blast-radius exploration.
package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/awbuana/featuretag"
	"github.com/awbuana/featuretag/internal/agent"
	"github.com/awbuana/featuretag/internal/gitmine"
	"github.com/awbuana/featuretag/skills"
)

// Tab selects the active top-level screen in the unified TUI.
type Tab int

const (
	TabAnnotate Tab = iota
	TabBlast
	TabInit
)

type annotateStage int

const (
	stageSelect annotateStage = iota
	stageCatalog
	stageReview
)

// Config configures the initial state of the TUI.
type Config struct {
	Opts          featuretag.Options
	InitialTab    Tab
	AgentPref     string
	Model         string
	FilterSvcs    []string
	FilterPkgs    []string
	IncludeTagged bool
	OneShot       bool
	TicketHint    string
	BlastTarget   string
	BlastBase     string
	BlastHead     string
	BlastWorktree bool
}

// Run starts the full-screen Bubble Tea program.
func Run(cfg Config) error {
	m, err := NewModel(cfg)
	if err != nil {
		return err
	}
	p := tea.NewProgram(m, tea.WithAltScreen())
	_, err = p.Run()
	return err
}

// treeRow represents either a ServiceGroup header or an individual EntryMethod row.
type treeRow struct {
	isService bool
	svcIdx    int
	methodIdx int
}

type catalogItem struct {
	tag      string
	desc     string
	source   string
	selected bool
}

type reviewItem struct {
	dossier  featuretag.MethodDossier
	proposal agent.MethodProposal
	accepted bool
	diff     string
}

type initOptionItem struct {
	pkg      string
	reasons  string
	selected bool
}

// Async messages
type (
	msgDiscovered struct {
		disc *featuretag.Discovery
		err  error
	}
	msgCatalogReady struct {
		dossiers []featuretag.MethodDossier
		features []agent.ProposedFeature
		err      error
	}
	msgClassifyProgress struct {
		done      int
		total     int
		serviceID string
		ch        <-chan tea.Msg
	}
	msgClassifyDone struct {
		dossiers  []featuretag.MethodDossier
		proposals []agent.MethodProposal
		err       error
	}
	msgDeepInspectDone struct {
		idx      int
		proposal agent.MethodProposal
		err      error
	}
	msgApplied struct {
		summary string
		err     error
	}
	msgBlastReady struct {
		report *featuretag.BlastReport
		err    error
	}
	msgInitSaved struct {
		summary      string
		jumpAnnotate bool
		err          error
	}
)

// Model is the Bubble Tea state machine for featuretag.
type Model struct {
	cfg    Config
	opts   featuretag.Options
	tab    Tab
	width  int
	height int

	runner       *agent.Runner
	agentChoices []agent.Kind

	loading    bool
	loadingMsg string
	spin       spinner.Model
	statusMsg  string
	errMsg     string

	disc *featuretag.Discovery

	// --- Tab 1: Annotate state ---
	stage           annotateStage
	oneShotMode     bool
	includeTagged   bool
	expandedSvc     map[string]bool
	selectedMethods map[string]bool // FuncName -> selected
	treeCursor      int
	filtering       bool
	filterInput     textinput.Model

	// Guided Step 1: Catalog editor
	catItems     []catalogItem
	catCursor    int
	addingCatTag bool
	catInput     textinput.Model
	curDossiers  []featuretag.MethodDossier

	// Review stage
	reviewItems   []reviewItem
	reviewCursor  int
	editingReview bool
	editField     int // 0 = tags, 1 = tickets
	editTagInput  textinput.Model
	editTktInput  textinput.Model

	// --- Tab 2: Blast state ---
	blastSymbolMode bool
	blastWorktree   bool
	blastBase       string
	blastHead       string
	blastTarget     string
	blastReport     *featuretag.BlastReport
	blastSearching  bool
	blastInput      textinput.Model
	blastSymCursor  int
	blastItemCursor int

	// --- Tab 3: Init state ---
	initPkgs          []initOptionItem
	initCursor        int
	initRequireTicket bool
	initUseFeatures   bool
	initInstallSkill  bool
	initInstallRule   bool
	initAllowAgentsMD bool
	initInstallHook   bool
	addingInitPkg     bool
	initPkgInput      textinput.Model
}

// NewModel builds an initialized TUI Model ready for tea.Program or unit tests.
func NewModel(cfg Config) (*Model, error) {
	if cfg.BlastBase == "" {
		cfg.BlastBase = "origin/main"
	}
	if cfg.BlastHead == "" {
		cfg.BlastHead = "HEAD"
	}
	runner, err := agent.NewRunner(cfg.Opts.Dir, cfg.AgentPref)
	if err != nil {
		// Fall back gracefully in TUI rather than refusing to open.
		runner = &agent.Runner{Kind: agent.KindNone, Dir: cfg.Opts.Dir, BatchSize: agent.DefaultBatchSize}
	}
	runner.Model = cfg.Model

	choices := availableAgentChoices(runner.Kind)

	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = lipgloss.NewStyle().Foreground(colorAccent)

	fi := textinput.New()
	fi.Placeholder = "filter service, package, or method..."
	fi.CharLimit = 80

	ci := textinput.New()
	ci.Placeholder = "new lowercase tag (e.g. billing)..."
	ci.CharLimit = 48

	eti := textinput.New()
	eti.Placeholder = "comma-separated tags (e.g. billing,payment)"
	eti.CharLimit = 120

	etki := textinput.New()
	etki.Placeholder = "Jira keys (e.g. PAY-123 PAY-140)"
	etki.CharLimit = 120

	bi := textinput.New()
	bi.Placeholder = "search symbol, package, or file.go:line..."
	bi.CharLimit = 120

	ipi := textinput.New()
	ipi.Placeholder = "package pattern (e.g. internal/*/handler or grpc/...)"
	ipi.CharLimit = 80

	m := &Model{
		cfg:               cfg,
		opts:              cfg.Opts,
		tab:               cfg.InitialTab,
		width:             110,
		height:            32,
		runner:            runner,
		agentChoices:      choices,
		spin:              sp,
		oneShotMode:       cfg.OneShot,
		includeTagged:     cfg.IncludeTagged,
		expandedSvc:       map[string]bool{},
		selectedMethods:   map[string]bool{},
		filterInput:       fi,
		catInput:          ci,
		editTagInput:      eti,
		editTktInput:      etki,
		blastSymbolMode:   cfg.BlastTarget != "",
		blastWorktree:     cfg.BlastWorktree,
		blastBase:         cfg.BlastBase,
		blastHead:         cfg.BlastHead,
		blastTarget:       cfg.BlastTarget,
		blastInput:        bi,
		initRequireTicket: cfg.Opts.RequireTicket,
		initUseFeatures:   true,
		initInstallSkill:  true,
		initInstallRule:   true,
		initAllowAgentsMD: skills.HasAgentsMDRule(cfg.Opts.Dir),
		initInstallHook:   false,
		initPkgInput:      ipi,
		loading:           true,
		loadingMsg:        "Scanning Go module packages and entry points...",
	}
	if cfg.BlastTarget != "" {
		m.blastInput.SetValue(cfg.BlastTarget)
	}
	return m, nil
}

func availableAgentChoices(initial agent.Kind) []agent.Kind {
	var out []agent.Kind
	seen := map[agent.Kind]bool{}
	add := func(k agent.Kind) {
		if !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	if _, _, err := agent.Detect("agy"); err == nil {
		add(agent.KindAgy)
	}
	if _, _, err := agent.Detect("claude"); err == nil {
		add(agent.KindClaude)
	}
	if initial != "" {
		add(initial)
	}
	add(agent.KindNone)
	return out
}

func (m *Model) Init() tea.Cmd {
	cmds := []tea.Cmd{m.spin.Tick, m.cmdDiscover()}
	if m.tab == TabBlast {
		cmds = append(cmds, m.cmdRunBlast())
	}
	return tea.Batch(cmds...)
}

func (m *Model) cmdDiscover() tea.Cmd {
	opts := m.opts
	return func() tea.Msg {
		disc, err := featuretag.Discover(opts)
		return msgDiscovered{disc: disc, err: err}
	}
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		if msg.Width > 0 {
			m.width = msg.Width
		}
		if msg.Height > 0 {
			m.height = msg.Height
		}
		return m, nil

	case spinner.TickMsg:
		if m.loading {
			var cmd tea.Cmd
			m.spin, cmd = m.spin.Update(msg)
			return m, cmd
		}
		return m, nil

	case msgDiscovered:
		m.loading = false
		if msg.err != nil {
			m.errMsg = msg.err.Error()
			return m, nil
		}
		m.applyDiscovery(msg.disc)
		if m.tab == TabBlast && m.blastReport == nil {
			m.loading = true
			m.loadingMsg = "Analyzing call-graph blast radius..."
			return m, tea.Batch(m.spin.Tick, m.cmdRunBlast())
		}
		return m, nil

	case msgCatalogReady:
		m.loading = false
		if msg.err != nil {
			m.errMsg = msg.err.Error()
			return m, nil
		}
		m.curDossiers = msg.dossiers
		m.catItems = nil
		for _, f := range msg.features {
			m.catItems = append(m.catItems, catalogItem{
				tag:      f.Tag,
				desc:     f.Description,
				source:   f.Source,
				selected: true,
			})
		}
		m.catCursor = 0
		m.stage = stageCatalog
		m.statusMsg = fmt.Sprintf("Review feature catalog (%d tags), then press Enter to classify %d method(s).", len(m.catItems), len(m.curDossiers))
		return m, nil

	case msgClassifyProgress:
		m.loading = true
		m.loadingMsg = fmt.Sprintf("Classifying %s (%d/%d) with %s...", msg.serviceID, msg.done, msg.total, m.runnerLabel())
		return m, waitNextMsg(msg.ch)

	case msgClassifyDone:
		m.loading = false
		if msg.err != nil {
			m.errMsg = msg.err.Error()
			return m, nil
		}
		m.populateReviewItems(msg.dossiers, msg.proposals)
		m.stage = stageReview
		m.reviewCursor = 0
		m.statusMsg = fmt.Sprintf("Prepared %d annotation proposal(s). Review diffs and press Enter to apply.", len(m.reviewItems))
		return m, nil

	case msgDeepInspectDone:
		m.loading = false
		if msg.err != nil {
			m.errMsg = "Deep inspect failed: " + msg.err.Error()
			return m, nil
		}
		if msg.idx >= 0 && msg.idx < len(m.reviewItems) {
			m.reviewItems[msg.idx].proposal = msg.proposal
			m.refreshSingleReviewDiff(msg.idx)
			m.statusMsg = fmt.Sprintf("Deep inspect updated %s", msg.proposal.FuncName)
		}
		return m, nil

	case msgApplied:
		m.loading = false
		if msg.err != nil {
			m.errMsg = msg.err.Error()
			return m, nil
		}
		m.statusMsg = msg.summary
		m.stage = stageSelect
		m.loading = true
		m.loadingMsg = "Refreshing workspace annotations..."
		return m, tea.Batch(m.spin.Tick, m.cmdDiscover())

	case msgBlastReady:
		m.loading = false
		if msg.err != nil {
			m.errMsg = msg.err.Error()
			return m, nil
		}
		m.blastReport = msg.report
		m.blastItemCursor = 0
		m.statusMsg = fmt.Sprintf("Blast radius ready for %s", msg.report.Target)
		return m, nil

	case msgInitSaved:
		m.loading = false
		if msg.err != nil {
			m.errMsg = msg.err.Error()
			return m, nil
		}
		if reloaded, err := featuretag.LoadOptions(m.opts.Dir, ""); err == nil {
			m.opts = reloaded
		}
		m.statusMsg = msg.summary
		if msg.jumpAnnotate {
			m.tab = TabAnnotate
			m.stage = stageSelect
		}
		m.loading = true
		m.loadingMsg = "Reloading configured entry packages..."
		return m, tea.Batch(m.spin.Tick, m.cmdDiscover())

	case tea.KeyMsg:
		return m.handleKey(msg)
	}

	return m, nil
}

func waitNextMsg(ch <-chan tea.Msg) tea.Cmd {
	return func() tea.Msg {
		msg, ok := <-ch
		if !ok {
			return nil
		}
		return msg
	}
}

func (m *Model) applyDiscovery(disc *featuretag.Discovery) {
	m.disc = disc
	m.selectedMethods = map[string]bool{}

	for _, sg := range disc.Services {
		if len(m.cfg.FilterPkgs) > 0 && !pkgListMatches(m.cfg.FilterPkgs, sg.RelPkg) {
			continue
		}
		if len(m.cfg.FilterSvcs) > 0 && !svcListMatches(m.cfg.FilterSvcs, sg) {
			continue
		}
		// Pre-select unannotated methods by default (or all if includeTagged).
		for _, fn := range sg.Methods {
			if len(fn.Tags) == 0 || m.includeTagged {
				m.selectedMethods[fn.FuncName] = true
			}
		}
	}

	// Populate Init tab package checklist.
	cfgExists := false
	if _, err := os.Stat(filepath.Join(disc.Dir, featuretag.ConfigFile)); err == nil {
		cfgExists = true
	}
	m.initPkgs = nil
	seenPkg := map[string]bool{}
	for _, cp := range disc.CandidatePkgs {
		seenPkg[cp.RelPkg] = true
		sel := cp.InEntryPkgs || (!cfgExists && cp.IsCandidate)
		m.initPkgs = append(m.initPkgs, initOptionItem{
			pkg:      cp.RelPkg,
			reasons:  strings.Join(cp.Reasons, ", "),
			selected: sel,
		})
	}
	for _, ep := range m.opts.EntryPkgs {
		if !seenPkg[ep] {
			m.initPkgs = append(m.initPkgs, initOptionItem{
				pkg:      ep,
				reasons:  "configured in entry_pkgs",
				selected: true,
			})
		}
	}
}

func (m *Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if key == "ctrl+c" {
		return m, tea.Quit
	}
	if m.loading {
		if key == "q" {
			return m, tea.Quit
		}
		return m, nil
	}

	// Clear transient error banner on next keypress unless editing text.
	if !m.isTextInputActive() {
		m.errMsg = ""
		switch key {
		case "q":
			return m, tea.Quit
		case "1":
			m.tab = TabAnnotate
			return m, nil
		case "2":
			m.tab = TabBlast
			if m.blastReport == nil {
				m.loading = true
				m.loadingMsg = "Analyzing call-graph blast radius..."
				return m, tea.Batch(m.spin.Tick, m.cmdRunBlast())
			}
			return m, nil
		case "3":
			m.tab = TabInit
			return m, nil
		case "g":
			m.cycleAgent()
			return m, nil
		}
	}

	switch m.tab {
	case TabAnnotate:
		return m.updateAnnotate(msg)
	case TabBlast:
		return m.updateBlast(msg)
	case TabInit:
		return m.updateInit(msg)
	}
	return m, nil
}

func (m *Model) isTextInputActive() bool {
	return m.filtering || m.addingCatTag || m.editingReview || m.blastSearching || m.addingInitPkg
}

func (m *Model) cycleAgent() {
	if len(m.agentChoices) == 0 {
		return
	}
	idx := 0
	for i, k := range m.agentChoices {
		if k == m.runner.Kind {
			idx = (i + 1) % len(m.agentChoices)
			break
		}
	}
	next := m.agentChoices[idx]
	if r, err := agent.NewRunner(m.opts.Dir, string(next)); err == nil {
		r.Model = m.cfg.Model
		m.runner = r
	} else {
		m.runner = &agent.Runner{Kind: agent.KindNone, Dir: m.opts.Dir}
	}
	m.statusMsg = "Switched agent backend to " + m.runnerLabel()
}

func (m *Model) runnerLabel() string {
	if m.runner == nil || m.runner.Kind == agent.KindNone {
		return "static-only"
	}
	return string(m.runner.Kind)
}

func (m *Model) View() string {
	var b strings.Builder

	// Header + Tabs
	modName := ""
	if m.disc != nil && m.disc.ModulePath != "" {
		modName = " · " + m.disc.ModulePath
	}
	headerLeft := styleAppHeader.Render("featuretag" + modName)
	tabs := lipgloss.JoinHorizontal(lipgloss.Top,
		renderTab("1 Annotate", m.tab == TabAnnotate),
		" ",
		renderTab("2 Blast Radius", m.tab == TabBlast),
		" ",
		renderTab("3 Setup / Init", m.tab == TabInit),
	)
	agentBadge := styleAgentPill.Render("AI: " + m.runnerLabel())
	topLine := lipgloss.JoinHorizontal(lipgloss.Center, headerLeft, "   ", tabs, "   ", agentBadge)
	b.WriteString(topLine)
	b.WriteString("\n")

	bodyHeight := m.height - 5
	if bodyHeight < 12 {
		bodyHeight = 12
	}

	if m.loading {
		box := stylePane.Width(max(40, m.width-4)).Height(bodyHeight).Render(
			"\n  " + m.spin.View() + " " + m.loadingMsg + "\n",
		)
		b.WriteString(box)
	} else {
		switch m.tab {
		case TabAnnotate:
			b.WriteString(m.viewAnnotate(bodyHeight))
		case TabBlast:
			b.WriteString(m.viewBlast(bodyHeight))
		case TabInit:
			b.WriteString(m.viewInit(bodyHeight))
		}
	}
	b.WriteString("\n")

	if m.errMsg != "" {
		b.WriteString(styleError.Render("Error: "+m.errMsg) + "\n")
	} else if m.statusMsg != "" {
		b.WriteString(styleTitle.Render(m.statusMsg) + "\n")
	} else {
		b.WriteString("\n")
	}

	b.WriteString(styleHelpBar.Render(m.helpText()))
	return b.String()
}

func renderTab(label string, active bool) string {
	if active {
		return styleTabActive.Render(label)
	}
	return styleTabInactive.Render(label)
}

func (m *Model) helpText() string {
	switch m.tab {
	case TabAnnotate:
		switch m.stage {
		case stageSelect:
			return "Space: toggle  a: select all  u: unselect all  →/←: expand/collapse  /: filter  m: guided/one-shot  t: retag  g: agent  Enter: classify  1/2/3: tabs  q: quit"
		case stageCatalog:
			return "Space: toggle tag  +: add tag  a/u: select/unselect all  Enter: classify handlers  Esc: back  q: quit"
		case stageReview:
			return "Space: accept/skip  a/u: all/none  e: edit tags & ticket  d: deep inspect with tools  Enter: apply & lint  Esc: back  q: quit"
		}
	case TabBlast:
		return "m: diff/symbol mode  /: search symbol/pkg  w: toggle worktree  r: refresh  a: annotate missing callers  A: tag helper 'all'  1/2/3: tabs  q: quit"
	case TabInit:
		return "Space: toggle item  a/u: all/none  +: add pkg pattern  r: toggle require_ticket  s: save config & skills  Enter: save & go annotate  1/2/3: tabs  q: quit"
	}
	return "1/2/3: switch tabs  q: quit"
}

// Shared helpers for async classification, applying patches, and blast queries.

func (m *Model) collectSelectedMethods() []featuretag.EntryMethod {
	if m.disc == nil {
		return nil
	}
	var out []featuretag.EntryMethod
	for _, sg := range m.disc.Services {
		for _, fn := range sg.Methods {
			if !m.includeTagged && len(fn.Tags) > 0 {
				continue
			}
			if m.selectedMethods[fn.FuncName] {
				out = append(out, fn)
			}
		}
	}
	return out
}

func (m *Model) cmdStartClassification() tea.Cmd {
	selected := m.collectSelectedMethods()
	if len(selected) == 0 {
		m.errMsg = "No methods selected. Press Space or 'a' (Select All) first."
		return nil
	}
	opts := m.opts
	disc := m.disc
	runner := m.runner
	ticketHint := m.cfg.TicketHint
	base := m.blastBase

	if !m.oneShotMode && runner != nil && runner.Kind != agent.KindNone {
		m.loading = true
		m.loadingMsg = fmt.Sprintf("Step 1/2: Inferring feature tag catalog with %s...", m.runnerLabel())
		return tea.Batch(m.spin.Tick, func() tea.Msg {
			dossiers, err := featuretag.BuildDossiers(opts, selected)
			if err != nil {
				return msgCatalogReady{err: err}
			}
			mineDossierTickets(opts.Dir, base, ticketHint, dossiers)
			feats, err := runner.ProposeCatalog(context.Background(), disc, dossiers)
			return msgCatalogReady{dossiers: dossiers, features: feats, err: err}
		})
	}

	var catalog []string
	if disc != nil {
		catalog = append(catalog, disc.KnownFeatures...)
	}
	return m.cmdClassifyWithCatalog(selected, nil, catalog, true)
}

func (m *Model) cmdClassifyWithCatalog(
	methods []featuretag.EntryMethod,
	precomputed []featuretag.MethodDossier,
	catalog []string,
	allowNew bool,
) tea.Cmd {
	opts := m.opts
	runner := m.runner
	ticketHint := m.cfg.TicketHint
	base := m.blastBase

	m.loading = true
	m.loadingMsg = fmt.Sprintf("Classifying %d method(s) with %s...", len(methods)+len(precomputed), m.runnerLabel())

	ch := make(chan tea.Msg, 16)
	go func() {
		defer close(ch)
		dossiers := precomputed
		if len(dossiers) == 0 {
			var err error
			dossiers, err = featuretag.BuildDossiers(opts, methods)
			if err != nil {
				ch <- msgClassifyDone{err: err}
				return
			}
			mineDossierTickets(opts.Dir, base, ticketHint, dossiers)
		}
		props, err := runner.ClassifyDossiers(context.Background(), catalog, allowNew, dossiers, func(done, total int, svc string) {
			ch <- msgClassifyProgress{done: done, total: total, serviceID: svc, ch: ch}
		})
		ch <- msgClassifyDone{dossiers: dossiers, proposals: props, err: err}
	}()
	return tea.Batch(m.spin.Tick, waitNextMsg(ch))
}

func mineDossierTickets(dir, base, explicit string, dossiers []featuretag.MethodDossier) {
	expKeys := gitmine.ExtractKeys(strings.ToUpper(explicit))
	branchKeys := gitmine.BranchTickets(dir)
	rangeKeys := gitmine.RangeTickets(dir, base, "HEAD")
	for i := range dossiers {
		lineKeys := gitmine.LineTickets(dir, dossiers[i].File, dossiers[i].StartLine, dossiers[i].EndLine)
		dossiers[i].MinedTickets = gitmine.MergeKeys(
			dossiers[i].Tickets,
			dossiers[i].DocTickets,
			expKeys,
			lineKeys,
			branchKeys,
			rangeKeys,
		)
	}
}

func (m *Model) populateReviewItems(dossiers []featuretag.MethodDossier, proposals []agent.MethodProposal) {
	byFunc := map[string]agent.MethodProposal{}
	for _, p := range proposals {
		byFunc[p.FuncName] = p
	}
	m.reviewItems = make([]reviewItem, 0, len(dossiers))
	for _, d := range dossiers {
		p := byFunc[d.FuncName]
		if p.FuncName == "" {
			p = agent.MethodProposal{
				FuncName:   d.FuncName,
				ServiceID:  d.ServiceID,
				File:       d.File,
				FuncLine:   d.FuncLine,
				Tags:       d.Tags,
				Tickets:    d.MinedTickets,
				Confidence: "low",
			}
		}
		m.reviewItems = append(m.reviewItems, reviewItem{
			dossier:  d,
			proposal: p,
			accepted: len(p.Tags) > 0,
		})
	}
	for i := range m.reviewItems {
		m.refreshSingleReviewDiff(i)
	}
}

func (m *Model) refreshSingleReviewDiff(idx int) {
	if idx < 0 || idx >= len(m.reviewItems) {
		return
	}
	it := &m.reviewItems[idx]
	// Recompute NewTags badge relative to KnownFeatures.
	knownSet := map[string]bool{}
	if m.disc != nil {
		for _, k := range m.disc.KnownFeatures {
			knownSet[k] = true
		}
	}
	var newTags []string
	for _, t := range it.proposal.Tags {
		if t != featuretag.AllFeatures && len(knownSet) > 0 && !knownSet[t] {
			newTags = append(newTags, t)
		}
	}
	it.proposal.NewTags = newTags

	if len(it.proposal.Tags) == 0 {
		it.diff = "(no tags set — press 'e' to enter tags)"
		return
	}
	previews, err := featuretag.PreviewPatches(m.opts.Dir, []featuretag.AnnotationPatch{
		{
			File:                it.dossier.File,
			FuncName:            it.dossier.FuncName,
			FuncLine:            it.dossier.FuncLine,
			Tags:                it.proposal.Tags,
			Tickets:             it.proposal.Tickets,
			KeepExistingTickets: m.includeTagged,
		},
	})
	if err != nil {
		it.diff = "Preview error: " + err.Error()
		return
	}
	if len(previews) > 0 && previews[0].Unified != "" {
		it.diff = previews[0].Unified
	} else {
		it.diff = "(no change — directive already matches)"
	}
}

func (m *Model) cmdApplyAcceptedProposals() tea.Cmd {
	var patches []featuretag.AnnotationPatch
	tagSet := map[string]bool{}
	var allTags []string
	for _, item := range m.reviewItems {
		if !item.accepted || len(item.proposal.Tags) == 0 {
			continue
		}
		if m.opts.RequireTicket && len(item.proposal.Tickets) == 0 {
			m.errMsg = fmt.Sprintf("%s requires a Jira ticket (press 'e' to add one, or uncheck it)", item.proposal.FuncName)
			return nil
		}
		for _, t := range item.proposal.Tags {
			if t != featuretag.AllFeatures && !tagSet[t] {
				tagSet[t] = true
				allTags = append(allTags, t)
			}
		}
		patches = append(patches, featuretag.AnnotationPatch{
			File:                item.dossier.File,
			FuncName:            item.dossier.FuncName,
			FuncLine:            item.dossier.FuncLine,
			Tags:                item.proposal.Tags,
			Tickets:             item.proposal.Tickets,
			KeepExistingTickets: m.includeTagged,
		})
	}
	if len(patches) == 0 {
		m.errMsg = "No proposals selected to apply."
		return nil
	}

	// Also include any selected catalog tags from Guided Step 1.
	for _, ci := range m.catItems {
		if ci.selected && ci.tag != "" && !tagSet[ci.tag] {
			tagSet[ci.tag] = true
			allTags = append(allTags, ci.tag)
		}
	}
	sort.Strings(allTags)

	opts := m.opts
	m.loading = true
	m.loadingMsg = fmt.Sprintf("Applying %d annotation(s) and running featuretag lint...", len(patches))
	return tea.Batch(m.spin.Tick, func() tea.Msg {
		var added []string
		if opts.FeaturesFile != "" && len(allTags) > 0 {
			var err error
			added, err = featuretag.UpdateFeaturesFile(opts.Dir, opts.FeaturesFile, allTags)
			if err != nil {
				return msgApplied{err: err}
			}
		}
		previews, err := featuretag.ApplyPatches(opts.Dir, patches)
		if err != nil {
			return msgApplied{err: err}
		}
		changedFiles := 0
		for _, pr := range previews {
			if pr.Changed {
				changedFiles++
			}
		}
		lintSummary := ""
		if rep, lintErr := featuretag.Lint(opts); lintErr == nil {
			if len(rep.Problems) == 0 {
				lintSummary = fmt.Sprintf(" · lint passed (%d entry points)", rep.EntryPoints)
			} else {
				lintSummary = fmt.Sprintf(" · %d lint problem(s) remain", len(rep.Problems))
			}
		}
		featMsg := ""
		if len(added) > 0 {
			featMsg = fmt.Sprintf(" · added %v to %s", added, opts.FeaturesFile)
		}
		return msgApplied{
			summary: fmt.Sprintf("Annotated %d method(s) in %d file(s)%s%s", len(patches), changedFiles, featMsg, lintSummary),
		}
	})
}

func (m *Model) cmdRunBlast() tea.Cmd {
	opts := m.opts
	symMode := m.blastSymbolMode
	target := strings.TrimSpace(m.blastTarget)
	base := m.blastBase
	head := m.blastHead
	wt := m.blastWorktree

	return func() tea.Msg {
		if symMode && target != "" {
			rep, err := featuretag.BlastTarget(opts, target)
			return msgBlastReady{report: rep, err: err}
		}
		var d *featuretag.Diff
		var err error
		if wt {
			d, err = featuretag.GitWorktreeDiff(opts.Dir, base)
		} else {
			d, err = featuretag.GitDiff(opts.Dir, base, head)
		}
		if err != nil {
			return msgBlastReady{err: err}
		}
		rep, err := featuretag.BlastDiff(opts, d)
		return msgBlastReady{report: rep, err: err}
	}
}

func (m *Model) cmdSaveInit(jumpAnnotate bool) tea.Cmd {
	var entryPkgs []string
	for _, item := range m.initPkgs {
		if item.selected {
			entryPkgs = append(entryPkgs, item.pkg)
		}
	}
	opts := m.opts
	reqTicket := m.initRequireTicket
	useFeatures := m.initUseFeatures
	instSkill := m.initInstallSkill
	instRule := m.initInstallRule
	allowAgentsMD := m.initAllowAgentsMD
	instHook := m.initInstallHook
	var knownFeatures []string
	if m.disc != nil {
		knownFeatures = append(knownFeatures, m.disc.KnownFeatures...)
	}

	m.loading = true
	m.loadingMsg = "Writing .featuretag.yml and agent customizations..."
	return tea.Batch(m.spin.Tick, func() tea.Msg {
		featuresFile := ""
		if useFeatures {
			featuresFile = opts.FeaturesFile
			if featuresFile == "" {
				featuresFile = "features.txt"
			}
		}
		if err := featuretag.WriteConfigFile(opts.Dir, "", featuretag.ConfigInit{
			EntryPkgs:     entryPkgs,
			RequireTicket: reqTicket,
			AllOn:         opts.AllOn,
			FeaturesFile:  featuresFile,
			Ignore:        opts.Ignore,
			Algo:          opts.Algo,
		}); err != nil {
			return msgInitSaved{err: err}
		}
		if featuresFile != "" {
			if _, err := featuretag.UpdateFeaturesFile(opts.Dir, featuresFile, knownFeatures); err != nil {
				return msgInitSaved{err: err}
			}
		}
		var writtenSkills int
		if instSkill || instRule || allowAgentsMD || instHook {
			res, err := skills.Install(skills.InstallOptions{
				Dir:      opts.Dir,
				Target:   skills.TargetAll,
				WithRule: instRule,
				AgentsMD: allowAgentsMD,
				WithHook: instHook,
			})
			if err != nil {
				return msgInitSaved{err: err}
			}
			writtenSkills = len(res.Written)
		}
		return msgInitSaved{
			summary:      fmt.Sprintf("Saved .featuretag.yml (entry_pkgs=%v) and %d agent customization file(s)", entryPkgs, writtenSkills),
			jumpAnnotate: jumpAnnotate,
		}
	})
}

func pkgListMatches(filters []string, relPkg string) bool {
	for _, p := range filters {
		p = strings.TrimPrefix(strings.TrimSuffix(p, "/"), "./")
		if p == relPkg || p == "..." || (strings.HasSuffix(p, "/...") && (relPkg == strings.TrimSuffix(p, "/...") || strings.HasPrefix(relPkg, strings.TrimSuffix(p, "...")))) {
			return true
		}
	}
	return false
}

func svcListMatches(filters []string, sg featuretag.ServiceGroup) bool {
	for _, f := range filters {
		if strings.EqualFold(strings.TrimSpace(f), sg.ID) || strings.EqualFold(strings.TrimSpace(f), sg.Receiver) {
			return true
		}
	}
	return false
}
