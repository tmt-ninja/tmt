package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

// Native plans a provider's skills first and stops on their I/O error
// (guided.rs plan_for :122, the error's own text), then tells a settings or
// hook plan error (guided/upgrade.rs :76-78), and only then an occupied
// unrecorded target (:88-96). One message is told for the provider.
func TestProviderOfferTellsNativeErrorWhenSkillsAndHooksBothFail(t *testing.T) {
	const invalid = "Provider settings must be valid JSON with unambiguous hook objects and arrays."
	for _, row := range []struct {
		name           string
		skills         func(write func(path, body string), directory string)
		settings, want string
	}{
		{"the skills directory is a file", func(write func(string, string), directory string) { write(directory, "a file") },
			"", "Not a directory (os error 20)"},
		{"the skills directory is a file and the settings are invalid", func(write func(string, string), directory string) { write(directory, "a file") },
			"{not json", "Not a directory (os error 20)"},
		{"a target is occupied and the settings are invalid", func(write func(string, string), directory string) {
			write(filepath.Join(directory, "tmt", "SKILL.md"), "mine")
		}, "{not json", invalid},
		{"a target is occupied", func(write func(string, string), directory string) {
			write(filepath.Join(directory, "tmt", "SKILL.md"), "mine")
		}, "", "An unrecorded provider skill target is occupied; review setup manually."},
	} {
		t.Run(row.name, func(t *testing.T) {
			world, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			env := installProviderFixture(t, world)
			for key, value := range env {
				t.Setenv(key, value)
			}
			write := func(path, body string) {
				t.Helper()
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(body), 0700); err != nil {
					t.Fatal(err)
				}
			}
			write(filepath.Join(env["PATH"], "claude"), "#!/bin/sh\nexit 99\n")
			row.skills(write, filepath.Join(env["CLAUDE_CONFIG_DIR"], "skills"))
			if row.settings != "" {
				settings := filepath.Join(env["CLAUDE_CONFIG_DIR"], "settings.json")
				if err := os.WriteFile(settings, []byte(row.settings), 0600); err != nil {
					t.Fatal(err)
				}
			}
			rows := prepareCompleteExtensionProviders(home.Root{Dir: filepath.Join(env["HOME"], "state")}, env["PREFIX"])
			if len(rows) != 1 || rows[0]["provider"] != "claude" || rows[0]["status"] != "needsApproval" || rows[0]["message"] != row.want {
				t.Fatalf("rows = %v\nwant message %q", rows, row.want)
			}
		})
	}
}

// Native's plan_for reads the owned-skill record between the skills and the
// hooks (guided.rs :126, skill_installation plan_owned): when the record
// cannot be read, or a recorded skill's place in the provider's root cannot
// be looked at, the provider's row needs approval with that error; an offer
// never goes on past it.
func TestProviderOfferNeedsApprovalWhenTheOwnerRecordCannotBeRead(t *testing.T) {
	for _, row := range []struct{ name, settings string }{
		{"an unreadable owner record", ""},
		{"an unreadable owner record and invalid settings", "{not json"},
	} {
		t.Run(row.name, func(t *testing.T) {
			world, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			env := installProviderFixture(t, world)
			for key, value := range env {
				t.Setenv(key, value)
			}
			state := filepath.Join(env["HOME"], "state")
			for path, body := range map[string]string{
				filepath.Join(env["PATH"], "claude"):                     "#!/bin/sh\nexit 99\n",
				filepath.Join(state, "skill-owners.json"):                "{not json",
				filepath.Join(env["CLAUDE_CONFIG_DIR"], "settings.json"): row.settings,
			} {
				if path == filepath.Join(env["CLAUDE_CONFIG_DIR"], "settings.json") && body == "" {
					continue
				}
				mode := os.FileMode(0600)
				if filepath.Base(path) == "claude" {
					mode = 0700
				}
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(body), mode); err != nil {
					t.Fatal(err)
				}
			}
			want := "Could not read skill owner registry " + filepath.Join(state, "skill-owners.json") +
				": Invalid skill owner registry; preserve it for inspection."
			rows := prepareCompleteExtensionProviders(home.Root{Dir: state}, env["PREFIX"])
			if len(rows) != 1 || rows[0]["provider"] != "claude" || rows[0]["status"] != "needsApproval" || rows[0]["message"] != want {
				t.Fatalf("rows = %v\nwant message %q", rows, want)
			}
		})
	}
}
