package featuretag

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Options configures [Select] and [Lint]. Start from [DefaultOptions].
type Options struct {
	// Dir is the Go module to analyze. FeaturesFile and the AllOn, Ignore
	// and EntryPkgs paths are relative to it.
	Dir string

	// Patterns are the packages to load, as for "go list".
	Patterns []string

	// FeaturesFile, relative to Dir, lists the allowed feature tags, one per
	// line ("#" starts a comment); directives naming any other tag are then
	// errors. Empty (the default) allows every tag. A file that is named but
	// missing is an error, so a wrong path cannot silently turn the check off.
	FeaturesFile string

	// Algo is the call graph algorithm. "vta" follows which concrete types
	// flow into each interface value. "cha" links an interface call to every
	// implementation in the program: more edges, never fewer.
	Algo string

	// AllOn lists changed paths that select every feature: a directory
	// prefix ending in "/", an exact path, or a glob. A glob without "/"
	// matches the base name in any directory.
	AllOn []string

	// Ignore lists changed paths that select nothing, in the same syntax.
	Ignore []string

	// FailOpen selects every feature when a changed function reaches no
	// annotated entry point, so an unmapped change runs everything rather
	// than nothing.
	FailOpen bool

	// EntryPkgs are the packages whose exported methods must carry a
	// directive; Lint checks them. Paths are relative to the module path:
	// "grpc" (exactly), "grpc/..." (grpc and below), globs per segment such
	// as "internal/*/handler", or "..." for every package.
	EntryPkgs []string

	// RequireTicket makes Lint report entry points in EntryPkgs whose
	// annotation names no Jira ticket (//featuretag:billing // PAY-123).
	RequireTicket bool
}

// DefaultOptions analyzes the module in the current directory with VTA,
// allows any feature tag, treats go.mod, go.sum and .proto changes as
// affecting every feature, and fails open.
func DefaultOptions() Options {
	return Options{
		Dir:      ".",
		Patterns: []string{"./..."},
		Algo:     "vta",
		AllOn:    []string{"go.mod", "go.sum", "*.proto"},
		FailOpen: true,
	}
}

func (o Options) absDir() (string, error) {
	dir, err := filepath.Abs(o.Dir)
	if err != nil {
		return "", err
	}
	return realPath(dir), nil
}

func (o Options) knownFeatures(dir string) (map[string]bool, error) {
	if o.FeaturesFile == "" {
		return nil, nil
	}
	data, err := os.ReadFile(filepath.Join(dir, o.FeaturesFile))
	if err != nil {
		return nil, fmt.Errorf("features file: %w", err)
	}
	known := map[string]bool{}
	for _, line := range strings.Split(string(data), "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			known[line] = true
		}
	}
	return known, nil
}
