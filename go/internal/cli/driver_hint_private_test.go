//go:build darwin || linux

package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

// TestHerdrDriverHintCadenceIsSharedWithNative pins native
// skill_reminder.rs present_driver_hint and hint_cadence.rs across runtimes.
// In a Herdr pane (HERDR_PANE_ID and HERDR_SOCKET_PATH; no Herdr runs) with
// the shipped driver declined, a human command ends with the driver hint
// once a UTC day for each pane; JSON mode, TMT_HINTS=off and driver
// management stay silent and record nothing. hints.json is one file on a
// root both runtimes use, so every writer/reader pair runs on one root: the
// reader must stay silent for the writer's pane, leave the bytes unchanged,
// and add its own pane beside it.
func TestHerdrDriverHintCadenceIsSharedWithNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	bin := t.TempDir()
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	executables := map[string]string{"go": launcher}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		executables["native"] = native
	}
	results := map[string]string{}
	for writer := range executables {
		for reader := range executables {
			name := writer + "->" + reader
			results[name] = herdrDriverHintOutcome(t, ctx, executables[writer], executables[reader])
			t.Logf("%s: %s", name, results[name])
		}
	}
	got := results["go->go"]
	// The unbound whoami fails (status 3): the hint follows a failed command
	// as well as a successful one.
	hint := "hint: Herdr panes need the Herdr driver: <tmt> driver install herdr"
	for _, want := range []string{"first=" + hint + " (last, status 3)", "repeat=silent (status 3)", "json=silent", "off=silent",
		"driver=silent (status 0)", "success=" + hint + " (last, status 0)", "extension=" + hint + " (last, status 0)",
		"reader-same=silent", " unchanged=true", "reader-other=" + hint} {
		if !strings.Contains(got, want) {
			t.Fatalf("Go writer and reader lacks %q:\n%s", want, got)
		}
	}
	if extensionPostambleRows() {
		// Install, upgrade and rm return before the root is resolved and
		// still reach native main.rs:206-214's postamble: the hint follows
		// a refusal and a successful local install, once for each pane.
		for _, want := range []string{"ext-rm=" + hint + " (last, status ", "ext-rm-repeat=silent", "ext-upgrade=" + hint + " (last, status 1)",
			"ext-refusals-left-prefix=absent", "ext-install=" + hint + " (last, status 0)", "ext-install-repeat=silent (status 0)"} {
			if !strings.Contains(got, want) {
				t.Fatalf("Go writer and reader lacks %q:\n%s", want, got)
			}
		}
	}
	for name, outcome := range results {
		if outcome != got {
			t.Fatalf("%s\n%s\ngo->go\n%s", name, outcome, got)
		}
	}
	// Outside a Herdr pane the postamble writes nothing: no hints.json in
	// either root. Whether the command itself creates its root is its own
	// behaviour, not the hint's (on f6a43f7e7e the merged Go build's rm
	// already creates TMT_HOME without this postamble); it is printed for
	// each arm, not asserted here. Each command gets its own world, so a
	// root one command created is not counted for the next.
	for name, executable := range executables {
		for _, args := range [][]string{{"extension", "rm", "ops"}, {"extension", "upgrade", "ops"}} {
			world := t.TempDir()
			nativeRoot, goRoot := filepath.Join(world, "absent-native"), filepath.Join(world, "absent-go")
			cmd := exec.CommandContext(ctx, executable, append(args, "--prefix", filepath.Join(world, "prefix"), "--yes")...)
			cmd.Env = clitest.RequireEnvironment(t, []string{"HOME=" + world, "XDG_CONFIG_HOME=" + filepath.Join(world, "config"),
				"TMT_HOME=" + nativeRoot, "TMT_GO_HOME=" + goRoot, "PATH=" + clitest.ToolPath})
			cmd.Dir = world
			out, _ := clitest.CombinedOutput(cmd)
			if strings.Contains(string(out), "Herdr panes need") {
				t.Errorf("%s %v hinted outside a Herdr pane: %s", name, args, out)
			}
			for _, root := range []string{nativeRoot, goRoot} {
				if _, err := os.Lstat(filepath.Join(root, "hints.json")); !os.IsNotExist(err) {
					t.Errorf("%s %v recorded a hint in %s outside a Herdr pane: %v", name, args, root, err)
				}
				var entries []string
				if listed, err := os.ReadDir(root); err == nil {
					for _, entry := range listed {
						entries = append(entries, entry.Name())
					}
					fmt.Fprintf(os.Stdout, "EXTENSION_COMMAND_ROOT %s %s created %s: [%s]\n", name, strings.Join(args, " "),
						filepath.Base(root), strings.Join(entries, " "))
				}
			}
		}
	}
}

// extensionPostambleRows: the extension installation rows need the merged
// build's shared installation targets (as extension_human_parity_test.go).
func extensionPostambleRows() bool { return flavor.NativeCompatible && !flavor.Trial }

