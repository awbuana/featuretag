package main

import (
	"bytes"
	"fmt"
	"os/exec"
	"path"
	"regexp"
	"strconv"
	"strings"
)

type lineRange struct{ start, end int }

// changeSet is what a diff touched, keyed by repository-relative path.
type changeSet struct {
	files []string
	lines map[string][]lineRange // line ranges in the new version of each file
}

func repoRoot() (string, error) {
	out, err := git("", "rev-parse", "--show-toplevel")
	return strings.TrimSpace(out), err
}

// gitChanges diffs the merge base of base and head against head, or against
// the working tree when worktree is set.
func gitChanges(repo, base, head string, worktree bool) (*changeSet, error) {
	args := []string{"diff", "--unified=0", "--no-color", "--no-ext-diff", "--no-renames"}
	if worktree {
		args = append(args, base)
	} else {
		args = append(args, base+"..."+head)
	}
	out, err := git(repo, args...)
	if err != nil {
		return nil, err
	}
	return parseDiff(out), nil
}

func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

var hunkRE = regexp.MustCompile(`^@@ -\d+(?:,\d+)? \+(\d+)(?:,(\d+))? @@`)

// parseDiff reads `git diff --unified=0` output.
func parseDiff(diff string) *changeSet {
	cs := &changeSet{lines: map[string][]lineRange{}}
	cur := ""
	for _, line := range strings.Split(diff, "\n") {
		switch {
		case strings.HasPrefix(line, "diff --git "):
			cur = ""
			if i := strings.LastIndex(line, " b/"); i >= 0 {
				cs.files = append(cs.files, line[i+3:])
			}
		case strings.HasPrefix(line, "+++ "):
			cur = "" // deleted file: nothing in the new tree to map
			if p := strings.TrimPrefix(line, "+++ "); strings.HasPrefix(p, "b/") {
				cur = p[2:]
			}
		case strings.HasPrefix(line, "@@ ") && cur != "":
			m := hunkRE.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			start, _ := strconv.Atoi(m[1])
			count := 1
			if m[2] != "" {
				count, _ = strconv.Atoi(m[2])
			}
			r := lineRange{start, start + count - 1}
			if count == 0 {
				// Pure deletion after line `start`: blame the lines around the gap.
				r = lineRange{start, start + 1}
			}
			cs.lines[cur] = append(cs.lines[cur], r)
		}
	}
	return cs
}

// matchPath reports whether repository-relative path p matches pattern: a
// directory prefix ending in "/", an exact path, or a glob. A glob without
// "/" (such as *.proto) matches the base name in any directory.
func matchPath(pattern, p string) bool {
	if strings.HasSuffix(pattern, "/") {
		return strings.HasPrefix(p, pattern)
	}
	if !strings.ContainsAny(pattern, "*?[") {
		return pattern == p
	}
	if ok, _ := path.Match(pattern, p); ok {
		return true
	}
	if strings.Contains(pattern, "/") {
		return false
	}
	ok, _ := path.Match(pattern, path.Base(p))
	return ok
}

func matchAny(patterns []string, p string) bool {
	for _, pat := range patterns {
		if matchPath(pat, p) {
			return true
		}
	}
	return false
}
