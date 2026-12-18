package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/awbuana/featuretag"
	"github.com/awbuana/featuretag/internal/agent"
	"github.com/awbuana/featuretag/skills"
)

type initJSONOutput struct {
	Agent        string                        `json:"agent"`
	Applied      bool                          `json:"applied"`
	ConfigFile   string                        `json:"config_file"`
	EntryPkgs    []string                      `json:"entry_pkgs"`
	FeaturesFile string                        `json:"features_file,omitempty"`
	Features     []string                      `json:"features"`
	SkillFiles   []string                      `json:"skill_files,omitempty"`
	Proposals    []agent.MethodProposal        `json:"proposals"`
	Previews     []featuretag.FilePatchPreview `json:"files,omitempty"`
	LintProblems []featuretag.Problem          `json:"lint_problems,omitempty"`
}

func runInit(args []string) error {
	fs := flag.NewFlagSet("init", flag.ExitOnError)
	f := newOptionFlags(fs)
	agentPref := fs.String("agent", "auto", "AI CLI backend: auto, agy, claude, or none")
	modelFlag := fs.String("model", "", "optional model override for agy or claude")
	oneShot := fs.Bool("one-shot", false, "run single-pass headless discovery & classification")
	apply := fs.Bool("apply", false, "write .featuretag.yml, features.txt, //featuretag: comments, and skills")
	withSkill := fs.Bool("with-skill", true, "install .agents/skills/featuretag/SKILL.md and .claude/skills/featuretag/SKILL.md when applying")
	withRule := fs.Bool("with-rule", false, "also install workspace rule (.agents/rules/featuretag.md / CLAUDE.md)")
	agentsMD := fs.Bool("agents-md", false, "allow adding/updating idempotent featuretag guidelines in root AGENTS.md")
	noAgentsMD := fs.Bool("no-agents-md", false, "do not prompt or edit root AGENTS.md")
	withHook := fs.Bool("with-hook", false, "also install Stop lint hook and git pre-commit check")
	ticketFlag := fs.String("ticket", "", "optional fallback Jira ticket key")
	format := fs.String("format", "text", `output: "text" or "json"`)
	openTUI := fs.Bool("tui", false, "force opening the interactive TUI wizard")

	o, err := f.options(args)
	if err != nil {
		return err
	}

	if *openTUI || (!*apply && *format == "text" && !*oneShot && isInteractiveTTY()) {
		return launchInitTUI(o, *agentPref, *modelFlag, *oneShot)
	}

	disc, err := featuretag.Discover(o)
	if err != nil {
		return err
	}
	entryPkgs := o.EntryPkgs
	if len(entryPkgs) == 0 {
		entryPkgs = disc.SuggestedPkgs
	}
	featuresFile := o.FeaturesFile
	if featuresFile == "" {
		featuresFile = "features.txt"
	}

	methods := filterDiscoveredMethods(disc, nil, nil, false)
	dossiers, err := featuretag.BuildDossiers(o, methods)
	if err != nil {
		return err
	}
	populateMinedTickets(o.Dir, "origin/main", *ticketFlag, dossiers)

	runner, err := agent.NewRunner(o.Dir, *agentPref)
	if err != nil {
		return err
	}
	runner.Model = *modelFlag

	catalog := append([]string(nil), disc.KnownFeatures...)
	if !*oneShot && runner.Kind != agent.KindNone {
		catProps, catErr := runner.ProposeCatalog(context.Background(), disc, dossiers)
		if catErr != nil {
			return catErr
		}
		seen := map[string]bool{}
		catalog = nil
		for _, cp := range catProps {
			if !seen[cp.Tag] {
				seen[cp.Tag] = true
				catalog = append(catalog, cp.Tag)
			}
		}
	}

	proposals, err := runner.ClassifyDossiers(context.Background(), catalog, true, dossiers, func(done, total int, svc string) {
		if *format == "text" {
			fmt.Fprintf(os.Stderr, "featuretag: classifying %s (%d/%d)...\n", svc, done, total)
		}
	})
	if err != nil {
		return err
	}

	patches, proposedTags := proposalsToPatches(proposals, false)
	featureUnion := mergeUniqueStrings(catalog, proposedTags)

	cfgName := f.config
	if cfgName == "" {
		cfgName = featuretag.ConfigFile
	}

	var previews []featuretag.FilePatchPreview
	var skillWritten []string
	var lintProblems []featuretag.Problem

	if *apply {
		if err := featuretag.WriteConfigFile(o.Dir, cfgName, featuretag.ConfigInit{
			EntryPkgs:     entryPkgs,
			RequireTicket: o.RequireTicket,
			AllOn:         o.AllOn,
			FeaturesFile:  featuresFile,
			Ignore:        o.Ignore,
			Algo:          o.Algo,
		}); err != nil {
			return err
		}
		if _, err := featuretag.UpdateFeaturesFile(o.Dir, featuresFile, featureUnion); err != nil {
			return err
		}
		previews, err = featuretag.ApplyPatches(o.Dir, patches)
		if err != nil {
			return err
		}
		allowAgentsMD := *agentsMD && !*noAgentsMD
		if !*agentsMD && !*noAgentsMD && *format == "text" && isInteractiveTTY() {
			allowAgentsMD = promptAllowAgentsMD(o.Dir, os.Stdin, os.Stderr)
		}
		if *withSkill || allowAgentsMD {
			sr, skillErr := skills.Install(skills.InstallOptions{
				Dir:      o.Dir,
				Target:   skills.TargetAll,
				WithRule: *withRule,
				AgentsMD: allowAgentsMD,
				WithHook: *withHook,
			})
			if skillErr != nil {
				return skillErr
			}
			skillWritten = sr.Written
		}
		loadedOpts, loadErr := featuretag.LoadOptions(o.Dir, cfgName)
		if loadErr == nil {
			if rep, lintErr := featuretag.Lint(loadedOpts); lintErr == nil {
				lintProblems = rep.Problems
			}
		}
	} else {
		previews, err = featuretag.PreviewPatches(o.Dir, patches)
		if err != nil {
			return err
		}
	}

	switch *format {
	case "json":
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(initJSONOutput{
			Agent:        string(runner.Kind),
			Applied:      *apply,
			ConfigFile:   cfgName,
			EntryPkgs:    nonNil(entryPkgs),
			FeaturesFile: featuresFile,
			Features:     nonNil(featureUnion),
			SkillFiles:   skillWritten,
			Proposals:    proposals,
			Previews:     previews,
			LintProblems: lintProblems,
		})
	case "text":
		for _, prev := range previews {
			if prev.Unified != "" {
				fmt.Print(prev.Unified)
			}
		}
		if *apply {
			fmt.Fprintf(os.Stderr, "featuretag: initialized %s (%v), %s (%d tags), and annotated %d method(s)\n",
				cfgName, entryPkgs, featuresFile, len(featureUnion), len(patches))
			for _, sf := range skillWritten {
				fmt.Fprintf(os.Stderr, "featuretag: installed %s\n", sf)
			}
			for _, prob := range lintProblems {
				fmt.Fprintf(os.Stderr, "featuretag: remaining lint notice: %s\n", prob)
			}
		} else {
			fmt.Fprintf(os.Stderr, "featuretag: dry-run init preview (entry_pkgs=%v, features=%v, %d methods); pass --apply to write\n",
				entryPkgs, featureUnion, len(patches))
		}
		return nil
	default:
		return fmt.Errorf("unknown --format %q (want text or json)", *format)
	}
}

func mergeUniqueStrings(lists ...[]string) []string {
	seen := map[string]bool{}
	var out []string
	for _, list := range lists {
		for _, s := range list {
			if s != "" && s != featuretag.AllFeatures && !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
	}
	return out
}