func herdrDriverHintOutcome(t *testing.T, ctx context.Context, writer, reader string) string {
	t.Helper()
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	// A declined shipped driver is never approved automatically (native
	// driver_command.rs approve_shipped_automatically), on either arm.
	if err := os.WriteFile(filepath.Join(root.Dir, "drivers.json"), []byte(`{"version":1,"drivers":[],"declined":["herdr"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(world, "herdr.sock")
	hints := filepath.Join(root.Dir, "hints.json")
	base := []string{"HOME=" + world, "XDG_CONFIG_HOME=" + filepath.Join(world, "config"), flavor.EnvHome + "=" + root.Dir,
		"PATH=" + clitest.ToolPath, "HERDR_SOCKET_PATH=" + socket}
	if flavor.NativeCompatible {
		base = append(base, "TMT_HOME="+root.Dir)
	}
	// One command's status and its hint line with where it stands in the
	// output ("last": after the command's own result), or "silent".
	run := func(executable, pane string, extra []string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, executable, args...)
		cmd.Env = clitest.RequireEnvironment(t, append(append([]string{"HERDR_PANE_ID=" + pane}, base...), extra...))
		cmd.Dir = world
		out, err := clitest.CombinedOutput(cmd)
		var exit *exec.ExitError
		if err != nil && !errors.As(err, &exit) {
			t.Fatal(err)
		}
		status := 0
		if exit != nil {
			status = exit.ExitCode()
		}
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		for i, line := range lines {
			if strings.Contains(line, "Herdr panes need") {
				position := "last"
				if i != len(lines)-1 || len(lines) < 2 {
					position = "line " + strconv.Itoa(i+1) + " of " + strconv.Itoa(len(lines))
				}
				return strings.ReplaceAll(strings.TrimSpace(line), filepath.Base(executable)+" driver", "<tmt> driver") +
					" (" + position + ", status " + strconv.Itoa(status) + ")"
			}
		}
		return "silent (status " + strconv.Itoa(status) + ")"
	}
	record := func() string {
		data, err := os.ReadFile(hints)
		if err != nil {
			return "none"
		}
		return strings.ReplaceAll(string(data), world, "<world>")
	}
	var outcome []string
	add := func(name, value string) { outcome = append(outcome, name+"="+value) }
	add("first", run(writer, "w1:p1", nil, "whoami"))
	add("repeat", run(writer, "w1:p1", nil, "whoami"))
	add("json", run(writer, "w1:p2", nil, "whoami", "--json"))
	add("off", run(writer, "w1:p2", []string{"TMT_HINTS=off"}, "whoami"))
	add("driver", run(writer, "w1:p2", nil, "driver", "ls"))
	// A command that succeeds and one that fails both end with the hint.
	add("success", run(writer, "w1:p4", nil, "ls"))
	add("extension", run(writer, "w1:p5", nil, "extension", "ls"))
	if extensionPostambleRows() {
		prefix := filepath.Join(world, "prefix")
		rm := []string{"extension", "rm", "ops", "--prefix", prefix, "--yes"}
		add("ext-rm", run(writer, "w1:p6", nil, rm...))
		add("ext-rm-repeat", run(writer, "w1:p6", nil, rm...))
		add("ext-upgrade", run(writer, "w1:p7", nil, "extension", "upgrade", "ops", "--prefix", prefix, "--yes"))
		left := "absent"
		if _, err := os.Lstat(prefix); !os.IsNotExist(err) {
			left = "present"
		}
		add("ext-refusals-left-prefix", left)
		target, ok := release.NativeTarget(goruntime.GOOS, goruntime.GOARCH)
		if !ok {
			t.Fatal("unsupported archive target")
		}
		name := "tmt-ops-" + target + ".tar.gz"
		manifest, archive := privateExtensionArchive(t, "ops", name, target, "1.2.3-alpha.4", "", nil)
		manifestPath, archivePath := filepath.Join(world, "manifest.json"), filepath.Join(world, name)
		for path, body := range map[string][]byte{manifestPath: manifest, archivePath: archive} {
			if err := os.WriteFile(path, body, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		install := []string{"extension", "install", "ops", "--prefix", prefix, "--archive", archivePath, "--manifest", manifestPath, "--yes"}
		add("ext-install", run(writer, "w1:p8", nil, install...))
		add("ext-install-repeat", run(writer, "w1:p8", nil, install...))
	}
	before := record()
	add("writer-record", before)
	same := run(reader, "w1:p1", nil, "whoami")
	add("reader-same", same+" unchanged="+strconv.FormatBool(record() == before))
	add("reader-other", run(reader, "w1:p3", nil, "whoami"))
	add("reader-record", record())
	if info, err := os.Stat(hints); err == nil {
		add("mode", info.Mode().Perm().String())
	}
	return strings.Join(outcome, "\n")
}
