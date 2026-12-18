// Package tui implements the onboarding wizard: pick a coding agent, choose
// the handler folders, install the agent files, then label handlers.
package tui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/awbuana/featuretag"
	"github.com/awbuana/featuretag/internal/agent"
	"github.com/awbuana/featuretag/internal/gitmine"
	"github.com/awbuana/featuretag/skills"
)

type step int

const (
	stepAgent step = iota
	stepFolders
	stepInstall
	stepServices
	stepNames
	stepReview
	stepDone
)

// Config configures a wizard run.
type Config struct {
	Opts       featuretag.Options
	ConfigFile string // relative to Opts.Dir; default .featuretag.yml
	AgentPref  string // "auto", "agy", "claude" or "none"
	Model      string
	// Setup runs the full wizard even if the repository is already configured.
	Setup         bool
	FilterSvcs    []string
	FilterPkgs    []string
	IncludeTagged bool
	TicketHint    string
}

var agentNames = []string{"claude", "agy"}

var agentTitles = map[string]string{"claude": "Claude Code", "agy": "Antigravity (agy)", "none": "no agent"}

// lookPath is replaced in tests.
var lookPath = exec.LookPath

func agentFound(name string) bool {
	if name == "none" {
		return true
	}
	_, err := lookPath(name)
	return err == nil
}

type catalogItem struct {
	tag, desc string
	selected  bool
}

type reviewItem struct {
	dossier  featuretag.MethodDossier
	proposal agent.MethodProposal
	accepted bool
	diff     string
}

type serviceItem struct {
	group    featuretag.ServiceGroup
	methods  []featuretag.EntryMethod // the ones to label
	selected bool
}

type (
	msgDiscovered struct {
		disc *featuretag.Discovery
		err  error
	}
	msgSaved struct {
		written []string
		err     error
	}
	msgCatalogReady struct {
		dossiers []featuretag.MethodDossier
		features []agent.ProposedFeature
		err      error
	}
	msgProgress struct {
		done, total int
		serviceID   string
		ch          <-chan tea.Msg
	}
	msgClassified struct {
		proposals []agent.MethodProposal
		err       error
	}
	msgDeepInspected struct {
		idx      int
		proposal agent.MethodProposal
		err      error
	}
	msgApplied struct {
		lines []string
		err   error
	}
)

// Model is the Bubble Tea state machine of the wizard.
type Model struct {
	cfg           Config
	opts          featuretag.Options
	setup         bool // first run, or "featuretag init"
	step          step
	width, height int
	cursor        int

	agentName string // "", "claude", "agy" or "none"

	loading    bool
	loadingMsg string
	spin       spinner.Model
	errMsg     string

	disc *featuretag.Discovery // every handler in the module

	folders textinput.Model

	installAgentFiles bool
	requireTicket     bool
	agentsMD          bool
	hooks             bool
	saved             []string // files written by the install step

	services []serviceItem

	names      []catalogItem
	addingName bool
	nameInput  textinput.Model
	dossiers   []featuretag.MethodDossier

	review    []reviewItem
	editing   bool
	editField int // 0 = tags, 1 = tickets
	tagInput  textinput.Model
	tktInput  textinput.Model

	done []string // closing summary, also printed after the screen closes
}

// Run starts the wizard and prints its summary once the screen closes.
func Run(cfg Config) error {
	m, err := NewModel(cfg)
	if err != nil {
		return err
	}
	if _, err := tea.NewProgram(m, tea.WithAltScreen()).Run(); err != nil {
		return err
	}
	for _, line := range m.done {
		fmt.Println(line)
	}
	return nil
}

func newInput(placeholder string, limit int) textinput.Model {
	in := textinput.New()
	in.Placeholder = placeholder
	in.CharLimit = limit
	return in
}

