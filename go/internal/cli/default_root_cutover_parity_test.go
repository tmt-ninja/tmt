package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/parity"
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
	run := func(t *testing.T, executable string, pinned bool) []string {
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
			stdout := string(res.Stdout)
			if pinned && r.name == "family api capabilities" {
				stdout = parity.WantCapabilities(t, stdout)
			}
			answers = append(answers, fmt.Sprintf("%s -> %d stdout=%q stderr=%q exists=%v", r.name, res.ExitCode,
				mask(stdout), mask(string(res.Stderr)), exists))
		}
		return answers
	}
	goExecutable := filepath.Join(t.TempDir(), "tmt")
	buildPrivateFixture(t, t.Context(), goExecutable, "../../cmd/tmt")
	goAnswers := run(t, goExecutable, false)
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
	nativeAnswers := run(t, native, true)
	if after := realGuidanceSnapshot(realHome); after != before {
		t.Fatalf("the native arm changed the real home's guidance targets:\nbefore %s\nafter  %s", before, after)
	}
	for i, answer := range goAnswers {
		if want := nativeAnswers[i]; answer != want {
			t.Errorf("default-root row differs\n    go: %s\n  want: %s", answer, want)
		}
	}
}

// TestAbsentExtensionCommandsBeforeTheDefaultRootCutover observes what
// 'extension rm' and 'extension upgrade' of a product that is not installed
// leave behind in the one state where a write is a hazard: the implicit
// default root, a former ~/.config/tmux-team that holds a database and waits
// for its managed move, and no current root. Creating the current root there
// makes the next discovery refuse to initialize it (home/native_cutover.go
// guardNativeCutoverDatabase). Each command runs in a fresh world on each
// arm; the row is the exit status, both streams and every path under HOME
// with its mode, and the former tree must keep its bytes.
//
// Run 47847123845 read native: the removal discovers its paths first
// (extension_install_command.rs Uninstall :503) and, run from an unmanaged
// executable, refuses to move the former root, exit 1, creating nothing; the
// upgrade answers that the product is not installed and creates nothing.
// Go's removal used to skip that discovery, exit 0 and create the current
// root. Both arms are pinned to native's rows; the test logs them, and is
// listed in test/parity/pair-evidence.txt.
func TestAbsentExtensionCommandsBeforeTheDefaultRootCutover(t *testing.T) {
	if !flavor.NativeCompatible || flavor.Trial {
		t.Skip("the managed root move exists only in the merged build")
	}
	realHome, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	before := realGuidanceSnapshot(realHome)
	const former = "former database bytes\n"
	run := func(t *testing.T, executable string) map[string]string {
		t.Helper()
		rows := map[string]string{}
		for _, command := range []string{"rm", "upgrade", "rm --json"} {
			world, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			home := filepath.Join(world, "home")
			bin := filepath.Join(home, "bin")
			formerRoot := filepath.Join(home, ".config", "tmux-team")
			for _, dir := range []string{bin, formerRoot} {
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(formerRoot, "tmt.db"), []byte(former), 0600); err != nil {
				t.Fatal(err)
			}
			w := clitest.NewDefaultRootWorld(t, home, bin+string(os.PathListSeparator)+clitest.ToolPath)
			args := []string{"extension", strings.Fields(command)[0], "ops", "--prefix", filepath.Join(home, "prefix"), "--yes"}
			res, err := w.Run(t.Context(), executable, world, append(args, strings.Fields(command)[1:]...)...)
			if err != nil {
				t.Fatalf("extension %s: %v", command, err)
			}
			if body, err := os.ReadFile(filepath.Join(formerRoot, "tmt.db")); err != nil || string(body) != former {
				t.Errorf("extension %s changed the former database: %q, %v", command, body, err)
			}
			var paths []string
			if err := filepath.WalkDir(home, func(path string, entry os.DirEntry, err error) error {
				if err != nil || path == home {
					return err
				}
				info, err := entry.Info()
				if err != nil {
					return err
				}
				paths = append(paths, fmt.Sprintf("%s %v", strings.TrimPrefix(path, home+string(filepath.Separator)), info.Mode()))
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			mask := strings.NewReplacer(home, "<home>", filepath.Base(executable)+" extension", "<tmt> extension")
			rows[command] = fmt.Sprintf("extension %s -> %d stdout=%q stderr=%q paths=%q", command, res.ExitCode,
				mask.Replace(string(res.Stdout)), mask.Replace(string(res.Stderr)), paths)
		}
		return rows
	}
	goExecutable := filepath.Join(t.TempDir(), "tmt")
	buildPrivateFixture(t, t.Context(), goExecutable, "../../cmd/tmt")
	goRows := run(t, goExecutable)
	if after := realGuidanceSnapshot(realHome); after != before {
		t.Fatalf("the Go arm changed the real home's guidance targets:\nbefore %s\nafter  %s", before, after)
	}
	const paths = `paths=[".config drwx------" ".config/tmux-team drwx------" ".config/tmux-team/tmt.db -rw-------" "bin drwx------"]`
	want := map[string]string{
		"rm": `extension rm -> 1 stdout="" stderr="error: Refusing to move Core data directory <home>/.config/tmux-team to <home>/.config/tmt ` +
			`from an unmanaged executable: This executable is not a managed native installation. Use its original package manager ` +
			`(for example brew upgrade tmux-team), or install the official native release into a separate prefix. Do not overwrite ` +
			`npm/pnpm/brew files.. Run the managed release or set TMT_HOME to an isolated directory\n" ` + paths,
		"upgrade": `extension upgrade -> 1 stdout="" stderr="error: ops is not installed. Install it with: <tmt> extension install ops\n" ` + paths,
	}
	check := func(arm string, rows map[string]string) {
		t.Helper()
		for _, command := range []string{"rm", "upgrade"} {
			t.Logf("%s: %s", arm, rows[command])
			if rows[command] != want[command] {
				t.Errorf("%s, absent product before the root cutover\n got: %s\nwant: %s", arm, rows[command], want[command])
			}
		}
	}
	check("go", goRows)
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if native == "" {
		t.Logf("go: %s", goRows["rm --json"])
		return
	}
	nativeRows := run(t, native)
	if after := realGuidanceSnapshot(realHome); after != before {
		t.Fatalf("the native arm changed the real home's guidance targets:\nbefore %s\nafter  %s", before, after)
	}
	check("native", nativeRows)
	// The refusal as a document: the code is where the arms could differ.
	t.Logf("go: %s\nnative: %s", goRows["rm --json"], nativeRows["rm --json"])
	if goRows["rm --json"] != nativeRows["rm --json"] {
		t.Errorf("the refused removal's JSON document differs\n    go: %s\nnative: %s", goRows["rm --json"], nativeRows["rm --json"])
	}
}

// TestExtensionInstallPathsBeforeTheDefaultRootCutover observes the extension
// installs that take the Core root, in the world of
// TestAbsentExtensionCommandsBeforeTheDefaultRootCutover: the implicit default
// root, a former ~/.config/tmux-team holding a database, no current root, an
// unmanaged executable. Each row is a fresh world per arm, installing from a
// private archive (no network):
//
//   - install --skills: native refuses first (extension_install_command.rs
//     :339 refuse_split_roots, whose global_dir is ConfigPaths::discover) and
//     changes nothing;
//   - install without --skills of a release that has skills: native activates
//     the release and never discovers the root (skills.rs settle_publication
//     returns on SkillIntent::Skip before :166);
//   - remote installed over an older remote: native probes the replaced
//     release's 'status --json' with the caller's own environment
//     (post_upgrade.rs capture; no discovery). The fixture release records
//     the TMT_HOME each arm hands that child.
//
// The row is the exit status, both streams, every path under HOME outside
// the prefix with its mode, and the child's record; the former database must
// keep its bytes and the current root must not appear. An upgrade's skill
// refresh needs a published release, so no row here reaches it.
func TestExtensionInstallPathsBeforeTheDefaultRootCutover(t *testing.T) {
	if !flavor.NativeCompatible || flavor.Trial {
		t.Skip("the managed root move exists only in the merged build")
	}
	realHome, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	before := realGuidanceSnapshot(realHome)
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Fatal("unsupported archive target")
	}
	const former = "former database bytes\n"
	const recorder = "#!/bin/sh\nprintf '%s TMT_HOME=%s\\n' \"$*\" \"${TMT_HOME-unset}\" >> \"$HOME/remote-calls\"\nprintf '{\"running\":false,\"lastPort\":null}\\n'\n"
	commands := []string{"install --skills", "install", "install remote over remote"}
	digest := regexp.MustCompile(`[0-9a-f]{64}`)
	run := func(t *testing.T, executable string) map[string]string {
		t.Helper()
		rows := map[string]string{}
		for _, command := range commands {
			world, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			home := filepath.Join(world, "home")
			bin, prefix := filepath.Join(home, "bin"), filepath.Join(home, "prefix")
			formerRoot := filepath.Join(home, ".config", "tmux-team")
			for _, dir := range []string{bin, formerRoot} {
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(formerRoot, "tmt.db"), []byte(former), 0600); err != nil {
				t.Fatal(err)
			}
			w := clitest.NewDefaultRootWorld(t, home, bin+string(os.PathListSeparator)+clitest.ToolPath)
			release := func(product, version string, tree map[string]string) []string {
				name := "tmt-" + product + "-" + target + ".tar.gz"
				manifest, archive := privateExtensionArchive(t, product, name, target, version, "", tree)
				dir := filepath.Join(world, product+"-"+version)
				if err := os.Mkdir(dir, 0700); err != nil {
					t.Fatal(err)
				}
				manifestPath, archivePath := filepath.Join(dir, "manifest.json"), filepath.Join(dir, name)
				for path, body := range map[string][]byte{manifestPath: manifest, archivePath: archive} {
					if err := os.WriteFile(path, body, 0600); err != nil {
						t.Fatal(err)
					}
				}
				return []string{"extension", "install", product, "--prefix", prefix, "--archive", archivePath, "--manifest", manifestPath, "--yes"}
			}
			skills := map[string]string{"skills/ops-test/SKILL.md": "private bundled skill\n"}
			var args []string
			switch command {
			case "install --skills":
				args = append(release("ops", "1.2.3-alpha.4", skills), "--skills")
			case "install":
				args = release("ops", "1.2.3-alpha.4", skills)
			default:
				first, err := w.Run(t.Context(), executable, world, release("remote", "1.2.3-alpha.4", map[string]string{"tmt-remote": recorder})...)
				if err != nil || first.ExitCode != 0 {
					t.Fatalf("first remote install: %v, exit %d, stdout %q stderr %q", err, first.ExitCode, first.Stdout, first.Stderr)
				}
				args = release("remote", "1.2.3-alpha.5", map[string]string{"tmt-remote": recorder})
			}
			res, err := w.Run(t.Context(), executable, world, args...)
			if err != nil {
				t.Fatalf("extension %s: %v", command, err)
			}
			if body, err := os.ReadFile(filepath.Join(formerRoot, "tmt.db")); err != nil || string(body) != former {
				t.Errorf("extension %s changed the former database: %q, %v", command, body, err)
			}
			if _, err := os.Lstat(filepath.Join(home, ".config", "tmt")); !os.IsNotExist(err) {
				t.Errorf("extension %s created the current root before the managed move: %v", command, err)
			}
			var paths []string
			if err := filepath.WalkDir(home, func(path string, entry os.DirEntry, err error) error {
				if err != nil || path == home {
					return err
				}
				info, err := entry.Info()
				if err != nil {
					return err
				}
				paths = append(paths, fmt.Sprintf("%s %v", strings.TrimPrefix(path, home+string(filepath.Separator)), info.Mode()))
				if path == prefix {
					return filepath.SkipDir
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			calls, _ := os.ReadFile(filepath.Join(home, "remote-calls"))
			mask := strings.NewReplacer(home, "<home>", world, "<world>", executable, "<tmt>", filepath.Base(executable)+" extension", "<tmt> extension")
			rows[command] = digest.ReplaceAllString(fmt.Sprintf("extension %s -> %d stdout=%q stderr=%q paths=%q child=%q", command, res.ExitCode,
				mask.Replace(string(res.Stdout)), mask.Replace(string(res.Stderr)), paths, mask.Replace(string(calls))), "<sha256>")
		}
		return rows
	}
	goExecutable := filepath.Join(t.TempDir(), "tmt")
	buildPrivateFixture(t, t.Context(), goExecutable, "../../cmd/tmt")
	goRows := run(t, goExecutable)
	if after := realGuidanceSnapshot(realHome); after != before {
		t.Fatalf("the Go arm changed the real home's guidance targets:\nbefore %s\nafter  %s", before, after)
	}
	for _, command := range commands {
		t.Logf("DEFAULT_ROOT_EXTENSION_INSTALL arm=go %s", goRows[command])
	}
	// Native's refusal, as the removal's in the row above this test.
	if want := `extension install --skills -> 1 stdout="" stderr="error: Refusing to move Core data directory <home>/.config/tmux-team to <home>/.config/tmt ` +
		`from an unmanaged executable: This executable is not a managed native installation. Use its original package manager ` +
		`(for example brew upgrade tmux-team), or install the official native release into a separate prefix. Do not overwrite ` +
		`npm/pnpm/brew files.. Run the managed release or set TMT_HOME to an isolated directory\n" ` +
		`paths=[".config drwx------" ".config/tmux-team drwx------" ".config/tmux-team/tmt.db -rw-------" "bin drwx------"] child=""`; goRows["install --skills"] != want {
		t.Errorf("go, install --skills before the root cutover\n got: %s\nwant: %s", goRows["install --skills"], want)
	}
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if native == "" {
		return
	}
	nativeRows := run(t, native)
	if after := realGuidanceSnapshot(realHome); after != before {
		t.Fatalf("the native arm changed the real home's guidance targets:\nbefore %s\nafter  %s", before, after)
	}
	for _, command := range commands {
		t.Logf("DEFAULT_ROOT_EXTENSION_INSTALL arm=native %s", nativeRows[command])
		if goRows[command] != nativeRows[command] {
			t.Errorf("extension %s before the root cutover differs\n    go: %s\nnative: %s", command, goRows[command], nativeRows[command])
		}
	}
}

// TestManagedExtensionInstallMovesTheDefaultRootFirst is the managed side of
// the rows above: the same world (implicit default root, a former
// ~/.config/tmux-team holding a database, no current root), but the command
// runs from a managed release, where the root's move is admitted instead of
// refused. Each arm makes its own managed release offline: its own binary
// packed as a private CLI archive and installed with the hidden
// __native-install into <home>/prefix (CLI-48d; "managed" is decided from the
// running executable's place under an installed prefix,
// native_install/managed.rs inspect, install.InspectNativeInstallation).
// Then <home>/prefix/bin/tmt runs 'extension install ops --skills' from a
// private archive.
//
// Recorded per arm, both steps: the exit status and streams, whether the
// current root exists after each step (at which step the root moved),
// whether the former database's bytes are at the old or the new place, and
// every path under HOME outside the two prefixes with its mode (which also
// shows anything the CLI's own install refreshed into HOME).
//
// HOSTED CI ONLY: it installs and publishes a skill into the provider
// folders under the world's HOME.
func TestManagedExtensionInstallMovesTheDefaultRootFirst(t *testing.T) {
	if !flavor.NativeCompatible || flavor.Trial {
		t.Skip("the managed root move exists only in the merged build")
	}
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted CI only: this row installs and publishes into provider folders under a private HOME")
	}
	realHome, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	before := realGuidanceSnapshot(realHome)
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Fatal("unsupported archive target")
	}
	const former = "former database bytes\n"
	digest := regexp.MustCompile(`[0-9a-f]{64}`)
	run := func(t *testing.T, arm, executable string) string {
		t.Helper()
		binary, err := os.ReadFile(executable)
		if err != nil {
			t.Fatal(err)
		}
		world, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		home := filepath.Join(world, "home")
		bin, prefix, extensions := filepath.Join(home, "bin"), filepath.Join(home, "prefix"), filepath.Join(home, "ext")
		formerRoot, currentRoot := filepath.Join(home, ".config", "tmux-team"), filepath.Join(home, ".config", "tmt")
		for _, dir := range []string{bin, formerRoot} {
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(formerRoot, "tmt.db"), []byte(former), 0600); err != nil {
			t.Fatal(err)
		}
		w := clitest.NewDefaultRootWorld(t, home, bin+string(os.PathListSeparator)+clitest.ToolPath)
		stage := func(product, version string, tree map[string]string) (archivePath, manifestPath string) {
			name := "tmt-" + product + "-" + target + ".tar.gz"
			manifest, archive := privateExtensionArchive(t, product, name, target, version, "", tree)
			dir := filepath.Join(world, product+"-"+version)
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			manifestPath, archivePath = filepath.Join(dir, "manifest.json"), filepath.Join(dir, name)
			for path, body := range map[string][]byte{manifestPath: manifest, archivePath: archive} {
				if err := os.WriteFile(path, body, 0600); err != nil {
					t.Fatal(err)
				}
			}
			return archivePath, manifestPath
		}
		mask := strings.NewReplacer(home, "<home>", world, "<world>")
		database := func() string {
			for place, root := range map[string]string{"former": formerRoot, "current": currentRoot} {
				if body, err := os.ReadFile(filepath.Join(root, "tmt.db")); err == nil && string(body) == former {
					return place
				}
			}
			return "lost"
		}
		step := func(label, command string, args ...string) string {
			res, err := w.Run(t.Context(), command, world, args...)
			if err != nil {
				t.Fatalf("%s %s: %v", arm, label, err)
			}
			_, missing := os.Lstat(currentRoot)
			return digest.ReplaceAllString(fmt.Sprintf("%s -> %d stdout=%q stderr=%q currentRoot=%t database=%s", label, res.ExitCode,
				mask.Replace(string(res.Stdout)), mask.Replace(string(res.Stderr)), missing == nil, database()), "<sha256>")
		}
		cliArchive, cliManifest := stage("cli", "1.2.3", map[string]string{"tmt": string(binary)})
		row := step("install cli", executable, "__native-install", "--product", "cli", "--archive", cliArchive, "--manifest", cliManifest,
			"--prefix", prefix, "--channel", "stable", "--json")
		managed := filepath.Join(prefix, "bin", "tmt")
		if _, err := os.Stat(managed); err != nil {
			t.Fatalf("%s: no managed release to run from: %v\n%s", arm, err, row)
		}
		opsArchive, opsManifest := stage("ops", "1.2.3-alpha.4", map[string]string{"skills/ops-test/SKILL.md": "private bundled skill\n"})
		row += " | " + step("extension install --skills", managed, "extension", "install", "ops", "--prefix", extensions,
			"--archive", opsArchive, "--manifest", opsManifest, "--yes", "--skills")
		var paths []string
		if err := filepath.WalkDir(home, func(path string, entry os.DirEntry, err error) error {
			if err != nil || path == home {
				return err
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			paths = append(paths, digest.ReplaceAllString(fmt.Sprintf("%s %v", strings.TrimPrefix(path, home+string(filepath.Separator)), info.Mode()), "<sha256>"))
			if path == prefix || path == extensions {
				return filepath.SkipDir
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		row += fmt.Sprintf(" | paths=%q", paths)
		t.Logf("DEFAULT_ROOT_MANAGED_INSTALL arm=%s %s", arm, row)
		if database() == "lost" {
			t.Errorf("%s: the former database's bytes are at neither root", arm)
		}
		return row
	}
	goExecutable := filepath.Join(t.TempDir(), "tmt")
	buildPrivateFixture(t, t.Context(), goExecutable, "../../cmd/tmt")
	goRow := run(t, "go", goExecutable)
	if after := realGuidanceSnapshot(realHome); after != before {
		t.Fatalf("the Go arm changed the real home's guidance targets:\nbefore %s\nafter  %s", before, after)
	}
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if native == "" {
		return
	}
	nativeRow := run(t, "native", native)
	if after := realGuidanceSnapshot(realHome); after != before {
		t.Fatalf("the native arm changed the real home's guidance targets:\nbefore %s\nafter  %s", before, after)
	}
	if goRow != nativeRow {
		t.Errorf("the managed install before the root cutover differs\n    go: %s\nnative: %s", goRow, nativeRow)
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
	buildPrivateFixture(t, t.Context(), executable, "../../cmd/tmt")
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
