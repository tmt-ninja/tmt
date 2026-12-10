package parity

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

type importedMemberRow struct {
	Name    string
	Pane    string
	Adopted bool
	Reason  string
}

// Native launches three fake Codex agents on a private tmux server; one
// pane is then closed and one respawned with another process. tmt-go
// import-native adopts only the live one, writing its own @tmt-go. binding;
// a repeated --replace adopts it again, and a tmt-go talk round trip
// reaches it, its fake answering with tmt-go reply, which resolves the
// caller through that binding. The import never writes the native root.
func TestImportNativeAdoptsTheLiveAgentsNativeLaunched(t *testing.T) {
	native := nativeExecutable(t)
	tmuxExecutable, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux not installed")
	}
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	nativeHome, goRoot := filepath.Join(world, "native"), filepath.Join(world, "go")
	fakeBin, isolated := filepath.Join(world, "fake"), filepath.Join(world, "bin", "tmt-go")
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	for target, source := range map[string]string{isolated: "../../cmd/tmt-go", filepath.Join(fakeBin, "codex"): "../fixtures/fakeprovider"} {
		if out, err := clitest.FixtureBuild(ctx, "-o", target, source).CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", source, err, out)
		}
	}
	for _, provider := range []string{"claude", "gemini"} {
		if err := os.WriteFile(filepath.Join(fakeBin, provider), []byte("#!/bin/sh\nexit 97\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(tmuxExecutable, filepath.Join(fakeBin, "tmux")); err != nil {
		t.Fatal(err)
	}

	server := tmuxtest.Start(t)
	paneEnv := clitest.PaneEnvironment(t, tmuxtest.Env())
	launch := func(name string) string {
		status := filepath.Join(world, name+"-status")
		args := append([]string{"new-window", "-d", "-t", "t:", "-P", "-F", "#{pane_id}", "-n", name, "-c", world}, paneEnv...)
		args = append(args, "/bin/sh", "-c", `PATH="$4:/usr/bin:/bin"
HOME="$5"
TMT_HOME="$5/native"
TMT_GO_HOME="$5/go"
TMT_EXECUTABLE="$6"
XDG_CONFIG_HOME="$5/.config"
CODEX_HOME="$5/fake-codex-home"
CLAUDE_CONFIG_DIR="$5/fake-claude-home"
GEMINI_CLI_HOME="$5/fake-gemini-home"
export PATH HOME TMT_HOME TMT_GO_HOME TMT_EXECUTABLE XDG_CONFIG_HOME CODEX_HOME CLAUDE_CONFIG_DIR GEMINI_CLI_HOME
/bin/stty -echo
"$1" run --save "$2" codex 2>"$3.stderr"; printf '%s\n' "$?" > "$3"; exec /bin/sh`,
			"pair", native, name, status, fakeBin, world, isolated)
		return strings.TrimSpace(server.Run(args...))
	}
	panes := map[string]string{}
	for _, name := range []string{"Worker", "Gone", "Respawned"} {
		panes[name] = launch(name)
	}
	db, err := sql.Open("sqlite", storagetest.ReadOnlyOracleDSN(filepath.Join(nativeHome, "tmt.db")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for name, pane := range panes {
		awaitImport(t, ctx, name+" running under native", func() (bool, error) {
			if status, err := os.ReadFile(filepath.Join(world, name+"-status")); err == nil {
				stderr, _ := os.ReadFile(filepath.Join(world, name+"-status.stderr"))
				t.Fatalf("native run %s exited %q before it ran: %s\n%s", name, status, stderr,
					server.Run("capture-pane", "-p", "-t", pane))
			}
			if !strings.Contains(server.Run("capture-pane", "-p", "-t", pane), "Ask Codex to do anything") {
				return false, nil
			}
			var state string
			err := db.QueryRowContext(ctx, `SELECT b.runtime_state FROM bindings b JOIN identities i ON i.id = b.identity_id
				WHERE b.pane_id = ? AND i.name = ?`, pane, name).Scan(&state)
			if errors.Is(err, sql.ErrNoRows) || errors.Is(err, os.ErrNotExist) {
				return false, nil
			}
			return state == "running", err
		})
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	nativeMarker := server.Run("show-options", "-pqv", "-t", panes["Worker"], "@tmt.agent")
	if nativeMarker == "" {
		t.Fatal("native run left no native binding on its pane")
	}
	server.Run("kill-pane", "-t", panes["Gone"])
	server.Run("respawn-pane", "-k", "-t", panes["Respawned"], "exec /bin/sh")
	// The killed native runs may still record their ends: the root is
	// compared from the first listing that holds still.
	before := stableImportRoot(t, ctx, nativeHome)

	run := func(args ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(ctx, isolated, args...)
		cmd.Dir = world
		cmd.Env = append(tmuxtest.GuardEnv(),
			"PATH="+fakeBin+":/usr/bin:/bin",
			"HOME="+world,
			"TMT_HOME="+nativeHome,
			"TMT_GO_HOME="+goRoot,
			"XDG_CONFIG_HOME="+filepath.Join(world, ".config"),
		)
		out, err := clitest.Output(cmd)
		if err != nil {
			t.Fatalf("tmt-go %v: %v\n%s", args, err, out)
		}
		return out
	}
	imported := func(args ...string) map[string]importedMemberRow {
		t.Helper()
		out := run(append([]string{"import-native", "--json"}, args...)...)
		t.Logf("import-native %v: %s", args, out)
		var result struct{ Members []importedMemberRow }
		if err := json.Unmarshal(out, &result); err != nil {
			t.Fatalf("import-native JSON: %v\n%s", err, out)
		}
		rows := map[string]importedMemberRow{}
		for _, row := range result.Members {
			rows[row.Name] = row
		}
		if len(rows) != 3 || !rows["Worker"].Adopted || rows["Worker"].Pane != panes["Worker"] || rows["Worker"].Reason != "" ||
			rows["Gone"].Adopted || !strings.Contains(rows["Gone"].Reason, "gone") ||
			rows["Respawned"].Adopted || !strings.Contains(rows["Respawned"].Reason, "process") {
			t.Fatalf("import-native %v members = %+v", args, rows)
		}
		return rows
	}
	imported()
	goMarker := server.Run("show-options", "-pqv", "-t", panes["Worker"], "@tmt-go.agent")
	if goMarker == "" || server.Run("show-options", "-pqv", "-t", panes["Respawned"], "@tmt-go.agent") != "" {
		t.Fatalf("Go binding markers: worker %q, respawned %q", goMarker,
			server.Run("show-options", "-pqv", "-t", panes["Respawned"], "@tmt-go.agent"))
	}
	imported("--replace")
	if again := server.Run("show-options", "-pqv", "-t", panes["Worker"], "@tmt-go.agent"); again != goMarker {
		t.Fatalf("a repeated import changed the Go binding:\nfirst  %s\nsecond %s", goMarker, again)
	}
	if after := server.Run("show-options", "-pqv", "-t", panes["Worker"], "@tmt.agent"); after != nativeMarker {
		t.Fatalf("the import changed the native binding:\nbefore %s\nafter  %s", nativeMarker, after)
	}
	if after := importRootContents(t, nativeHome); after != before {
		t.Fatalf("the native root changed:\nbefore %s\nafter  %s", before, after)
	}

	var sender struct{ ID string }
	if err := json.Unmarshal(run("identity", "create", "Sender", "--json"), &sender); err != nil || sender.ID == "" {
		t.Fatalf("sender identity: %v %+v", err, sender)
	}
	const message = "adopted from native"
	var talk struct {
		RequestID, Status, Response, Pane string
	}
	out := run("talk", "Worker", message, "--identity", sender.ID, "--timeout", "8s", "--json")
	if err := json.Unmarshal(out, &talk); err != nil || talk.Status != "completed" ||
		talk.Response != "ack: "+message || talk.Pane != panes["Worker"] {
		t.Fatalf("talk to the adopted Worker: %v\n%s\n%s", err, out, server.Run("capture-pane", "-p", "-t", panes["Worker"]))
	}
	t.Logf("talk: %s", out)
}

func awaitImport(t *testing.T, ctx context.Context, description string, probe func() (bool, error)) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		ready, err := probe()
		if err != nil {
			t.Fatalf("%s: %v", description, err)
		}
		if ready {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("waiting for %s: %v", description, ctx.Err())
		case <-tick.C:
		}
	}
}

// stableImportRoot returns the root's contents once two reads a second
// apart agree, within a bounded wait.
func stableImportRoot(t *testing.T, ctx context.Context, dir string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	previous := importRootContents(t, dir)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			t.Fatalf("the native root kept changing: %v", ctx.Err())
		case <-tick.C:
		}
		current := importRootContents(t, dir)
		if current == previous {
			return current
		}
		previous = current
	}
}

// importRootContents lists each file's mode, size, modification time and
// content digest.
func importRootContents(t *testing.T, dir string) string {
	t.Helper()
	var listing []string
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		relative, _ := filepath.Rel(dir, path)
		digest := ""
		if info.Mode().IsRegular() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			digest = fmt.Sprintf("%x", sha256.Sum256(data))
		}
		listing = append(listing, fmt.Sprintf("%s %v %d %d %s", relative, info.Mode(), info.Size(), info.ModTime().UnixNano(), digest))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprint(listing)
}