// NewModel builds a Model ready for tea.Program or unit tests.
func NewModel(cfg Config) (*Model, error) {
	if cfg.ConfigFile == "" {
		cfg.ConfigFile = featuretag.ConfigFile
	}
	_, statErr := os.Stat(filepath.Join(cfg.Opts.Dir, cfg.ConfigFile))

	name := strings.ToLower(cfg.AgentPref)
	if name == "" || name == "auto" {
		name = cfg.Opts.Agent
	}
	if name != "" && name != "none" && !slices.Contains(agentNames, name) {
		return nil, fmt.Errorf("unknown --agent %q (want auto, agy, claude, or none)", name)
	}

	sp := spinner.New()
	sp.Spinner = spinner.Dot
	m := &Model{
		cfg:               cfg,
		opts:              cfg.Opts,
		setup:             cfg.Setup || statErr != nil,
		width:             100,
		height:            30,
		agentName:         name,
		spin:              sp,
		folders:           newInput("handler/*/*", 300),
		nameInput:         newInput("new name, e.g. billing", 48),
		tagInput:          newInput("billing,payment", 120),
		tktInput:          newInput("PAY-123", 120),
		installAgentFiles: true,
		requireTicket:     cfg.Opts.RequireTicket,
		agentsMD:          true, // AGENTS.md is the standard home for the always-on rule
		loading:           true,
		loadingMsg:        "Reading your Go module...",
	}
	m.folders.SetValue(strings.Join(cfg.Opts.EntryPkgs, ", "))
	return m, nil
}

func (m *Model) Init() tea.Cmd { return tea.Batch(m.spin.Tick, m.cmdDiscover()) }

func (m *Model) cmdDiscover() tea.Cmd {
	// Every package counts as an entry package here, so that typed folder
	// patterns can be previewed without scanning again. A features list is
	// irrelevant to finding handlers.
	opts := m.opts
	opts.EntryPkgs = []string{"..."}
	return func() tea.Msg {
		disc, err := featuretag.Discover(opts)
		return msgDiscovered{disc: disc, err: err}
	}
}

func (m *Model) wait(msg string, cmd tea.Cmd) tea.Cmd {
	m.loading = true
	m.loadingMsg = msg
	return tea.Batch(m.spin.Tick, cmd)
}

func (m *Model) goTo(s step) {
	m.step = s
	m.cursor = 0
	m.errMsg = ""
	if s == stepFolders {
		m.folders.Focus()
	} else {
		m.folders.Blur()
	}
}

func (m *Model) finish(lines ...string) {
	m.done = lines
	m.goTo(stepDone)
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		if msg.Width > 0 && msg.Height > 0 {
			m.width, m.height = msg.Width, msg.Height
		}
	case spinner.TickMsg:
		if m.loading {
			var cmd tea.Cmd
			m.spin, cmd = m.spin.Update(msg)
			return m, cmd
		}
	case msgDiscovered:
		m.loading = false
		if msg.err != nil {
			m.finish("featuretag could not read this module: " + msg.err.Error())
			return m, nil
		}
		m.disc = msg.disc
		m.start()
	case msgSaved:
		m.loading = false
		if msg.err != nil {
			m.errMsg = msg.err.Error()
			return m, nil
		}
		m.saved = msg.written
		if reloaded, err := featuretag.LoadOptions(m.opts.Dir, m.cfg.ConfigFile); err == nil {
			m.opts = reloaded
		}
		m.enterServices()
	case msgCatalogReady:
		m.loading = false
		if msg.err != nil {
			m.errMsg = msg.err.Error()
			return m, nil
		}
		m.dossiers = msg.dossiers
		m.names = nil
		for _, f := range msg.features {
			m.names = append(m.names, catalogItem{tag: f.Tag, desc: f.Description, selected: true})
		}
		m.goTo(stepNames)
	case msgProgress:
		m.loadingMsg = fmt.Sprintf("%s is labeling %s (%d/%d)...", agentTitles[m.agentName], msg.serviceID, msg.done, msg.total)
		return m, waitNext(msg.ch)
	case msgClassified:
		m.loading = false
		if msg.err != nil {
			m.errMsg = msg.err.Error()
			return m, nil
		}
		m.setReview(msg.proposals)
		m.goTo(stepReview)
	case msgDeepInspected:
		m.loading = false
		if msg.err != nil {
			m.errMsg = "Deeper look failed: " + msg.err.Error()
			return m, nil
		}
		if msg.idx < len(m.review) {
			m.review[msg.idx].proposal = msg.proposal
			m.refreshDiff(msg.idx)
		}
	case msgApplied:
		m.loading = false
		if msg.err != nil {
			m.errMsg = msg.err.Error()
			return m, nil
		}
		m.finish(msg.lines...)
	case tea.KeyMsg:
		return m.handleKey(msg)
	}
	return m, nil
}

