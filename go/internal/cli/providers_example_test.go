package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/providerconfig"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// documentedBlock is the only fenced block of a language in the provider
// launch section of the extension API contract.
func documentedBlock(t *testing.T, language string) string {
	t.Helper()
	raw, err := os.ReadFile("../../../contracts/extension-api.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, found := strings.Cut(string(raw), "\n## Provider launch configuration\n")
	if !found {
		t.Fatal("the contract has no provider launch section")
	}
	section, _, _ = strings.Cut(section, "\n## ")
	blocks := strings.Split(section, "\n```"+language+"\n")
	if len(blocks) != 2 {
		t.Fatalf("the section has %d %s blocks, want 1", len(blocks)-1, language)
	}
	block, _, closed := strings.Cut(blocks[1], "\n```\n")
	if !closed {
		t.Fatalf("the %s block is not closed", language)
	}
	return block + "\n"
}

// TestDocumentedProvidersExampleLaunches copies the contract's providers.toml
// example as a person would, then checks the launch it gives and the
// documented `providers show --json` document.
func TestDocumentedProvidersExampleLaunches(t *testing.T) {
	world := t.TempDir()
	root := home.Root{Dir: world, Config: filepath.Join(world, "config.json")}
	executable := filepath.Join(world, "claude")
	if err := os.WriteFile(executable, []byte("#!/bin/sh\nexit 96\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(world, providerconfig.FileName)
	if err := os.WriteFile(path, []byte(documentedBlock(t, "toml")), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", world)
	t.Setenv("DISABLE_AUTOUPDATER", "inherited")
	t.Setenv(flavor.EnvHome, world)

	providers, failure := readLaunchProviders(root)
	if failure != nil {
		t.Fatalf("the documented example is invalid: %s", failure.Message)
	}
	if got := providers.ChildEnvironment("claude"); !slices.Equal(got, []string{"DISABLE_AUTOUPDATER=1"}) {
		t.Fatalf("example environment = %q", got)
	}
	inv, failure := parse([]string{"run", "--", "Member", "claude"})
	if failure != nil {
		t.Fatal(failure)
	}
	plan, failure := prepareRun(t.Context(), root, inv, runCallerHosts{}, providers)
	if failure != nil {
		t.Fatal(failure)
	}
	if plan.command.Path != executable || !slices.Equal(plan.command.Args, []string{"--verbose"}) {
		t.Fatalf("example command = %q %q", plan.command.Path, plan.command.Args)
	}
	if !slices.Contains(plan.command.Env, "DISABLE_AUTOUPDATER=1") || slices.Contains(plan.command.Env, "DISABLE_AUTOUPDATER=inherited") {
		t.Fatal("the example did not replace the inherited variable")
	}

	type document struct {
		File      map[string]any   `json:"file"`
		Providers []map[string]any `json:"providers"`
	}
	var documented, shown document
	if err := json.Unmarshal([]byte(documentedBlock(t, "json")), &documented); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	app := application{hookFlusherExecutable: filepath.Join(world, "unmanaged")}
	if status := app.run(t.Context(), []string{"providers", "show", "--json"}, &stdout, &stderr); status != 0 {
		t.Fatalf("providers show = %d: %s", status, stderr.String())
	}
	if err := json.Unmarshal(stdout.Bytes(), &shown); err != nil {
		t.Fatal(err)
	}
	documented.File["path"] = path
	if !reflect.DeepEqual(shown.File, documented.File) {
		t.Fatalf("file = %v; documented %v", shown.File, documented.File)
	}
	fromFile := slices.DeleteFunc(shown.Providers, func(row map[string]any) bool {
		return row["command"].(map[string]any)["source"] != "file"
	})
	if !reflect.DeepEqual(fromFile, documented.Providers) {
		t.Fatalf("providers from the file = %v; documented %v", fromFile, documented.Providers)
	}
}

// TestProvidersShowNamesTheMissingFile checks each place the global directory
// can come from: the path is named, the later places are not tried, and
// nothing is created.
func TestProvidersShowNamesTheMissingFile(t *testing.T) {
	type place struct{ name, explicit, xdg, dir string }
	const explicit, xdg = "explicit", "xdg"
	fallback := filepath.Join(flavor.DefaultRoot...)
	places := []place{
		{"the TMT home variable", explicit, xdg, explicit},
		{"the user's default", "", "", fallback},
	}
	if flavor.NativeCompatible {
		places = append(places, place{"XDG_CONFIG_HOME", "", xdg, filepath.Join(xdg, "tmt")})
	}
	for _, row := range places {
		t.Run(row.name, func(t *testing.T) {
			world := t.TempDir()
			under := func(name string) string {
				if name == "" {
					return ""
				}
				return filepath.Join(world, name)
			}
			t.Setenv("HOME", world)
			t.Setenv("XDG_CONFIG_HOME", under(row.xdg))
			t.Setenv("TMT_HOME", "")
			t.Setenv(flavor.EnvHome, under(row.explicit))
			want := filepath.Join(world, row.dir, "providers.toml")
			// A file in a later place must not be used or reported.
			if row.dir != fallback {
				later := filepath.Join(world, fallback)
				if err := os.MkdirAll(later, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(later, "providers.toml"), []byte("[pi]\ncommand = ['later']\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			before := rootEntries(t, world)
			show := func(args ...string) string {
				t.Helper()
				var stdout, stderr bytes.Buffer
				app := application{hookFlusherExecutable: filepath.Join(world, "unmanaged")}
				if status := app.run(t.Context(), append([]string{"providers", "show"}, args...), &stdout, &stderr); status != 0 || stderr.Len() != 0 {
					t.Fatalf("providers show %v = %d: %s", args, status, stderr.String())
				}
				return stdout.String()
			}
			text := show()
			if !strings.HasPrefix(text, "No providers.toml found. TMT would read: "+want+"\nagy\n") || strings.Contains(text, "later") {
				t.Fatalf("text = %s", text)
			}
			var document struct{ File map[string]any }
			if err := json.Unmarshal([]byte(show("--json")), &document); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(document.File, map[string]any{"path": want, "exists": false}) {
				t.Fatalf("file = %v; want %s", document.File, want)
			}
			if after := rootEntries(t, world); after != before {
				t.Fatalf("providers show changed the home: %q -> %q", before, after)
			}
			if _, err := os.Stat(filepath.Dir(want)); !os.IsNotExist(err) {
				t.Fatalf("providers show created the global directory: %v", err)
			}
		})
	}
}
