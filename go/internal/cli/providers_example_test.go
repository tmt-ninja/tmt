package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/providerconfig"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

const providersContract = "../../../contracts/extension-api.md"

// documentedProvidersExample is the one TOML block of the contract's provider
// launch section, exactly as a reader copies it.
func documentedProvidersExample(t *testing.T) string {
	t.Helper()
	document, err := os.ReadFile(providersContract)
	if err != nil {
		t.Fatal(err)
	}
	_, section, found := strings.Cut(string(document), "\n## Provider launch configuration\n")
	if !found {
		t.Fatal("the contract has no provider launch section")
	}
	section, _, _ = strings.Cut(section, "\n## ")
	if count := strings.Count(section, "\n```toml\n"); count != 1 {
		t.Fatalf("the section has %d TOML examples, want 1", count)
	}
	_, example, _ := strings.Cut(section, "\n```toml\n")
	example, _, found = strings.Cut(example, "\n```\n")
	if !found {
		t.Fatal("the TOML example is not closed")
	}
	return example + "\n"
}

// TestDocumentedProvidersExampleLaunchesAsWritten loads the contract's example
// through the real reader and prepares the launch the contract describes, so
// an example that breaks a rule of the file, or no longer does what the text
// says, fails here.
func TestDocumentedProvidersExampleLaunchesAsWritten(t *testing.T) {
	world := t.TempDir()
	root := home.Root{Dir: world, Config: filepath.Join(world, "config.json")}
	claude := filepath.Join(world, "claude")
	if err := os.WriteFile(claude, []byte("#!/bin/sh\nexit 96\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(world, providerconfig.FileName), []byte(documentedProvidersExample(t)), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", world)
	t.Setenv("EXAMPLE_SETTING", "from the shell")
	t.Setenv("EXAMPLE_UNTOUCHED", "kept")
	providers, failure := readLaunchProviders(root)
	if failure != nil {
		t.Fatalf("the documented example is refused: %s", failure.Message)
	}
	inv, failure := parse([]string{"run", "--", "reviewer", "claude"})
	if failure != nil {
		t.Fatal(failure)
	}
	plan, failure := prepareRun(t.Context(), root, inv, runCallerHosts{}, providers)
	if failure != nil {
		t.Fatalf("launch: %+v", failure)
	}
	if plan.command.Path != claude || !slices.Equal(plan.command.Args, []string{"--verbose"}) {
		t.Fatalf("command = %q %q", plan.command.Path, plan.command.Args)
	}
	for key, want := range map[string]string{"EXAMPLE_SETTING": "500000", "EXAMPLE_UNTOUCHED": "kept", "PATH": world} {
		if got, ok := invoke.EnvValue(plan.command.Env, key); !ok || got != want {
			t.Fatalf("child %s = %q, %v; want %q", key, got, ok, want)
		}
	}
	if got := os.Getenv("EXAMPLE_SETTING"); got != "from the shell" {
		t.Fatalf("the caller's environment changed: %q", got)
	}
}
