package main

import (
	"os"

	"github.com/awbuana/featuretag"
	"github.com/awbuana/featuretag/internal/tui"
)

func isInteractiveTTY() bool {
	inInfo, err := os.Stdin.Stat()
	if err != nil || (inInfo.Mode()&os.ModeCharDevice) == 0 {
		return false
	}
	outInfo, err := os.Stdout.Stat()
	if err != nil || (outInfo.Mode()&os.ModeCharDevice) == 0 {
		return false
	}
	return true
}

// launchWizardTUI onboards an unconfigured repository, and otherwise goes
// straight to labeling new handlers.
var launchWizardTUI = func(opts featuretag.Options, config, agentPref, modelName string) error {
	return tui.Run(tui.Config{Opts: opts, ConfigFile: config, AgentPref: agentPref, Model: modelName})
}

// launchInitTUI always runs the full onboarding wizard.
var launchInitTUI = func(opts featuretag.Options, config, agentPref, modelName string) error {
	return tui.Run(tui.Config{Opts: opts, ConfigFile: config, AgentPref: agentPref, Model: modelName, Setup: true})
}

var launchAnnotateTUI = func(opts featuretag.Options, config, agentPref, modelName string, svcs, pkgs []string, retag bool, ticketHint string) error {
	return tui.Run(tui.Config{
		Opts:          opts,
		ConfigFile:    config,
		AgentPref:     agentPref,
		Model:         modelName,
		FilterSvcs:    svcs,
		FilterPkgs:    pkgs,
		IncludeTagged: retag,
		TicketHint:    ticketHint,
	})
}
