package cli

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/providerconfig"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

// providerConfigFailure is native provider_config_command::failure.
func providerConfigFailure(err *providerconfig.Error) *output.Failure {
	return &output.Failure{Code: "PROVIDER_CONFIG_INVALID", Message: err.Error(), Status: 1}
}

// runProvidersShow is native provider_config_command::show: a local,
// read-only view that opens no database and runs no other effect.
func runProvidersShow(root home.Root) output.Report {
	config, failure := providerconfig.Read(root.Dir)
	if failure != nil {
		return providerConfigFailure(failure)
	}
	return providersReport{config.Show()}
}

type providersReport struct{ providers []providerconfig.Defaults }

func (r providersReport) ExitStatus() int            { return 0 }
func (r providersReport) HumanStream() output.Stream { return output.Stdout }
func (r providersReport) JSON() any                  { return map[string]any{"providers": r.providers} }

func (r providersReport) Human(w io.Writer) error {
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
