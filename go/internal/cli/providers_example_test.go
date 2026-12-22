package cli

import (
	"bytes"
	"encoding/json"
	"io/fs"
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

// providersShown is the `providers show --json` document.
type providersShown struct {
	File      providerconfig.Location   `json:"file"`
	Providers []providerconfig.Defaults `json:"providers"`
}

func showProviders(t *testing.T, args ...string) string {
	t.Helper()
	var stdout, stderr bytes.Buffer
	app := application{hookFlusherExecutable: filepath.Join(t.TempDir(), "unmanaged")}
	if status := app.run(t.Context(), append([]string{"providers", "show"}, args...), &stdout, &stderr); status != 0 || stderr.Len() != 0 {
		t.Fatalf("providers show %v = %d, %s", args, status, stderr.String())
	}
	return stdout.String()
}

func decodeProvidersShown(t *testing.T, text string) providersShown {
	t.Helper()
	var shown providersShown
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&shown); err != nil {
		t.Fatalf("%v: %s", err, text)
	}
	return shown
}

// contractProviderBlock is the only fenced block of a language in the
// contract's "Provider launch configuration" section.
func contractProviderBlock(t *testing.T, language string) string {
	t.Helper()
	data, err := os.ReadFile("../../../contracts/extension-api.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, found := strings.Cut(string(data), "\n## Provider launch configuration\n")
	if !found {
		t.Fatal("the contract has no provider launch configuration section")
	}
	section, _, _ = strings.Cut(section, "\n## ")
	blocks := strings.Split(section, "\n```"+language+"\n")
	if len(blocks) != 2 {
		t.Fatalf("the section has %d %s blocks, want 1", len(blocks)-1, language)
	}
	body, _, closed := strings.Cut(blocks[1], "\n```\n")
	if !closed {
		t.Fatalf("the %s block is not closed", language)
	}
	return body + "\n"
}

// TestContractProvidersExampleLaunches copies the documented providers.toml
// verbatim, reads it as a launch does and checks the command and environment
// that `tmt run` prepares, and the documented `providers show` sample.
func TestContractProvidersExampleLaunches(t *testing.T) {
	world := t.TempDir()
	root := home.Root{Dir: filepath.Join(world, "root"), Config: filepath.Join(world, "root", "config.json")}
	bin := filepath.Join(world, "bin")
	for _, dir := range []string{root.Dir, bin} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	executable := filepath.Join(bin, "claude")
	if err := os.WriteFile(executable, []byte("#!/bin/sh\nexit 96\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root.Dir, providerconfig.FileName)
	if err := os.WriteFile(file, []byte(contractProviderBlock(t, "toml")), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", world)
	t.Setenv("TMT_HOME", filepath.Join(world, "native-unused"))
	t.Setenv(flavor.EnvHome, root.Dir)
	t.Setenv("PATH", bin)
	t.Setenv("CLAUDE_AUTOCOMPACT_PCT_OVERRIDE", "50")

	providers, failure := readLaunchProviders(root)
	if failure != nil {
		t.Fatalf("the documented example is refused: %+v", failure)
	}
	inv, failure := parse([]string{"run", "worker", "claude"})
	if failure != nil {
		t.Fatal(failure)
	}
	plan, failure := prepareRun(t.Context(), root, inv, runCallerHosts{}, providers)
	if failure != nil {
		t.Fatalf("%+v", failure)
	}
	if plan.command.Path != executable || !slices.Equal(plan.command.Args, []string{"--model", "sonnet"}) {
		t.Fatalf("command = %q %q", plan.command.Path, plan.command.Args)
	}
	var values []string
	for _, entry := range plan.command.Env {
		if strings.HasPrefix(entry, "CLAUDE_AUTOCOMPACT_PCT_OVERRIDE=") {
			values = append(values, entry)
		}
	}
	if !slices.Equal(values, []string{"CLAUDE_AUTOCOMPACT_PCT_OVERRIDE=80"}) {
		t.Fatalf("environment = %q", values)
	}

	sample := decodeProvidersShown(t, contractProviderBlock(t, "json"))
	shown := decodeProvidersShown(t, showProviders(t, "--json"))
	if len(sample.Providers) != 1 || !sample.File.Exists || filepath.Base(sample.File.Path) != providerconfig.FileName {
		t.Fatalf("documented sample = %+v", sample)
	}
	if shown.File != (providerconfig.Location{Path: file, Exists: true}) {
		t.Fatalf("file = %+v", shown.File)
	}
	index := slices.IndexFunc(shown.Providers, func(entry providerconfig.Defaults) bool {
		return entry.Provider == sample.Providers[0].Provider
	})
	if index < 0 || !reflect.DeepEqual(shown.Providers[index], sample.Providers[0]) {
		t.Fatalf("documented %+v, shown %+v", sample.Providers[0], shown.Providers)
	}
}

// TestProvidersShowNamesTheFileItWouldRead checks each lookup place, in text
// and JSON, with no file there: it names that path, creates nothing and does
// not fall through to a file in a later place.
func TestProvidersShowNamesTheFileItWouldRead(t *testing.T) {
	for _, row := range []struct {
		name, home, xdg string
		want            []string // below the scratch directory
		later           []string // a later place that holds a file
	}{
		{"data root", "root", "xdg", []string{"root"}, []string{"xdg", "tmt"}},
		{"XDG_CONFIG_HOME", "", "xdg", []string{"xdg", "tmt"}, []string{"user", ".config", "tmt"}},
		{"home directory", "", "", []string{"user", ".config", "tmt"}, nil},
	} {
		t.Run(row.name, func(t *testing.T) {
			scratch := t.TempDir()
			place := func(below []string) string {
				return filepath.Join(append(append([]string{scratch}, below...), providerconfig.FileName)...)
			}
			value := func(name string) string {
				if name == "" {
					return ""
				}
				return filepath.Join(scratch, name)
			}
			want := place(row.want)
			if row.home == "" && !flavor.NativeCompatible {
				// The isolated build has one default root and ignores XDG_CONFIG_HOME.
				want = place(append([]string{"user"}, flavor.DefaultRoot...))
			}
			t.Setenv("HOME", filepath.Join(scratch, "user"))
			t.Setenv("XDG_CONFIG_HOME", value(row.xdg))
			t.Setenv("TMT_HOME", "")
			t.Setenv(flavor.EnvHome, value(row.home))
			if row.later != nil {
				later := place(row.later)
				if err := os.MkdirAll(filepath.Dir(later), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(later, []byte("[agy]\ncommand = ['later']\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			before := treePaths(t, scratch)
			text := showProviders(t)
			shown := decodeProvidersShown(t, showProviders(t, "--json"))
			if line, _, _ := strings.Cut(text, "\n"); line != `No providers.toml found. To set launch defaults, create "`+want+`".` {
				t.Fatalf("text = %q, want %s", line, want)
			}
			if shown.File != (providerconfig.Location{Path: want}) {
				t.Fatalf("file = %+v, want %s", shown.File, want)
			}
			if strings.Contains(text, "later") || slices.ContainsFunc(shown.Providers, func(entry providerconfig.Defaults) bool {
				return entry.Command.Source != providerconfig.Detected
			}) {
				t.Fatalf("a later place was read: %s", text)
			}
			if after := treePaths(t, scratch); !slices.Equal(after, before) {
				t.Fatalf("providers show changed the disk: %q -> %q", before, after)
			}

			// Creating the file at the named path is what makes TMT read it.
			if err := os.MkdirAll(filepath.Dir(want), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(want, []byte("[agy]\ncommand = ['created']\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			text = showProviders(t)
			shown = decodeProvidersShown(t, showProviders(t, "--json"))
			if !strings.HasPrefix(text, `Using "`+want+"\".\n") || !strings.Contains(text, `command [file] ["created"]`) ||
				shown.File != (providerconfig.Location{Path: want, Exists: true}) {
				t.Fatalf("after creating %s: %+v\n%s", want, shown.File, text)
			}
		})
	}
}

func treePaths(t *testing.T, root string) []string {
	t.Helper()
	var paths []string
	if err := filepath.WalkDir(root, func(path string, _ fs.DirEntry, err error) error {
		paths = append(paths, path)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return paths
}