// start picks the first screen once the module has been read.
func (m *Model) start() {
	if m.agentName == "none" || (!m.setup && m.agentName != "") {
		if m.setup {
			m.goTo(stepFolders)
		} else {
			m.enterServices()
		}
		return
	}
	m.goTo(stepAgent)
	if i := slices.Index(agentNames, m.agentName); i >= 0 {
		m.cursor = i
		return
	}
	for i, name := range agentNames {
		if agentFound(name) {
			m.cursor = i
			return
		}
	}
}

// matched returns the services in the folders matching patterns.
func (m *Model) matched(patterns []string) []featuretag.ServiceGroup {
	var out []featuretag.ServiceGroup
	if m.disc == nil {
		return out
	}
	for _, sg := range m.disc.Services {
		if matchAny(patterns, sg.RelPkg) {
			out = append(out, sg)
		}
	}
	return out
}

func matchAny(patterns []string, rel string) bool {
	return slices.ContainsFunc(patterns, func(p string) bool { return featuretag.MatchPkg(p, rel) })
}

func splitPatterns(s string) []string {
	var out []string
	for _, p := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' }) {
		if p = strings.Trim(strings.TrimPrefix(p, "./"), "/"); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// enterServices lists the services that still have handlers to label.
func (m *Model) enterServices() {
	if len(m.opts.EntryPkgs) == 0 {
		m.setup = true
		m.goTo(stepFolders)
		return
	}
	m.services = nil
	for _, sg := range m.matched(m.opts.EntryPkgs) {
		if len(m.cfg.FilterPkgs) > 0 && !matchAny(m.cfg.FilterPkgs, sg.RelPkg) {
			continue
		}
		if len(m.cfg.FilterSvcs) > 0 && !slices.ContainsFunc(m.cfg.FilterSvcs, func(f string) bool {
			return strings.EqualFold(f, sg.ID) || strings.EqualFold(f, sg.Receiver)
		}) {
			continue
		}
		item := serviceItem{group: sg, selected: true}
		for _, fn := range sg.Methods {
			if len(fn.Tags) == 0 || m.cfg.IncludeTagged {
				item.methods = append(item.methods, fn)
			}
		}
		if len(item.methods) > 0 {
			m.services = append(m.services, item)
		}
	}
	switch {
	case len(m.services) == 0:
		m.finish(append(m.savedLines(), "No new handlers to label.")...)
	case !agentFound(m.agentName):
		m.finish(append(m.savedLines(),
			fmt.Sprintf("%s was not found on PATH, so no handlers were labeled.", m.agentName),
			"Install it, then run `featuretag` again to label them.")...)
	default:
		m.goTo(stepServices)
	}
}

func (m *Model) savedLines() []string {
	var out []string
	for _, f := range m.saved {
		out = append(out, "Wrote "+f)
	}
	return out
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
	typing := m.step == stepFolders || m.addingName || m.editing
	if !typing {
		m.errMsg = ""
		if key == "q" {
			return m, tea.Quit
		}
	}
	switch m.step {
	case stepAgent:
		return m.updateAgent(key)
	case stepFolders:
		return m.updateFolders(msg)
	case stepInstall:
		return m.updateInstall(key)
	case stepServices:
		return m.updateServices(key)
	case stepNames:
		return m.updateNames(msg)
	case stepReview:
		return m.updateReview(msg)
	case stepDone:
		if key == "enter" || key == "esc" {
			return m, tea.Quit
		}
	}
	return m, nil
}

// move handles the cursor keys of a list with n rows.
func (m *Model) move(key string, n int) {
	switch key {
	case "up", "k":
		m.cursor = max(0, m.cursor-1)
	case "down", "j":
		m.cursor = max(0, min(n-1, m.cursor+1))
	}
}

func (m *Model) updateAgent(key string) (tea.Model, tea.Cmd) {
	m.move(key, len(agentNames))
	if key != "enter" {
		return m, nil
	}
	m.agentName = agentNames[m.cursor]
	if m.setup {
		m.goTo(stepFolders)
		return m, nil
	}
	if err := featuretag.SetConfig(m.opts.Dir, m.cfg.ConfigFile, "agent", m.agentName); err != nil {
		m.errMsg = err.Error()
		return m, nil
	}
	m.opts.Agent = m.agentName
	m.enterServices()
	return m, nil
}

func (m *Model) updateFolders(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		if m.cfg.AgentPref != "none" {
			m.goTo(stepAgent)
		}
		return m, nil
	case "enter":
		patterns := splitPatterns(m.folders.Value())
		if len(m.matched(patterns)) == 0 {
			m.errMsg = "No handlers there. A handler is an exported method whose first argument is context.Context."
			return m, nil
		}
		m.goTo(stepInstall)
		return m, nil
	}
	m.errMsg = ""
	var cmd tea.Cmd
	m.folders, cmd = m.folders.Update(msg)
	return m, cmd
}

