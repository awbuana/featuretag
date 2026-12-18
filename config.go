package featuretag

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// ConfigFile is the configuration file LoadOptions reads from the module
// directory when no other file is named.
const ConfigFile = ".featuretag.yml"

// fileConfig mirrors Options. Pointer and nil-slice fields tell "not set"
// apart from an explicit zero value, so the file only overrides what it names.
type fileConfig struct {
	Patterns     []string `yaml:"patterns"`
	Features     []string `yaml:"features"`
	Agent        *string  `yaml:"agent"`
	FeaturesFile any      `yaml:"features_file"` // removed; kept to explain the error
	Algo         *string  `yaml:"algo"`
	AllOn        []string `yaml:"all_on"`
	Ignore       []string `yaml:"ignore"`
	FailOpen     *bool    `yaml:"fail_open"`
	EntryPkgs    []string `yaml:"entry_pkgs"`
	Jira         struct {
		RequireTicket *bool `yaml:"require_ticket"`
	} `yaml:"jira"`
}

// LoadOptions returns DefaultOptions for the module in dir, overridden by its
// configuration file: file if given (relative to dir), else ConfigFile when it
// exists. Unknown keys are errors, so a typo cannot silently drop a setting.
//
//	# .featuretag.yml
//	entry_pkgs: [grpc/..., worker]
//	all_on: [go.mod, go.sum, store/pg/migrations/]
//	jira:
//	  require_ticket: true
func LoadOptions(dir, file string) (Options, error) {
	o := DefaultOptions()
	o.Dir = dir
	explicit := file != ""
	if !explicit {
		file = ConfigFile
	}
	data, err := os.ReadFile(filepath.Join(dir, file))
	if errors.Is(err, os.ErrNotExist) && !explicit {
		return o, nil
	}
	if err != nil {
		return o, err
	}

	var c fileConfig
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil && !errors.Is(err, io.EOF) {
		return o, fmt.Errorf("%s: %w", file, err)
	}
	if c.Patterns != nil {
		o.Patterns = c.Patterns
	}
	if c.FeaturesFile != nil {
		return o, fmt.Errorf("%s: features_file was removed: delete it and list the names under features:, for example features: [billing, login]", file)
	}
	for _, f := range c.Features {
		if !tagRE.MatchString(f) || f == AllFeatures {
			return o, fmt.Errorf("%s: invalid feature %q: use lowercase letters, digits, - and _ (%q is built in)", file, f, AllFeatures)
		}
	}
	o.Features = c.Features
	if c.Agent != nil {
		if *c.Agent != "agy" && *c.Agent != "claude" {
			return o, fmt.Errorf("%s: unknown agent %q (want agy or claude)", file, *c.Agent)
		}
		o.Agent = *c.Agent
	}
	if c.Algo != nil {
		o.Algo = *c.Algo
	}
	if c.AllOn != nil {
		o.AllOn = c.AllOn
	}
	if c.Ignore != nil {
		o.Ignore = c.Ignore
	}
	if c.FailOpen != nil {
		o.FailOpen = *c.FailOpen
	}
	if c.EntryPkgs != nil {
		o.EntryPkgs = c.EntryPkgs
	}
	if c.Jira.RequireTicket != nil {
		o.RequireTicket = *c.Jira.RequireTicket
	}
	return o, nil
}
