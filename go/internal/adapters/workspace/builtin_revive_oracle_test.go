package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestWorkspaceBuiltinRevivesPrivateSavedMember(t *testing.T) {
	buildDir := t.TempDir()
	executable := filepath.Join(buildDir, flavor.Binary)
	args := []string{"build", "-o", executable}
	if flavor.NativeCompatible {
		args = append(args, "-tags", "nativecompat")
	}
	args = append(args, "../../../cmd/tmt-go")
	build := exec.CommandContext(t.Context(), "go", args...)
	build.Env = tmuxtest.Env()
	if body, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build private Core: %v\n%s", err, body)
	}
	const fake = `package main

import (
	"bufio"
	"fmt"
	"os"
	"strings"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "--version" {
		fmt.Println("codex-cli 0.110.0")
		return
	}
	cwd, err := os.Getwd()
	if err != nil { panic(err) }
	path := os.Getenv("RESTORE_PROOF")
	if err := os.WriteFile(path+".tmp", []byte(strings.Join(append([]string{cwd}, os.Args[1:]...), "\n")+"\n"), 0600); err != nil { panic(err) }
	if err := os.Rename(path+".tmp", path); err != nil { panic(err) }
	fmt.Println("› Ask Codex to do anything")
	fmt.Println("← for agents · ? for shortcuts")
	for console := bufio.NewScanner(os.Stdin); console.Scan(); {}
}
`
	source := filepath.Join(buildDir, "fake.go")
	if err := os.WriteFile(source, []byte(fake), 0600); err != nil {
		t.Fatal(err)
	}
	fakeBinary := filepath.Join(buildDir, "codex")
	build = exec.CommandContext(t.Context(), "go", "build", "-o", fakeBinary, source)
	build.Env = tmuxtest.Env()
	if body, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build private fake Codex: %v\n%s", err, body)
	}
	fakeBytes, err := os.ReadFile(fakeBinary)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, executable, envHome string
		native                    bool
	}{{"go", executable, flavor.EnvHome, false}, {"native", os.Getenv("TMT_GO_PARITY_NATIVE"), "TMT_HOME", true}} {
		if tc.executable == "" {
			continue
		}
		for _, fresh := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/fresh=%t", tc.name, fresh), func(t *testing.T) {
				verifyBuiltinRevival(t, tc.executable, tc.envHome, fakeBytes, tc.native, fresh)
			})
		}
	}
}

