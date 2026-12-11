package e2e

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	gocli "github.com/tmt-ninja/tmt/go/internal/cli"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestWorkspaceCodecRoundTripsMainRustPublication(t *testing.T) {
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if native == "" {
		t.Skip("set TMT_GO_PARITY_NATIVE to the main-derived Rust binary")
	}
	if !filepath.IsAbs(native) {
		t.Fatal("TMT_GO_PARITY_NATIVE must be absolute")
	}
	tmux, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	tmux, err = filepath.Abs(tmux)
	if err != nil {
		t.Fatal(err)
	}
	world := t.TempDir()
	userHome, bin := filepath.Join(world, "home"), filepath.Join(world, "bin")
	for _, path := range []string{userHome, bin} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(tmux, filepath.Join(bin, "tmux")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", userHome)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(world, "config"))
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	server := tmuxtest.Start(t)
	pane := strings.TrimSpace(server.Run("display-message", "-p", "-t", "t:", "#{pane_id}"))
	rustRoot := home.Root{Dir: filepath.Join(world, "rust")}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	env := append(tmuxtest.GuardEnv(), "HOME="+userHome, "SHELL=/bin/sh",
		"PATH="+bin+":/usr/bin:/bin", "TMT_HOME="+rustRoot.Dir,
		"XDG_CONFIG_HOME="+filepath.Join(world, "config"))
	call := func(input string, args ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(ctx, native, args...)
		cmd.Dir, cmd.Env = world, env
		cmd.Stdin = strings.NewReader(input)
		output, err := clitest.CombinedOutput(cmd)
		if err != nil {
			t.Fatalf("native %v: %v\n%s", args, err, output)
		}
		return output
	}
	discovery := call("", "discover", "--socket", server.Socket, "--json")
	var observed struct {
		Candidates []struct {
			Pane, Expect string
			Server       struct {
				PID   uint64
				Start string
			}
		}
	}
	if err := json.Unmarshal(discovery, &observed); err != nil {
		t.Fatalf("native discovery: %v\n%s", err, discovery)
	}
	var expect string
	var process core.ProcessIncarnation
	for _, candidate := range observed.Candidates {
		if candidate.Pane == pane {
			expect = candidate.Expect
			process = core.ProcessIncarnation{PID: candidate.Server.PID, StartIdentity: candidate.Server.Start}
		}
	}
	if expect == "" {
		t.Fatalf("native discovery did not fence the private pane %q: %s", pane, discovery)
	}
	call("", "add", "--socket", server.Socket, "--expect", expect, "--save", pane, "CodecWorker", "--json")
	// Stabilize tmux's shell-derived window name before both observations.
	server.Run("rename-window", "-t", pane, "codec-fixture")
	serverID := strings.TrimSpace(server.Run("show-options", "-sqv", "@tmt.server-id"))
	if serverID == "" {
		t.Fatal("native binding did not establish the private server marker")
	}
	// The backstop inspects recorded sockets. Give it an older topology with
	// the exact private process incarnation returned by native discovery.
	seed := workspace.Snapshot{
		CapturedAtMs: 1,
		Server:       workspace.SnapshotServer{Socket: server.Socket, Process: process, ID: &serverID},
		Sessions:     []workspace.SnapshotSession{{ID: "$0", Name: "old", Windows: []workspace.SnapshotLink{{Window: "@0", Active: true}}}},
		Windows:      []workspace.SnapshotWindow{{ID: "@0", ActivePane: pane, Layout: "old", Width: 120, Height: 40}},
		Panes:        []workspace.SnapshotPane{{ID: pane, Window: "@0", Cwd: world, Width: 120, Height: 40}},
	}
	old, err := workspace.EncodeSnapshot(seed)
	if err != nil {
		t.Fatal(err)
	}
	socketKey := fmt.Sprintf("%x", sha256.Sum256([]byte(server.Socket)))
	rustStore := filepath.Join(rustRoot.Dir, "workspace", socketKey)
	if err := os.MkdirAll(rustStore, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rustStore, "latest.json"), old, 0600); err != nil {
		t.Fatal(err)
	}
	capture := call(`{"version":1,"operation":"workspace.capture","input":{}}`, "api")
	var report struct{ Attempted, Published int }
	if err := json.Unmarshal(capture, &report); err != nil || report.Attempted != 1 || report.Published != 1 {
		t.Fatalf("native did not publish changed recovery bytes: %s (%v)", capture, err)
	}
	rust, err := workspace.Acquire(rustRoot, server.Socket, "", "")
	if err != nil {
		t.Fatalf("decode native publication: %v", err)
	}
	if rust.Generation == nil || len(rust.Snapshot.Panes) != 1 || rust.Snapshot.Panes[0].Identity == nil ||
		rust.Snapshot.Panes[0].Identity.Name != "CodecWorker" {
		t.Fatalf("native publication lacks captured binding: %+v", rust.Snapshot)
	}

	// Run the Go publisher on the same legacy baseline and observed topology
	// as native. The committed index and legacy projection must match bytes.
	publicationRoot := home.Root{Dir: filepath.Join(world, "go-publication")}
	publicationDir := filepath.Join(publicationRoot.Dir, "workspace", socketKey)
	if err := os.MkdirAll(publicationDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(publicationDir, "latest.json"), old, 0600); err != nil {
		t.Fatal(err)
	}
	if published, err := workspace.PublishRecorded(publicationRoot, rust.Snapshot); !published || err != nil {
		t.Fatalf("Go publication: %t, %v", published, err)
	}
	for _, file := range []string{"latest.json", "generations.json", "auto-" + rust.Digest + ".json"} {
		want, err := os.ReadFile(filepath.Join(rustStore, file))
		if err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(filepath.Join(publicationDir, file)); err != nil || !bytes.Equal(want, got) {
			t.Fatalf("publication %s differs: %v\nRust: %s\nGo: %s", file, err, want, got)
		}
	}
	encoded, err := workspace.EncodeSnapshot(rust.Snapshot)
	if err != nil {
		t.Fatal(err)
	}
	goRoot := home.Root{Dir: filepath.Join(world, "go")}
	store := filepath.Join(goRoot.Dir, "workspace", socketKey)
	if err := os.MkdirAll(store, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store, "latest.json"), encoded, 0600); err != nil {
		t.Fatal(err)
	}
	written, err := workspace.Acquire(goRoot, server.Socket, "", rust.Digest)
	if err != nil || !bytes.Equal(rust.Bytes, written.Bytes) {
		t.Fatalf("Rust and Go snapshot bytes differ: %v\nRust: %s\nGo: %s", err, rust.Bytes, encoded)
	}
	for _, name := range []string{"zeta", "alpha"} {
		call("", "workspace", "save", "--socket", server.Socket, name, "--json")
	}
	raw := call("", "workspace", "ls", "--socket", server.Socket, "--json")
	var listing struct{ Snapshots []workspace.SnapshotEntry }
	if err := json.Unmarshal(raw, &listing); err != nil {
		t.Fatalf("native inventory: %v\n%s", err, raw)
	}
	goList, err := workspace.Inventory(rustRoot, server.Socket)
	if err != nil || !reflect.DeepEqual(goList, listing.Snapshots) {
		t.Fatalf("Go inventory differs from native: %v\nnative: %s\nGo: %+v", err, raw, goList)
	}

	// Use the native-published generation and its exact saved UUID in two
	// private roots. Copy the closed SQLite fixture under the Go flavor name.
	copyFile := func(source, destination string) {
		t.Helper()
		body, err := os.ReadFile(source)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(destination, body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	copyFile(filepath.Join(rustStore, "saved-alpha.json"), filepath.Join(store, "saved-alpha.json"))
	copyFile(filepath.Join(rustRoot.Dir, "tmt.db"), filepath.Join(goRoot.Dir, home.DatabaseName))
	t.Setenv("TMT_HOME", rustRoot.Dir)
	t.Setenv("TMT_GO_HOME", goRoot.Dir)
	t.Setenv(flavor.EnvHome, goRoot.Dir)
	runGo := func(args ...string) []byte {
		t.Helper()
		clitest.RequireEnvironment(t, os.Environ())
		var stdout, stderr bytes.Buffer
		if status := gocli.Main(args, &stdout, &stderr); status != 0 || stderr.Len() != 0 {
			t.Fatalf("Go %v: exit %d\n%s\n%s", args, status, stdout.Bytes(), stderr.Bytes())
		}
		return stdout.Bytes()
	}
	show := []string{"workspace", "show", "--socket", server.Socket, "alpha", "--json"}
	verifyPreview := func(wantAction string) {
		t.Helper()
		nativeJSON, goJSON := call("", show...), runGo(show...)
		var nativePreview, goPreview map[string]any
		if err := json.Unmarshal(nativeJSON, &nativePreview); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(goJSON, &goPreview); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(goPreview, nativePreview) {
			t.Fatalf("preview differs\nnative: %s\nGo: %s", nativeJSON, goJSON)
		}
		session := goPreview["sessions"].([]any)[0].(map[string]any)
		pane := goPreview["panes"].([]any)[0].(map[string]any)
		identity := pane["identity"].(map[string]any)
		if session["action"] != wantAction || pane["action"] != "no_remembered_session" || identity["name"] != "CodecWorker" {
			t.Fatalf("invalid preview evidence: %s", goJSON)
		}
	}
	verifyPreview("name_in_use")

	// Seed a separate Go API store with the same closed DB and recorded
	// incarnation. Mirror the marker only onto this guarded private socket.
	liveRoot := filepath.Join(world, "go-live-capture")
	liveStore := filepath.Join(liveRoot, "workspace", socketKey)
	if err := os.MkdirAll(liveStore, 0700); err != nil {
		t.Fatal(err)
	}
	copyFile(filepath.Join(rustRoot.Dir, "tmt.db"), filepath.Join(liveRoot, home.DatabaseName))
	if err := os.WriteFile(filepath.Join(liveStore, "latest.json"), old, 0600); err != nil {
		t.Fatal(err)
	}
	if !flavor.NativeCompatible {
		marker := strings.TrimSpace(server.Run("show-options", "-pvq", "-t", pane, "@tmt.agent"))
		if marker == "" {
			t.Fatal("native binding marker absent")
		}
		server.Run("set-option", "-s", flavor.OptionNamespace+"server-id", serverID)
		server.Run("set-option", "-p", "-t", pane, flavor.OptionNamespace+"agent", marker)
	}
	t.Setenv(flavor.EnvHome, liveRoot)
	goAPI := func() []byte {
		t.Helper()
		input, err := os.CreateTemp(world, "api-input")
		if err != nil {
			t.Fatal(err)
		}
		defer input.Close()
		if _, err := input.WriteString(`{"version":1,"operation":"workspace.capture","input":{}}`); err != nil {
			t.Fatal(err)
		}
		if _, err := input.Seek(0, 0); err != nil {
			t.Fatal(err)
		}
		actualStdin := os.Stdin
		defer func() { os.Stdin = actualStdin }()
		os.Stdin = input
		return runGo("api")
	}
	if report := bytes.TrimSpace(goAPI()); string(report) != `{"attempted":1,"published":1,"skipped":0}` {
		t.Fatalf("Go API did not capture the private socket: %s", report)
	}
	goCaptured, err := workspace.Acquire(home.Root{Dir: liveRoot}, server.Socket, "", "")
	if err != nil || goCaptured.Generation == nil {
		t.Fatalf("Go capture did not commit new recovery bytes: %+v, %v", goCaptured.Generation, err)
	}
	goCaptured.Snapshot.CapturedAtMs = rust.Snapshot.CapturedAtMs
	goTopology, err := workspace.EncodeSnapshot(goCaptured.Snapshot)
	if err != nil || !bytes.Equal(goTopology, encoded) {
		t.Fatalf("bounded Go topology differs from main Rust: %v\nGo: %s\nRust: %s", err, goTopology, encoded)
	}
	if report := bytes.TrimSpace(goAPI()); string(report) != `{"attempted":0,"published":0,"skipped":1,"reasons":{"not_due":1}}` {
		t.Fatalf("Go API did not coalesce a repeat capture: %s", report)
	}
	if err := os.WriteFile(filepath.Join(liveRoot, "config.json"), []byte(`{"workspace":{"snapshotEnabled":false}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if report := bytes.TrimSpace(goAPI()); string(report) != `{"attempted":0,"published":0,"skipped":0}` {
		t.Fatalf("Go API ignored global capture disable: %s", report)
	}
	t.Setenv(flavor.EnvHome, goRoot.Dir)
	server.Run("kill-server")
	// An exited tmux can leave a socket pathname behind. Remove only the
	// exact private fixture entry to model a definitely absent socket.
	if err := os.Remove(server.Socket); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	verifyPreview("create")
	nativeText := call("", show[:len(show)-1]...)
	goText := runGo(show[:len(show)-1]...)
	// A second boundary cannot hide a difference in topology or content.
	nativeBody, goBody := bytes.SplitN(nativeText, []byte{'\n'}, 2), bytes.SplitN(goText, []byte{'\n'}, 2)
	head := []byte("Workspace on " + server.Socket + " (captured ")
	if len(nativeBody) != 2 || len(goBody) != 2 || !bytes.HasPrefix(nativeBody[0], head) ||
		!bytes.HasPrefix(goBody[0], head) || !bytes.Equal(nativeBody[1], goBody[1]) {
		t.Fatalf("human preview differs\nnative: %s\nGo: %s", nativeText, goText)
	}
	for _, sidecar := range []string{"-wal", "-shm"} {
		if _, err := os.Lstat(filepath.Join(goRoot.Dir, home.DatabaseName+sidecar)); !os.IsNotExist(err) {
			t.Fatalf("preview created a fixture database sidecar %s: %v", sidecar, err)
		}
	}
	// Native save copies the current latest bytes verbatim despite the index.
	// Removing that name preserves both the previously saved alpha and latest.
	namedBytes := append(bytes.Clone(rust.Bytes), '\n')
	for _, dir := range []string{rustStore, store} {
		if err := os.WriteFile(filepath.Join(dir, "latest.json"), namedBytes, 0600); err != nil {
			t.Fatal(err)
		}
	}
	compareNamed := func(command string) {
		t.Helper()
		arguments := []string{"workspace", command, "--socket", server.Socket, "exact", "--json"}
		nativeJSON, goJSON := call("", arguments...), runGo(arguments...)
		var want, got map[string]any
		if err := json.Unmarshal(nativeJSON, &want); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(goJSON, &got); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s JSON differs\nnative: %s\nGo: %s", command, nativeJSON, goJSON)
		}
	}
	compareNamed("save")
	for _, dir := range []string{rustStore, store} {
		got, err := os.ReadFile(filepath.Join(dir, "saved-exact.json"))
		if err != nil || !bytes.Equal(got, namedBytes) {
			t.Fatalf("save did not preserve exact bytes: %v", err)
		}
	}
	compareNamed("rm")
	for _, dir := range []string{rustStore, store} {
		if _, err := os.Lstat(filepath.Join(dir, "saved-exact.json")); !os.IsNotExist(err) {
			t.Fatalf("rm left the selected entry: %v", err)
		}
		for file, want := range map[string][]byte{"latest.json": namedBytes, "saved-alpha.json": rust.Bytes} {
			got, err := os.ReadFile(filepath.Join(dir, file))
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("rm changed %s: %v", file, err)
			}
		}
	}

}