type installRow struct {
	on          *bool
	label, help string
}

func (m *Model) installRows() []installRow {
	files := map[string]string{
		"claude": ".claude/skills",
		"agy":    ".agents/skills and .agents/rules",
		"none":   "files for both Claude Code and Antigravity",
	}[m.agentName]
	return []installRow{
		{&m.installAgentFiles, "Skill and rule for " + agentTitles[m.agentName], "Teaches the agent to keep labels up to date: " + files + "."},
		{&m.requireTicket, "Require a Jira ticket on every label", "`featuretag lint` fails on a label without a ticket such as PAY-123."},
		{&m.agentsMD, "Add the reminder to AGENTS.md", "Edits your AGENTS.md."},
		{&m.hooks, "Run lint before agent stop and git commit", "Adds a stop hook for the agent and a git pre-commit hook."},
	}
}

func (m *Model) updateInstall(key string) (tea.Model, tea.Cmd) {
	rows := m.installRows()
	m.move(key, len(rows))
	switch key {
	case " ":
		*rows[m.cursor].on = !*rows[m.cursor].on
	case "esc":
		m.goTo(stepFolders)
	case "enter":
		return m, m.wait("Writing files...", m.cmdSave())
	}
	return m, nil
}

func (m *Model) cmdSave() tea.Cmd {
	opts, cfgFile := m.opts, m.cfg.ConfigFile
	patterns := splitPatterns(m.folders.Value())
	name := m.agentName
	if name == "none" {
		name = opts.Agent
	}
	install := skills.InstallOptions{
		Dir:       opts.Dir,
		Target:    skills.Target(m.agentName),
		SkipSkill: !m.installAgentFiles,
		WithRule:  m.installAgentFiles,
		AgentsMD:  m.agentsMD,
		WithHook:  m.hooks,
	}
	if m.agentName == "none" {
		install.Target = skills.TargetAll
	}
	requireTicket := m.requireTicket
	return func() tea.Msg {
		err := featuretag.WriteConfigFile(opts.Dir, cfgFile, featuretag.ConfigInit{
			EntryPkgs:     patterns,
			RequireTicket: requireTicket,
			AllOn:         opts.AllOn,
			Features:      opts.Features,
			Agent:         name,
			Patterns:      opts.Patterns,
			Ignore:        opts.Ignore,
			Algo:          opts.Algo,
			FailOpen:      &opts.FailOpen,
		})
		if err != nil {
			return msgSaved{err: err}
		}
		written := []string{cfgFile}
		if !install.SkipSkill || install.AgentsMD || install.WithHook {
			res, err := skills.Install(install)
			if err != nil {
				return msgSaved{err: err}
			}
			written = append(written, res.Written...)
		}
		return msgSaved{written: written}
	}
}

