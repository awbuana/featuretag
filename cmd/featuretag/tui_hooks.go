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

var launchDashboardTUI = func(opts featuretag.Options, agentPref, modelName string) error {
	// Default to Init tab if .featuretag.yml doesn't exist yet, else Annotate tab.
	tab := tui.TabAnnotate
	if _, err := os.Stat(opts.Dir + "/" + featuretag.ConfigFile); err != nil {
		tab = tui.TabInit
	}
	return tui.Run(tui.Config{
		Opts:       opts,
		InitialTab: tab,
		AgentPref:  agentPref,
		Model:      modelName,
	})
}

var launchInitTUI = func(opts featuretag.Options, agentPref, modelName string, oneShot bool) error {
	return tui.Run(tui.Config{
		Opts:       opts,
		InitialTab: tui.TabInit,
		AgentPref:  agentPref,
		Model:      modelName,
		OneShot:    oneShot,
	})
}

var launchAnnotateTUI = func(opts featuretag.Options, agentPref, modelName string, svcs, pkgs []string, retag, oneShot bool, ticketHint string) error {
	return tui.Run(tui.Config{
		Opts:          opts,
		InitialTab:    tui.TabAnnotate,
		AgentPref:     agentPref,
		Model:         modelName,
		FilterSvcs:    svcs,
		FilterPkgs:    pkgs,
		IncludeTagged: retag,
		OneShot:       oneShot,
		TicketHint:    ticketHint,
	})
}

var launchBlastTUI = func(opts featuretag.Options, target, base, head string, worktree bool) error {
	return tui.Run(tui.Config{
		Opts:          opts,
		InitialTab:    tui.TabBlast,
		BlastTarget:   target,
		BlastBase:     base,
		BlastHead:     head,
		BlastWorktree: worktree,
	})
}
