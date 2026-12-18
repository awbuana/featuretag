package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/awbuana/featuretag"
	"github.com/awbuana/featuretag/internal/agent"
	"github.com/awbuana/featuretag/internal/gitmine"
)

type annotateJSONOutput struct {
	Agent         string                        `json:"agent,omitempty"`
	Applied       bool                          `json:"applied"`
	SuggestedPkgs []string                      `json:"suggested_entry_pkgs"`
	KnownFeatures []string                      `json:"known_features"`
	AddedFeatures []string                      `json:"added_features,omitempty"`
	Services      []featuretag.ServiceGroup     `json:"services,omitempty"`
	Dossiers      []featuretag.MethodDossier    `json:"dossiers,omitempty"`
	Proposals     []agent.MethodProposal        `json:"proposals,omitempty"`
	Previews      []featuretag.FilePatchPreview `json:"files,omitempty"`
}

func runAnnotate(args []string) error {
	fs := flag.NewFlagSet("annotate", flag.ExitOnError)
	f := newOptionFlags(fs)
	var services listFlag
	var filterPkgs listFlag
	fs.Var(&services, "service", "comma-separated service structs to include (e.g. BillingServer,grpc.UserServer)")
	fs.Var(&filterPkgs, "pkg", "comma-separated relative package patterns to include (e.g. grpc/...,worker)")
	retag := fs.Bool("retag", false, "include methods that already carry //featuretag:")
	ticketFlag := fs.String("ticket", "", "explicit Jira ticket key(s) to attach when a handler has none")
	agentPref := fs.String("agent", "auto", "AI CLI backend: auto, agy, claude, or none")
	modelFlag := fs.String("model", "", "optional model override for agy or claude")
	oneShot := fs.Bool("one-shot", false, "classify in a single pass (headless when paired with --apply or non-TTY)")
	apply := fs.Bool("apply", false, "deterministically write proposed //featuretag: comments and features updates")
	base := fs.String("base", "origin/main", "git base ref for mining branch/commit Jira keys")
	format := fs.String("format", "text", `output: "text" or "json"`)
	openTUI := fs.Bool("tui", false, "force opening the interactive TUI")
	fs.StringVar(&f.o.Algo, "algo", f.o.Algo, "call graph for forward dossiers: vta or cha")

	o, err := f.options(args)
	if err != nil {
		return err
	}

	// Launch interactive TUI unless headless flags (--apply, --format json, or non-TTY --one-shot) were requested.
	if *openTUI || (!*apply && *format == "text" && !*oneShot && isInteractiveTTY()) {
		return launchAnnotateTUI(o, f.config, *agentPref, *modelFlag, services, filterPkgs, *retag, *ticketFlag)
	}

	disc, err := featuretag.Discover(o)
	if err != nil {
		return err
	}
	selectedMethods := filterDiscoveredMethods(disc, services, filterPkgs, *retag)
	dossiers, err := featuretag.BuildDossiers(o, selectedMethods)
	if err != nil {
		return err
	}
	populateMinedTickets(o.Dir, *base, *ticketFlag, dossiers)

	// Pure inspection mode for coding agents: `featuretag annotate --format json` (without --one-shot / --apply)
	// returns discovery + dossiers + git-mined tickets immediately without spawning a nested AI CLI.
	if *format == "json" && !*oneShot && !*apply {
		out := annotateJSONOutput{
			Applied:       false,
			SuggestedPkgs: nonNil(disc.SuggestedPkgs),
			KnownFeatures: nonNil(disc.KnownFeatures),
			Services:      disc.Services,
			Dossiers:      dossiers,
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(out)
	}

	if len(dossiers) == 0 {
		if *format == "json" {
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(annotateJSONOutput{
				Applied:       *apply,
				SuggestedPkgs: nonNil(disc.SuggestedPkgs),
				KnownFeatures: nonNil(disc.KnownFeatures),
			})
		}
		fmt.Fprintln(os.Stderr, "featuretag: no matching unannotated methods found (use --retag to re-evaluate annotated methods)")
		return nil
	}

	runner, err := agent.NewRunner(o.Dir, agentChoice(*agentPref, o.Agent))
	if err != nil {
		return err
	}
	runner.Model = *modelFlag

	catalog := disc.KnownFeatures
	allowNew := true
	if !*oneShot && runner.Kind != agent.KindNone && len(catalog) == 0 {
		catProps, catErr := runner.ProposeCatalog(context.Background(), disc, dossiers)
		if catErr != nil {
			return catErr
		}
		for _, cp := range catProps {
			catalog = append(catalog, cp.Tag)
		}
	}

	proposals, err := runner.ClassifyDossiers(context.Background(), catalog, allowNew, dossiers, func(done, total int, svc string) {
		if *format == "text" {
			fmt.Fprintf(os.Stderr, "featuretag: classifying %s (%d/%d)...\n", svc, done, total)
		}
	})
	if err != nil {
		return err
	}

	patches, allTags := proposalsToPatches(proposals, *retag)
	var previews []featuretag.FilePatchPreview
	var addedFeatures []string

	if *apply {
		if len(o.Features) > 0 && len(allTags) > 0 {
			addedFeatures, err = featuretag.AddFeatures(o.Dir, f.config, allTags)
			if err != nil {
				return err
			}
		}
		previews, err = featuretag.ApplyPatches(o.Dir, patches)
		if err != nil {
			return err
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
		return enc.Encode(annotateJSONOutput{
			Agent:         string(runner.Kind),
			Applied:       *apply,
			SuggestedPkgs: nonNil(disc.SuggestedPkgs),
			KnownFeatures: nonNil(disc.KnownFeatures),
			AddedFeatures: addedFeatures,
			Proposals:     proposals,
			Previews:      previews,
		})
	case "text":
		for _, prev := range previews {
			if prev.Unified != "" {
				fmt.Print(prev.Unified)
			}
		}
		if *apply {
			fmt.Fprintf(os.Stderr, "featuretag: annotated %d method(s) across %d file(s)\n", len(patches), len(previews))
			if len(addedFeatures) > 0 {
				fmt.Fprintf(os.Stderr, "featuretag: added %v to features in %s\n", addedFeatures, featuretag.ConfigFile)
			}
		} else {
			fmt.Fprintf(os.Stderr, "featuretag: dry-run preview for %d method(s) (re-run with --apply to write files)\n", len(patches))
		}
		return nil
	default:
		return fmt.Errorf("unknown --format %q (want text or json)", *format)
	}
}

func filterDiscoveredMethods(disc *featuretag.Discovery, services, filterPkgs []string, includeTagged bool) []featuretag.EntryMethod {
	var out []featuretag.EntryMethod
	for _, sg := range disc.Services {
		if len(filterPkgs) > 0 && !matchesAnyRelPkg(filterPkgs, sg.RelPkg) {
			continue
		}
		if len(services) > 0 && !matchesServiceFilter(services, sg) {
			continue
		}
		for _, m := range sg.Methods {
			if !includeTagged && len(m.Tags) > 0 {
				continue
			}
			out = append(out, m)
		}
	}
	return out
}

func matchesAnyRelPkg(patterns []string, relPkg string) bool {
	for _, p := range patterns {
		p = strings.TrimPrefix(strings.TrimSuffix(p, "/"), "./")
		if p == relPkg || p == "..." || strings.HasSuffix(p, "/...") && (relPkg == strings.TrimSuffix(p, "/...") || strings.HasPrefix(relPkg, strings.TrimSuffix(p, "..."))) {
			return true
		}
	}
	return false
}

func matchesServiceFilter(filters []string, sg featuretag.ServiceGroup) bool {
	for _, f := range filters {
		f = strings.TrimSpace(f)
		if strings.EqualFold(f, sg.ID) || strings.EqualFold(f, sg.Receiver) {
			return true
		}
	}
	return false
}

func populateMinedTickets(dir, base, explicitTickets string, dossiers []featuretag.MethodDossier) {
	explicit := gitmine.ExtractKeys(strings.ToUpper(explicitTickets))
	branchKeys := gitmine.BranchTickets(dir)
	rangeKeys := gitmine.RangeTickets(dir, base, "HEAD")

	for i := range dossiers {
		lineKeys := gitmine.LineTickets(dir, dossiers[i].File, dossiers[i].StartLine, dossiers[i].EndLine)
		dossiers[i].MinedTickets = gitmine.MergeKeys(
			dossiers[i].Tickets,
			dossiers[i].DocTickets,
			explicit,
			lineKeys,
			branchKeys,
			rangeKeys,
		)
	}
}

func proposalsToPatches(proposals []agent.MethodProposal, keepExistingTickets bool) ([]featuretag.AnnotationPatch, []string) {
	var patches []featuretag.AnnotationPatch
	tagSet := map[string]bool{}
	var orderedTags []string
	for _, p := range proposals {
		if len(p.Tags) == 0 {
			continue
		}
		for _, t := range p.Tags {
			if t != featuretag.AllFeatures && !tagSet[t] {
				tagSet[t] = true
				orderedTags = append(orderedTags, t)
			}
		}
		patches = append(patches, featuretag.AnnotationPatch{
			File:                p.File,
			FuncName:            p.FuncName,
			FuncLine:            p.FuncLine,
			Tags:                p.Tags,
			Tickets:             p.Tickets,
			KeepExistingTickets: keepExistingTickets,
		})
	}
	return patches, orderedTags
}
