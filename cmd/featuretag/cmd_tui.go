package main

import (
	"flag"
)

func runTUI(args []string) error {
	fs := flag.NewFlagSet("tui", flag.ExitOnError)
	f := newOptionFlags(fs)
	agentPref := fs.String("agent", "auto", "AI CLI backend: auto, agy, claude, or none")
	modelFlag := fs.String("model", "", "optional model override for agy or claude")
	o, err := f.options(args)
	if err != nil {
		return err
	}
	return launchWizardTUI(o, f.config, *agentPref, *modelFlag)
}
