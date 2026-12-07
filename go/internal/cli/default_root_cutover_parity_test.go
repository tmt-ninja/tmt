package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// TestDefaultRootCutoverMatchesNative pairs how an ordinary command resolves
// the DEFAULT Core root when the one-release cutover (native
// config/rename.rs, CLI-48i) could apply: no TMT_HOME, TMT_GO_HOME or XDG_*
// is set, only a private world HOME. Each row is a fresh world: nothing
// there; the preferred former ~/.config/tmux-team; the legacy ~/.tmux-team;
// a former database beside an existing current directory; an existing
// current directory alone. Each row runs 'identity create Keeper --json'
// with the runtime's unmanaged executable and compares the status, both
// streams (HOME and ids masked) and which default directories exist after.
// The world comes from clitest.NewDefaultRootWorld, the sanctioned
// default-root opt-in, and the real home's guidance targets are checked
// after each arm.
func TestDefaultRootCutoverMatchesNative(t *testing.T) {
	if !flavor.NativeCompatible {
		t.Skip("the native default root exists only in the merged build")
	}
	realHome, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	before := realGuidanceSnapshot(realHome)
	uuid := regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	clock := regexp.MustCompile(`"([a-zA-Z]+(Ms|At))":\d+`)
	type row struct {
		name  string
		setup func(t *testing.T, home string)
	}
	write := func(t *testing.T, path string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("former bytes\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	rows := []row{
		{"fresh", func(*testing.T, string) {}},
		{"preferred former", func(t *testing.T, home string) { write(t, filepath.Join(home, ".config", "tmux-team", "note")) }},
		{"legacy former", func(t *testing.T, home string) { write(t, filepath.Join(home, ".tmux-team", "note")) }},
		{"former database beside current", func(t *testing.T, home string) {
			if err := os.MkdirAll(filepath.Join(home, ".config", "tmt"), 0700); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(home, ".config", "tmux-team", "tmux-team.db"))
		}},
		{"current alone", func(t *testing.T, home string) {
			if err := os.MkdirAll(filepath.Join(home, ".config", "tmt"), 0700); err != nil {
				t.Fatal(err)
			}
		}},
	}
	// Each command family renders a refused discovery as its own native
	// discover() site does (CLI-48i; go-3's site map in PORTING), every one in
	// a fresh preferred-former world.
	families := [][]string{
		{"ls", "--json"},
		{"x", "ls", "--json"},
		{"x", "flow", "--json"},
		{"inbox", "--json"},
		{"result", "11111111-1111-4111-8111-111111111111", "--json"},
		{"notes", "path", "--json"},
		{"role", "show", "--json"},
		// An explicit identity passes identity_context::required, so these
		// reach each family's own discovery failure.
		{"x", "ls", "--identity", "Someone", "--json"},
		{"inbox", "--identity", "Someone", "--json"},
		{"notes", "path", "--identity", "Someone", "--json"},
		{"role", "show", "--identity", "Someone", "--json"},
		// profile_command.rs:114,137: set reads its input, then requires the
		// identity, before discovery.
		{"role", "set", "Lead", "--json"},
		{"preamble", "show", "--json"},
		{"tick", "status", "--json"},
		{"orch", "--json"},
		{"room", "ls", "--json"},
		{"room", "send", "lobby", "hello", "--json"},
		{"storage", "--json"},
		{"mcp", "--identity", "Keeper"},
		{"__allowance", "claude"},
		{"__consumption-sample"},
		// api_command.rs:59-89: the constant capabilities answer, any
		// other request is unavailable, an invalid envelope keeps its fault.
		{"api", "capabilities"},
		{"api", "storage.root"},
		{"api", "invalid"},
	}
	for _, args := range families {
		rows = append(rows, row{"family " + strings.Join(args, " "), rows[1].setup})
	}
	run := func(t *testing.T, executable string) []string {
		t.Helper()
		var answers []string
		for i, r := range rows {
			args := []string{"identity", "create", "Keeper", "--json"}
			if i >= len(rows)-len(families) {
				args = families[i-(len(rows)-len(families))]
			}
			world, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			home := filepath.Join(world, "home")
			bin := filepath.Join(home, "bin")
			for _, dir := range []string{home, bin} {
				if err := os.Mkdir(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			r.setup(t, home)
			w := clitest.NewDefaultRootWorld(t, home, bin+string(os.PathListSeparator)+clitest.ToolPath)
			var stdin []byte
			if args[0] == "api" {
				stdin = []byte(`{"version":1,"operation":"` + args[1] + `","input":{}}`)
				if args[1] == "invalid" {
					stdin = []byte(`{"version":1}`)
				}
				args = []string{"api"}
			}
			if args[0] == "__consumption-sample" {
				// A valid request, so the worker reaches its discovery
				// (consumption_sample_command.rs:112-122) instead of
				// refusing the input.
				stdin = []byte(`{"identityId":"11111111-1111-4111-8111-111111111111",` +
					`"bindingId":"22222222-2222-4222-8222-222222222222","ownerPid":1,"ownerStart":"start"}`)
			}
			res, err := w.RunInput(t.Context(), executable, world, stdin, args...)
			if err != nil {
				t.Fatalf("%s: %v", r.name, err)
			}
			mask := func(text string) string {
				text = strings.ReplaceAll(text, home, "<home>")
				return clock.ReplaceAllString(uuid.ReplaceAllString(text, "<id>"), `"$1":0`)
			}
			var exists []string
			for _, dir := range []string{".config/tmt", ".config/tmux-team", ".tmux-team", ".local/share/tmt-go"} {
				if _, err := os.Lstat(filepath.Join(home, dir)); err == nil {
					exists = append(exists, dir)
				}
			}
			answers = append(answers, fmt.Sprintf("%s -> %d stdout=%q stderr=%q exists=%v", r.name, res.ExitCode,
				mask(string(res.Stdout)), mask(string(res.Stderr)), exists))
		}
		return answers
	}
	goExecutable := filepath.Join(t.TempDir(), "tmt")
	buildPrivateFixture(t, t.Context(), goExecutable, "../../cmd/tmt-go")
	goAnswers := run(t, goExecutable)
	if after := realGuidanceSnapshot(realHome); after != before {
		t.Fatalf("the Go arm changed the real home's guidance targets:\nbefore %s\nafter  %s", before, after)
	}
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if native == "" {
		for _, answer := range goAnswers {
			t.Logf("go: %s", answer)
		}
		return
	}
	nativeAnswers := run(t, native)
	if after := realGuidanceSnapshot(realHome); after != before {
		t.Fatalf("the native arm changed the real home's guidance targets:\nbefore %s\nafter  %s", before, after)
	}
	for i, answer := range goAnswers {
		if answer != nativeAnswers[i] {
			t.Errorf("default-root row differs\n    go: %s\nnative: %s", answer, nativeAnswers[i])
		}
	}
}

// TestDefaultRootIsolatedFlavorIgnoresLegacyRoots proves the isolated tmt-go
// flavor is unchanged by the native cutover: with every former native
// default present, an ordinary command succeeds in its own default root and
// leaves the former directories exactly as they were.
func TestDefaultRootIsolatedFlavorIgnoresLegacyRoots(t *testing.T) {
	if flavor.NativeCompatible {
		t.Skip("the isolated flavor only")
	}
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(world, "home")
	bin := filepath.Join(home, "bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	formers := []string{filepath.Join(home, ".config", "tmux-team", "tmux-team.db"), filepath.Join(home, ".tmux-team", "note")}
	for _, path := range formers {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("former bytes\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	executable := filepath.Join(t.TempDir(), flavor.Binary)
	buildPrivateFixture(t, t.Context(), executable, "../../cmd/tmt-go")
	w := clitest.NewDefaultRootWorld(t, home, bin+string(os.PathListSeparator)+clitest.ToolPath)
	res, err := w.Run(t.Context(), executable, world, "identity", "create", "Keeper", "--json")
	if err != nil || res.ExitCode != 0 || !strings.Contains(string(res.Stdout), `"created":true`) {
		t.Fatalf("isolated identity create = %+v (%v)", res, err)
	}
	if _, err := os.Lstat(filepath.Join(home, ".config", "tmt")); !os.IsNotExist(err) {
		t.Fatalf("the isolated flavor created the native default root: %v", err)
	}
	for _, path := range formers {
		if body, err := os.ReadFile(path); err != nil || string(body) != "former bytes\n" {
			t.Fatalf("former native default changed: %s = %q (%v)", path, body, err)
		}
	}
}
