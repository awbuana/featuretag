package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/awbuana/featuretag/skills"
)

func runSkill(args []string) error {
	sub := "install"
	rest := args
	if len(args) > 0 && args[0] != "" && args[0][0] != '-' {
		sub = args[0]
		rest = args[1:]
	}

	switch sub {
	case "install":
		return runSkillInstall(rest)
	case "print", "show":
		_, err := os.Stdout.Write(skills.SkillMarkdown())
		return err
	case "stop-hook":
		fs := flag.NewFlagSet("skill stop-hook", flag.ExitOnError)
		agent := fs.String("agent", "agy", "hook protocol: agy or claude")
		_ = fs.Parse(rest)
		return skills.RunStopHook(*agent, os.Stdin, os.Stdout)
	default:
		return fmt.Errorf("unknown skill subcommand %q (want install, show, or stop-hook)", sub)
	}
}

func runSkillInstall(args []string) error {
	fs := flag.NewFlagSet("skill install", flag.ExitOnError)
	dir := fs.String("dir", ".", "workspace directory where .agents/ and/or .claude/ live")
	target := fs.String("target", "all", "agent ecosystem: agy, claude, or all")
	global := fs.Bool("global", false, "install into global user skill directories (~/.gemini/config/skills / ~/.claude/skills)")
	withRule := fs.Bool("with-rule", false, "also install workspace rule (.agents/rules/featuretag.md); use --agents-md for the AGENTS.md rule")
	agentsMD := fs.Bool("agents-md", false, "allow adding/updating idempotent featuretag guidelines in root AGENTS.md")
	noAgentsMD := fs.Bool("no-agents-md", false, "do not prompt or edit root AGENTS.md")
	withHook := fs.Bool("with-hook", false, "also install Stop lint hook (.agents/hooks.json / .claude/settings.json) and git pre-commit check")
	format := fs.String("format", "text", `output: "text" or "json"`)
	_ = fs.Parse(reorderFlagsFirst(fs, args))

	allowAgentsMD := *agentsMD && !*noAgentsMD
	if !*global && !*agentsMD && !*noAgentsMD && *format == "text" && isInteractiveTTY() {
		allowAgentsMD = promptAllowAgentsMD(*dir, os.Stdin, os.Stderr)
	}

	res, err := skills.Install(skills.InstallOptions{
		Dir:      *dir,
		Target:   skills.Target(*target),
		Global:   *global,
		WithRule: *withRule,
		AgentsMD: allowAgentsMD,
		WithHook: *withHook,
	})
	if err != nil {
		return err
	}
	switch *format {
	case "text":
		for _, p := range res.Written {
			fmt.Fprintf(os.Stderr, "featuretag: wrote %s\n", p)
		}
		return nil
	case "json":
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(res)
	default:
		return fmt.Errorf("unknown --format %q (want text or json)", *format)
	}
}

func promptAllowAgentsMD(dir string, in io.Reader, errOut io.Writer) bool {
	if skills.HasAgentsMDRule(dir) {
		fmt.Fprint(errOut, "Allow featuretag to refresh its existing guidelines section in AGENTS.md? [Y/n]: ")
		line, _ := bufio.NewReader(in).ReadString('\n')
		ans := strings.ToLower(strings.TrimSpace(line))
		return ans == "" || ans == "y" || ans == "yes"
	}
	fmt.Fprint(errOut, "Allow featuretag to add annotation & RPC field blast-radius guidelines to AGENTS.md? [y/N]: ")
	line, _ := bufio.NewReader(in).ReadString('\n')
	ans := strings.ToLower(strings.TrimSpace(line))
	return ans == "y" || ans == "yes"
}
