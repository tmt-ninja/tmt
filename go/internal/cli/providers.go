package cli

import (
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/providerconfig"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

// providerConfigFailure is native provider_config_command::failure.
func providerConfigFailure(err *providerconfig.Error) *output.Failure {
	return &output.Failure{Code: "PROVIDER_CONFIG_INVALID", Message: err.Error(), Status: 1}
}

// runProvidersShow is native provider_config_command::show: a local,
// read-only view that opens no database and runs no other effect. It names the
// file it reads, so a person can create one where none exists.
func runProvidersShow(root home.Root) output.Report {
	config, failure := providerconfig.Read(root.Dir)
	if failure != nil {
		return providerConfigFailure(failure)
	}
	file := providersFile{Path: filepath.Join(root.Dir, providerconfig.FileName), Exists: config.Found()}
	return providersReport{file, config.Show()}
}

type providersFile struct {
	Path   string `json:"path"`
	Exists bool   `json:"exists"`
}

type providersReport struct {
	file      providersFile
	providers []providerconfig.Defaults
}

func (r providersReport) ExitStatus() int            { return 0 }
func (r providersReport) HumanStream() output.Stream { return output.Stdout }
func (r providersReport) JSON() any {
	return map[string]any{"file": r.file, "providers": r.providers}
}

func (r providersReport) Human(w io.Writer) error {
	missing := ""
	if !r.file.Exists {
		missing = " (not found)"
	}
	if _, err := fmt.Fprintf(w, "file %s%s\n", r.file.Path, missing); err != nil {
		return err
	}
	for _, provider := range r.providers {
		command := plainJSON(provider.Command.Value)
		if _, err := fmt.Fprintf(w, "%s\n  command [%s] %s\n", provider.Provider, provider.Command.Source, command); err != nil {
			return err
		}
		for _, key := range slices.Sorted(maps.Keys(provider.Env)) {
			value := plainJSON(provider.Env[key].Value)
			if _, err := fmt.Fprintf(w, "  env.%s [%s] %s\n", key, provider.Env[key].Source, value); err != nil {
				return err
			}
		}
	}
	return nil
}

// plainJSON is serde_json::to_string: compact, without HTML escaping.
func plainJSON(value any) string { return strings.TrimSuffix(callerContextJSON(value), "\n") }

// readLaunchProviders is native run_observed's providers.toml read: an
// invalid file refuses a run or resume before anything is launched.
func readLaunchProviders(root home.Root) (providerconfig.Config, *output.Failure) {
	config, failure := providerconfig.Read(root.Dir)
	if failure != nil {
		return providerconfig.Config{}, providerConfigFailure(failure)
	}
	return config, nil
}

// providerEnvChangesChild is native run.rs file_env_changes_child: a file
// variable differs from the launcher's own environment.
func providerEnvChangesChild(entries []string, lookup func(string) (string, bool)) bool {
	for _, entry := range entries {
		key, value, _ := strings.Cut(entry, "=")
		if current, ok := lookup(key); !ok || current != value {
			return true
		}
	}
	return false
}

// providerEnvChannelRefused is native channel.rs's refusal of a required
// channel when providers.toml changes the child environment.
func providerEnvChannelRefused() *output.Failure {
	return bindingFailure("CHANNEL_UNSUPPORTED",
		"Provider env from providers.toml changes the child environment and is unsupported by message channels.", 1)
}

// providerProbeLookup is native ProviderEnvironment::with_child_overrides:
// the provider trees a probe reads, as the child would see them. A file's
// HOME applies when nonempty, PATH always, and a provider directory variable
// is set, or unset when empty; other variables do not move a provider tree.
func providerProbeLookup(lookup func(string) (string, bool), entries []string) func(string) (string, bool) {
	if len(entries) == 0 {
		return lookup
	}
	type override struct {
		value string
		set   bool
	}
	overrides := map[string]override{}
	for _, entry := range entries {
		key, value, _ := strings.Cut(entry, "=")
		switch {
		case key == "HOME" && value != "", key == "PATH":
			overrides[key] = override{value, true}
		case invoke.IsProviderHomeKey(key):
			overrides[key] = override{value, value != ""}
		}
	}
	return func(key string) (string, bool) {
		if found, ok := overrides[key]; ok {
			return found.value, found.set
		}
		return lookup(key)
	}
}