func (m *Model) selectedMethods() []featuretag.EntryMethod {
	var out []featuretag.EntryMethod
	for _, s := range m.services {
		if s.selected {
			out = append(out, s.methods...)
		}
	}
	return out
}

func (m *Model) updateServices(key string) (tea.Model, tea.Cmd) {
	m.move(key, len(m.services))
	switch key {
	case " ":
		m.services[m.cursor].selected = !m.services[m.cursor].selected
	case "a", "u":
		for i := range m.services {
			m.services[i].selected = key == "a"
		}
	case "enter":
		methods := m.selectedMethods()
		if len(methods) == 0 {
			m.errMsg = "Pick at least one service (Space, or a for all)."
			return m, nil
		}
		runner, err := m.runner()
		if err != nil {
			m.errMsg = err.Error()
			return m, nil
		}
		opts, disc, hint := m.opts, m.disc, m.cfg.TicketHint
		return m, m.wait(fmt.Sprintf("%s is proposing feature names...", agentTitles[m.agentName]), func() tea.Msg {
			dossiers, err := featuretag.BuildDossiers(opts, methods)
			if err != nil {
				return msgCatalogReady{err: err}
			}
			mineTickets(opts.Dir, hint, dossiers)
			feats, err := runner.ProposeCatalog(context.Background(), disc, dossiers)
			return msgCatalogReady{dossiers: dossiers, features: feats, err: err}
		})
	}
	return m, nil
}

func (m *Model) runner() (*agent.Runner, error) {
	r, err := agent.NewRunner(m.opts.Dir, m.agentName)
	if err != nil {
		return nil, err
	}
	r.Model = m.cfg.Model
	return r, nil
}

func mineTickets(dir, explicit string, dossiers []featuretag.MethodDossier) {
	given := gitmine.ExtractKeys(strings.ToUpper(explicit))
	branch := gitmine.BranchTickets(dir)
	ranged := gitmine.RangeTickets(dir, "origin/main", "HEAD")
	for i := range dossiers {
		d := &dossiers[i]
		lines := gitmine.LineTickets(dir, d.File, d.StartLine, d.EndLine)
		d.MinedTickets = gitmine.MergeKeys(d.Tickets, d.DocTickets, given, lines, branch, ranged)
	}
}

func (m *Model) checkedNames() []string {
	var out []string
	for _, n := range m.names {
		if n.selected {
			out = append(out, n.tag)
		}
	}
	return out
}

func (m *Model) updateNames(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if m.addingName {
		switch key {
		case "esc":
			m.addingName = false
		case "enter":
			tag := agent.NormalizeTag(m.nameInput.Value())
			if tag == "" || tag == featuretag.AllFeatures {
				m.errMsg = "Use lowercase letters, digits, - and _ (\"all\" is built in)."
				return m, nil
			}
			i := slices.IndexFunc(m.names, func(c catalogItem) bool { return c.tag == tag })
			if i < 0 {
				m.names = append(m.names, catalogItem{tag: tag, desc: "added by you"})
				i = len(m.names) - 1
			}
			m.names[i].selected = true
			m.cursor = i
			m.addingName = false
			m.errMsg = ""
		default:
			var cmd tea.Cmd
			m.nameInput, cmd = m.nameInput.Update(msg)
			return m, cmd
		}
		return m, nil
	}
	m.move(key, len(m.names))
	switch key {
	case " ":
		if m.cursor < len(m.names) {
			m.names[m.cursor].selected = !m.names[m.cursor].selected
		}
	case "a", "u":
		for i := range m.names {
			m.names[i].selected = key == "a"
		}
	case "+":
		m.addingName = true
		m.nameInput.SetValue("")
		m.nameInput.Focus()
	case "esc":
		m.goTo(stepServices)
	case "enter":
		catalog := m.checkedNames()
		if len(catalog) == 0 {
			m.errMsg = "Tick at least one name, or press + to add one."
			return m, nil
		}
		runner, err := m.runner()
		if err != nil {
			m.errMsg = err.Error()
			return m, nil
		}
		return m, m.wait(fmt.Sprintf("%s is labeling %d handlers...", agentTitles[m.agentName], len(m.dossiers)), classify(runner, catalog, m.dossiers))
	}
	return m, nil
}