func verifyBuiltinRevival(t *testing.T, executable, envHome string, fake []byte, native, fresh bool) {
	t.Helper()
	world, err := os.MkdirTemp("/tmp", "g4-wsr-")
	if err != nil {
		t.Fatal(err)
	}
	userHome, folder, bin := filepath.Join(world, "home"), filepath.Join(world, "work"), filepath.Join(world, "bin")
	root, err := home.Resolve(func(key string) (string, bool) {
		return filepath.Join(world, "state"), key == flavor.EnvHome
	}, userHome)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		sockets, err := filepath.Glob(filepath.Join(root.Dir, "pty", "pty_*.sock"))
		for _, path := range sockets {
			err = errors.Join(err, closeBuiltinOracleSocket(path))
		}
		if err != nil {
			t.Errorf("private restore cleanup unconfirmed, retained %s: %v", world, err)
			return
		}
		if err := os.RemoveAll(world); err != nil {
			t.Error(err)
		}
	}()
	if !native {
		// Keep the socket path short even when the test's TMPDIR is long.
		// The process-wide migration is fixture setup, outside the restore deadline.
		seed := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
		if err := os.Mkdir(root.Dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.CopyFS(root.Dir, os.DirFS(seed.Dir)); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	for _, dir := range []string{userHome, folder, bin, filepath.Join(world, "codex-home"), filepath.Join(world, "claude-home"), filepath.Join(world, "gemini-home")} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	proof := filepath.Join(world, "argv")
	if err := os.WriteFile(filepath.Join(bin, "codex"), fake, 0700); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"claude", "gemini"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\nexit 97\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	// No discovery of host providers or a default socket is possible.
	env := append(tmuxtest.GuardEnv(), "HOME="+userHome, envHome+"="+root.Dir, "PATH="+bin+":/usr/bin:/bin",
		"XDG_CONFIG_HOME="+filepath.Join(world, "config"), "CODEX_HOME="+filepath.Join(world, "codex-home"),
		"CLAUDE_CONFIG_DIR="+filepath.Join(world, "claude-home"), "GEMINI_CLI_HOME="+filepath.Join(world, "gemini-home"),
		"RESTORE_PROOF="+proof)
	id := core.IdentityID("60000000-0000-4000-8000-000000000010")
	const providerSession = "ed3e0815-19b0-468f-897d-c4217150d2df"
	nativeDB := filepath.Join(root.Dir, "tmt.db")
	database := root.Database
	if native {
		cmd := exec.CommandContext(ctx, executable, "identity", "create", "Recovered", "--json")
		cmd.Dir, cmd.Env = world, env
		body, err := clitest.CombinedOutput(cmd)
		var result struct{ Identity core.Identity }
		if decodeErr := json.Unmarshal(body, &result); err != nil || decodeErr != nil || !core.ValidUUID(string(result.Identity.ID)) {
			t.Fatalf("create native fixture: %v, decode %v\n%s", err, decodeErr, body)
		}
		id = result.Identity.ID
		database = nativeDB
	} else {
		store, err := storage.Open(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		writeErr := store.Write(ctx, func(tx ports.StoreTx) error {
			return tx.Identities().Insert(core.Identity{ID: id, Name: "Recovered", CanonicalName: "recovered", Lifetime: core.LifetimeSaved}, 1000)
		})
		if err := errors.Join(writeErr, store.Close()); err != nil {
			t.Fatal(err)
		}
	}
	seedBuiltinRevival(t, ctx, root, database, id, providerSession, folder)

	run := func() BuiltinRestoreRow {
		t.Helper()
		args := []string{"workspace", "restore", "--host", "pty", "--json"}
		if fresh {
			args = append(args, "--fresh")
		}
		cmd := exec.CommandContext(ctx, executable, args...)
		cmd.Dir, cmd.Env = world, env
		body, err := clitest.CombinedOutput(cmd)
		var report struct {
			Status  string
			Members []BuiltinRestoreRow
		}
		if decodeErr := json.Unmarshal(body, &report); err != nil || decodeErr != nil || report.Status != "completed" ||
			len(report.Members) != 1 || report.Members[0].IdentityID != id {
			if contents, err := os.ReadFile(proof); err == nil {
				t.Logf("private fake argv: %s", contents)
			}
			logs, _ := filepath.Glob(filepath.Join(root.Dir, "pty", "*.startup.log"))
			for _, path := range logs {
				if contents, err := os.ReadFile(path); err == nil {
					t.Logf("%s: %s", filepath.Base(path), contents)
				}
			}
			t.Fatalf("restore %q: %v, decode %v\n%s", args, err, decodeErr, body)
		}
		if native && root.Database != nativeDB {
			for _, suffix := range []string{"", "-wal"} {
				data, err := os.ReadFile(nativeDB + suffix)
				if suffix != "" && errors.Is(err, os.ErrNotExist) {
					if err := os.Remove(root.Database + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
						t.Fatal(err)
					}
					continue
				}
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(root.Database+suffix, data, 0600); err != nil {
					t.Fatal(err)
				}
			}
		}
		return report.Members[0]
	}
	wantReason := "resume_requested"
	if fresh {
		wantReason = "fresh"
	}
	if row := run(); row.Status != "started" || row.Reason != wantReason {
		t.Fatalf("first restore = %+v", row)
	}
	// The fake publishes its exact cwd and argv before it reads the console.
	// Re-observe the committed binding and peer only after that fixture signal.
	raw := readBuiltinRevivalProof(t, ctx, proof)
	records, err := storage.ReadWorkspacePreview(ctx, root, []core.IdentityID{id})
	if err != nil || len(records) != 1 || records[0].Binding == nil {
		t.Fatalf("read exact restored binding: %+v (%v)", records, err)
	}
	observed, err := pty.ReadTerminalState(ctx, root, records[0].Identity, *records[0].Binding)
	if err != nil || observed.Ended != nil || observed.Shell {
		t.Fatalf("read exact restored member: %+v (%v)", observed, err)
	}
	actual := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	resolved, err := filepath.EvalSymlinks(actual[0])
	expected, wantErr := filepath.EvalSymlinks(folder)
	if err != nil || wantErr != nil || resolved != expected {
		t.Fatalf("fake started in %q, want %q (%v, %v)", actual[0], folder, err, wantErr)
	}
	if slices.Contains(actual[1:], "resume") == fresh || slices.Contains(actual[1:], providerSession) == fresh {
		t.Fatalf("fresh=%t, provider argv = %q", fresh, actual[1:])
	}
	if row := run(); row.Status != "skipped" || row.Reason != "live" {
		t.Fatalf("repeat restore = %+v", row)
	}
	next, err := storage.ReadWorkspacePreview(ctx, root, []core.IdentityID{id})
	if err != nil || len(next) != 1 || next[0].Binding == nil || next[0].Binding.ID != records[0].Binding.ID {
		t.Fatalf("repeat restore replaced live binding: %+v (%v)", next, err)
	}
}

func seedBuiltinRevival(t *testing.T, ctx context.Context, root home.Root, database string, id core.IdentityID, session, folder string) {
	t.Helper()
	db, err := sql.Open("sqlite", database)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(ctx, `INSERT INTO identity_session_preferences
		(identity_id, preferred_harness, remembered_harness, runtime_mode, provider_session_id, channel)
		VALUES (?, 'codex', 'codex', 'embedded', ?, 0)`, id, session)
	if err := errors.Join(err, db.Close()); err != nil {
		t.Fatal(err)
	}
	harness, mode := "codex", "embedded"
	data, err := EncodeBuiltin(BuiltinSnapshot{CapturedAtMs: 1234, Members: []BuiltinMember{{
		Cwd: &folder, Identity: SnapshotIdentity{ID: string(id), Name: "Recovered", Lifetime: "saved",
			Binding: "previous", Harness: &harness, Mode: &mode, Session: &session},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root.Dir, "workspace", "pty")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "latest.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
}

func readBuiltinRevivalProof(t *testing.T, ctx context.Context, path string) []byte {
	t.Helper()
	timer := time.NewTicker(10 * time.Millisecond)
	defer timer.Stop()
	for {
		raw, err := os.ReadFile(path)
		if err == nil {
			return raw
		}
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		select {
		case <-ctx.Done():
			t.Fatalf("private provider did not record its argv: %v", ctx.Err())
		case <-timer.C:
		}
	}
}
