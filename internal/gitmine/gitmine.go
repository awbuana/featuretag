// Package gitmine deterministically extracts Jira issue keys from Git branch
// names, commit ranges, line history, and comments without LLM guessing.
package gitmine

import (
	"bytes"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// TicketRE matches a Jira issue key: uppercase project key (2+ chars), dash, digits.
var TicketRE = regexp.MustCompile(`\b[A-Z][A-Z0-9_]+-[0-9]+\b`)

// ExtractKeys returns all Jira issue keys in text, deduplicated in order of appearance.
func ExtractKeys(text string) []string {
	matches := TicketRE.FindAllString(text, -1)
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(matches))
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		if !seen[m] {
			seen[m] = true
			out = append(out, m)
		}
	}
	return out
}

// MergeKeys merges multiple slices of Jira keys, preserving first-seen order.
func MergeKeys(lists ...[]string) []string {
	var out []string
	seen := map[string]bool{}
	for _, list := range lists {
		for _, k := range list {
			for _, extracted := range ExtractKeys(k) {
				if !seen[extracted] {
					seen[extracted] = true
					out = append(out, extracted)
				}
			}
		}
	}
	return out
}

// BranchTickets extracts Jira keys from the current Git branch name in dir.
func BranchTickets(dir string) []string {
	branch, err := runGit(dir, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return nil
	}
	return ExtractKeys(strings.TrimSpace(branch))
}

// RangeTickets extracts Jira keys from commit messages in base..head (or HEAD commit if base is empty/invalid).
func RangeTickets(dir, base, head string) []string {
	if head == "" {
		head = "HEAD"
	}
	if base != "" {
		if out, err := runGit(dir, "log", "--no-merges", "-n", "30", "--format=%B", base+".."+head); err == nil {
			if keys := ExtractKeys(out); len(keys) > 0 {
				return keys
			}
		}
	}
	out, err := runGit(dir, "log", "-n", "1", "--format=%B", head)
	if err != nil {
		return nil
	}
	return ExtractKeys(out)
}

// LineTickets extracts Jira keys from recent commits touching [startLine, endLine]
// of absOrRelFile (if relative, resolved against dir). Returns nil if git history
// is unavailable or the file is untracked.
func LineTickets(dir, absOrRelFile string, startLine, endLine int) []string {
	if startLine <= 0 || endLine < startLine {
		return nil
	}
	root, err := runGit(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil
	}
	root = strings.TrimSpace(root)
	if eval, evalErr := filepath.EvalSymlinks(root); evalErr == nil {
		root = eval
	}

	target := absOrRelFile
	if !filepath.IsAbs(target) {
		target = filepath.Join(dir, target)
	}
	if eval, evalErr := filepath.EvalSymlinks(target); evalErr == nil {
		target = eval
	}
	rel, err := filepath.Rel(root, target)
	if err != nil || strings.HasPrefix(rel, "..") {
		return nil
	}
	spec := fmt.Sprintf("%d,%d:%s", startLine, endLine, filepath.ToSlash(rel))
	out, err := runGit(root, "log", "-n", "5", "--no-patch", "--format=%B", "-L", spec)
	if err != nil {
		return nil
	}
	return ExtractKeys(out)
}

func runGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}
