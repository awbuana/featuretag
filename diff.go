package featuretag

import (
	"bytes"
	"fmt"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// LineRange is an inclusive range of line numbers.
type LineRange struct{ Start, End int }

// Diff is what a change touched. Paths are absolute.
type Diff struct {
	Files []string               // every changed file, deleted ones included
	Lines map[string][]LineRange // changed lines in the new version of each file
}

// GitDiff returns the changes on head since its merge base with base, as
// "git diff base...head" shows them. dir is any directory in the repository.
func GitDiff(dir, base, head string) (*Diff, error) {
	return gitDiff(dir, base+"..."+head)
}

// GitWorktreeDiff returns the changes in the working tree relative to base.
// Untracked files are not included.
func GitWorktreeDiff(dir, base string) (*Diff, error) {
	return gitDiff(dir, base)
}

func gitDiff(dir, rev string) (*Diff, error) {
	root, err := git(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, err
	}
	out, err := git(dir, "diff", "--unified=0", "--no-color", "--no-ext-diff", "--no-renames", rev)
	if err != nil {
		return nil, err
	}
	return ParseDiff(out, strings.TrimSpace(root)), nil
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

// ParseDiff reads "git diff --unified=0" output whose paths are relative to
// root, normally the repository root.
func ParseDiff(text, root string) *Diff {
	root = realPath(root)
	d := &Diff{Lines: map[string][]LineRange{}}
	cur := ""
	for _, line := range strings.Split(text, "\n") {
		switch {
		case strings.HasPrefix(line, "diff --git "):
			cur = ""
			if i := strings.LastIndex(line, " b/"); i >= 0 {
				d.Files = append(d.Files, filepath.Join(root, line[i+3:]))
			}
		case strings.HasPrefix(line, "+++ "):
			cur = "" // deleted file: nothing in the new tree to map
			if p := strings.TrimPrefix(line, "+++ "); strings.HasPrefix(p, "b/") {
				cur = filepath.Join(root, p[2:])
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
			r := LineRange{start, start + count - 1}
			if count == 0 {
				// Pure deletion after line `start`: blame the lines around the gap.
				r = LineRange{start, start + 1}
			}
			d.Lines[cur] = append(d.Lines[cur], r)
		}
	}
	return d
}

// matchPath reports whether slash-separated relative path p matches pattern:
// a directory prefix ending in "/", an exact path, or a glob. A glob without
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
