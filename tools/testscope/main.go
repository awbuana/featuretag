// Command testscope picks which feature test suites a change needs.
//
// It maps a git diff to the functions it touches, walks the call graph
// backwards until it reaches functions annotated with a //ci:feature
// directive, and prints the union of their feature tags.
//
//	testscope select --base origin/main   # prints e.g. "billing,notification"
//	testscope lint                        # checks every entry point is annotated
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "select":
		err = runSelect(os.Args[2:])
	case "lint":
		err = runLint(os.Args[2:])
	case "help", "-h", "--help":
		usage()
		return
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "testscope:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `usage:
  testscope select [--base ref] [--head ref | --worktree] [--explain] [flags]
  testscope lint [--entry-pkgs grpc,worker] [flags]

select prints the features to test: a comma-separated list, "all", or an
empty line when the change reaches no feature. Run "testscope <cmd> -h" for flags.
`)
}

// common holds the flags shared by every subcommand.
type common struct {
	dir      string
	patterns string
	features string
}

func addCommon(fs *flag.FlagSet) *common {
	c := &common{}
	fs.StringVar(&c.dir, "dir", "", "module directory to analyze (default: git repository root)")
	fs.StringVar(&c.patterns, "pkgs", "./...", "comma-separated package patterns to load")
	fs.StringVar(&c.features, "features", "features.txt", "file, relative to --dir, listing known feature tags; missing file skips validation")
	return c
}

// resolve returns the git repository root and the module directory.
func (c *common) resolve() (repo, dir string, err error) {
	repo, err = repoRoot()
	if err != nil {
		return "", "", err
	}
	dir = c.dir
	if dir == "" {
		dir = repo
	}
	dir, err = filepath.Abs(dir)
	return repo, dir, err
}

func (c *common) knownFeatures(dir string) (map[string]bool, error) {
	if c.features == "" {
		return nil, nil
	}
	data, err := os.ReadFile(filepath.Join(dir, c.features))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	known := map[string]bool{}
	for _, line := range strings.Split(string(data), "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			known[line] = true
		}
	}
	return known, nil
}

func splitList(s string) []string {
	var out []string
	for _, f := range strings.Split(s, ",") {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}