func classify(runner *agent.Runner, catalog []string, dossiers []featuretag.MethodDossier) tea.Cmd {
	ch := make(chan tea.Msg, 16)
	go func() {
		defer close(ch)
		props, err := runner.ClassifyDossiers(context.Background(), catalog, false, dossiers, func(done, total int, svc string) {
			ch <- msgProgress{done: done, total: total, serviceID: svc, ch: ch}
		})
		ch <- msgClassified{proposals: props, err: err}
	}()
	return waitNext(ch)
}

func waitNext(ch <-chan tea.Msg) tea.Cmd {
	return func() tea.Msg { return <-ch }
}

// setReview pairs proposals with their handlers, keeping each service together.
func (m *Model) setReview(proposals []agent.MethodProposal) {
	byFunc := map[string]agent.MethodProposal{}
	for _, p := range proposals {
		byFunc[p.FuncName] = p
	}
	m.review = nil
	for _, d := range m.dossiers {
		p, ok := byFunc[d.FuncName]
		if !ok {
			p = agent.MethodProposal{FuncName: d.FuncName, ServiceID: d.ServiceID, File: d.File, FuncLine: d.FuncLine, Tags: d.Tags, Tickets: d.MinedTickets}
		}
		m.review = append(m.review, reviewItem{dossier: d, proposal: p, accepted: len(p.Tags) > 0})
	}
	sort.SliceStable(m.review, func(i, j int) bool { return m.review[i].dossier.ServiceID < m.review[j].dossier.ServiceID })
	for i := range m.review {
		m.refreshDiff(i)
	}
}

func (m *Model) patch(it reviewItem) featuretag.AnnotationPatch {
	return featuretag.AnnotationPatch{
		File:                it.dossier.File,
		FuncName:            it.dossier.FuncName,
		FuncLine:            it.dossier.FuncLine,
		Tags:                it.proposal.Tags,
		Tickets:             it.proposal.Tickets,
		KeepExistingTickets: m.cfg.IncludeTagged,
	}
}

func (m *Model) refreshDiff(i int) {
	it := &m.review[i]
	if len(it.proposal.Tags) == 0 {
		it.diff = "(no label yet: press e to type one)"
		return
	}
	previews, err := featuretag.PreviewPatches(m.opts.Dir, []featuretag.AnnotationPatch{m.patch(*it)})
	switch {
	case err != nil:
		it.diff = "Preview error: " + err.Error()
	case len(previews) > 0 && previews[0].Unified != "":
		it.diff = previews[0].Unified
	default:
		it.diff = "(no change)"
	}
}

func (m *Model) updateReview(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if m.editing {
		return m.updateEdit(msg)
	}
	m.move(key, len(m.review))
	switch key {
	case " ":
		m.review[m.cursor].accepted = !m.review[m.cursor].accepted
	case "a", "u":
		for i := range m.review {
			m.review[i].accepted = key == "a"
		}
	case "e":
		p := m.review[m.cursor].proposal
		m.editing, m.editField = true, 0
		m.tagInput.SetValue(strings.Join(p.Tags, ","))
		m.tktInput.SetValue(strings.Join(p.Tickets, " "))
		m.tagInput.Focus()
		m.tktInput.Blur()
	case "d":
		runner, err := m.runner()
		if err != nil || runner.Kind == agent.KindNone {
			m.errMsg = "A deeper look needs a coding agent."
			return m, nil
		}
		idx, dossier, catalog := m.cursor, m.review[m.cursor].dossier, m.checkedNames()
		return m, m.wait("Taking a deeper look at "+dossier.Method+"...", func() tea.Msg {
			p, err := runner.DeepInspectMethod(context.Background(), catalog, true, dossier)
			return msgDeepInspected{idx: idx, proposal: p, err: err}
		})
	case "esc":
		m.goTo(stepNames)
	case "enter":
		return m, m.apply()
	}
	return m, nil
}

