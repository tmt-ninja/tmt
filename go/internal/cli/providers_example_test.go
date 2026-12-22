package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/providerconfig"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// documentedProviderExample is the one TOML block of the contract's provider
// launch configuration section, as a person would copy it.
func documentedProviderExample(t *testing.T) string {
	t.Helper()
	document, err := os.ReadFile("../../../contracts/extension-api.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, found := strings.Cut(string(document), "\n## Provider launch configuration\n")
	if !found {
		t.Fatal("the provider launch configuration section is missing")
	}
	section, _, _ = strings.Cut(section, "\n## ")
	blocks := strings.Split(section, "\n```toml\n")
	if len(blocks) != 2 {
		t.Fatalf("the section has %d TOML examples, want 1", len(blocks)-1)
	}
	example, _, closed := strings.Cut(blocks[1], "\n```\n")
	if !closed {
		t.Fatal("the TOML example is not closed")
	}
	return example + "\n"
}

// TestDocumentedProviderExampleLaunches reads the contract's example through
// the real reader and checks the command and environment a new run gets (#7434).
func TestDocumentedProviderExampleLaunches(t *testing.T) {
	world := t.TempDir()
	root := home.Root{Dir: world, Config: filepath.Join(world, "config.json")}
	claude := filepath.Join(world, "claude")
	if err := os.WriteFile(claude, []byte("#!/bin/sh\nexit 96\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(world, providerconfig.FileName), []byte(documentedProviderExample(t)), 0o600); err != nil {
		t.Fatal(err)
	}
	providers, failure := readLaunchProviders(root)
	if failure != nil {
		t.Fatalf("the documented example is refused: %s", failure.Message)
	}
	t.Setenv("PATH", world)
	inv, failure := parse([]string{"run", "--", "alice", "claude"})
	if failure != nil {
		t.Fatal(failure)
	}
	plan, failure := prepareRun(t.Context(), root, inv, runCallerHosts{}, providers)
	if failure != nil {
		t.Fatalf("%+v", failure)
	}
	if plan.command.Path != claude || !slices.Equal(plan.command.Args, []string{"--verbose"}) ||
		!slices.Contains(plan.command.Env, "BASH_DEFAULT_TIMEOUT_MS=600000") {
		t.Fatalf("the documented example launches %q %q, env applied %v", plan.command.Path, plan.command.Args,
			slices.Contains(plan.command.Env, "BASH_DEFAULT_TIMEOUT_MS=600000"))
	}
}

// TestProvidersShowNamesTheFileItReads covers each place the global directory
// comes from, with and without a file (#7434).
func TestProvidersShowNamesTheFileItReads(t *testing.T) {
	scratch := t.TempDir()
	user := filepath.Join(scratch, "user")
	xdg := filepath.Join(scratch, "xdg")
	explicit := filepath.Join(scratch, "explicit")
	for _, row := range []struct {
		name string
		env  map[string]string
		dir  string
	}{
		{"home variable", map[string]string{flavor.EnvHome: explicit, "XDG_CONFIG_HOME": xdg}, explicit},
		{"XDG", map[string]string{flavor.EnvHome: "", "XDG_CONFIG_HOME": xdg}, filepath.Join(xdg, "tmt")},
		{"user home", map[string]string{flavor.EnvHome: "", "XDG_CONFIG_HOME": ""},
			filepath.Join(append([]string{user}, flavor.DefaultRoot...)...)},
	} {
		t.Run(row.name, func(t *testing.T) {
			// Only the native build reads XDG_CONFIG_HOME.
			if row.name == "XDG" && !flavor.NativeCompatible {
				t.Skip("the isolated build does not read XDG_CONFIG_HOME")
			}
			resolved, err := home.Resolve(func(key string) (string, bool) { value, ok := row.env[key]; return value, ok }, user)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(row.dir, providerconfig.FileName)
			check := func(exists bool, note string) {
				t.Helper()
				report := runProvidersShow(resolved)
				var human bytes.Buffer
				if err := report.(providersReport).Human(&human); err != nil {
					t.Fatal(err)
				}
				if first, _, _ := strings.Cut(human.String(), "\n"); first != "file "+path+note {
					t.Fatalf("human first line %q", first)
				}
				want := fmt.Sprintf(`"file":{"path":%s,"exists":%t}`, plainJSON(path), exists)
				if document := plainJSON(report.(providersReport).JSON()); !strings.Contains(document, want) {
					t.Fatalf("JSON %s lacks %s", document, want)
				}
			}
			check(false, " (not found; detected defaults apply)")
			if _, err := os.Lstat(row.dir); !os.IsNotExist(err) {
				t.Fatalf("show created the directory: %v", err)
			}
			if err := os.MkdirAll(row.dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			check(true, "")
		})
	}
}