func (m *Model) updateEdit(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.editing = false
	case "tab", "up", "down":
		m.editField = 1 - m.editField
		if m.editField == 0 {
			m.tktInput.Blur()
			m.tagInput.Focus()
		} else {
			m.tagInput.Blur()
			m.tktInput.Focus()
		}
	case "enter":
		var tags []string
		for _, part := range strings.Split(m.tagInput.Value(), ",") {
			if t := agent.NormalizeTag(part); t != "" {
				tags = append(tags, t)
			}
		}
		if len(tags) == 0 {
			m.errMsg = "Type at least one name."
			return m, nil
		}
		tickets := gitmine.ExtractKeys(strings.ToUpper(m.tktInput.Value()))
		if _, err := featuretag.FormatDirective(tags, tickets, ""); err != nil {
			m.errMsg = err.Error()
			return m, nil
		}
		it := &m.review[m.cursor]
		it.proposal.Tags, it.proposal.Tickets, it.accepted = tags, tickets, true
		m.refreshDiff(m.cursor)
		m.editing = false
		m.errMsg = ""
	default:
		var cmd tea.Cmd
		if m.editField == 0 {
			m.tagInput, cmd = m.tagInput.Update(msg)
		} else {
			m.tktInput, cmd = m.tktInput.Update(msg)
		}
		return m, cmd
	}
	return m, nil
}

func (m *Model) apply() tea.Cmd {
	var patches []featuretag.AnnotationPatch
	var tags []string
	for _, it := range m.review {
		if !it.accepted || len(it.proposal.Tags) == 0 {
			continue
		}
		if m.opts.RequireTicket && len(it.proposal.Tickets) == 0 {
			m.errMsg = it.dossier.Method + " needs a Jira ticket: press e to add one, or untick it."
			return nil
		}
		patches = append(patches, m.patch(it))
		tags = append(tags, it.proposal.Tags...)
	}
	if len(patches) == 0 {
		m.errMsg = "Nothing is ticked."
		return nil
	}

	// A first run creates the features list; later runs only extend one.
	writeList := m.setup || len(m.opts.Features) > 0
	tags = append(tags, m.checkedNames()...)
	if len(m.opts.Features) == 0 {
		// Names already used in the code must be on a new list too.
		for _, sig := range m.disc.FeatureSignals {
			if sig.Source == "annotation" {
				tags = append(tags, sig.Tag)
			}
		}
	}
	sort.Strings(tags)

	opts, cfgFile, saved := m.opts, m.cfg.ConfigFile, m.savedLines()
	return m.wait(fmt.Sprintf("Writing %d labels...", len(patches)), func() tea.Msg {
		lines := saved
		if writeList {
			added, err := featuretag.AddFeatures(opts.Dir, cfgFile, tags)
			if err != nil {
				return msgApplied{err: err}
			}
			if len(added) > 0 {
				lines = append(lines, fmt.Sprintf("Added to features in %s: %s", cfgFile, strings.Join(added, ", ")))
			}
		}
		previews, err := featuretag.ApplyPatches(opts.Dir, patches)
		if err != nil {
			return msgApplied{err: err}
		}
		lines = append(lines, fmt.Sprintf("Labeled %d handlers in %d files.", len(patches), len(previews)))
		reloaded, err := featuretag.LoadOptions(opts.Dir, cfgFile)
		if err != nil {
			return msgApplied{err: err}
		}
		if rep, err := featuretag.Lint(reloaded); err != nil {
			lines = append(lines, "lint could not run: "+err.Error())
		} else if len(rep.Problems) > 0 {
			lines = append(lines, fmt.Sprintf("lint: %d problem(s) remain. Run `featuretag lint` to see them.", len(rep.Problems)))
		} else {
			lines = append(lines, "lint passed.")
		}
		return msgApplied{lines: lines}
	})
}
