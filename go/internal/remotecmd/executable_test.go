package remotecmd

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/control"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/objects"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// The peer only answers the two startup operations. No real Core or tmux.
const coreFixture = `#!/bin/sh
set -eu
test "$1" = api
input=$(/bin/cat)
echo "$input" >> "$HOME/calls"
case "$input" in
 *capabilities*) test ! -e "$HOME/invalid-capabilities" || { echo '{}'; exit 0; }; echo '{"version":1,"limits":{"inputBytes":1024,"outputBytes":4096}}' ;;
 *storage.root*) printf '{"dataRoot":"%s/state"}' "$HOME" ;;
 *) exit 1 ;;
esac
`

func buildRemote(t *testing.T, ctx context.Context, flags ...string) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "tmt-remote")
	if b, err := clitest.FixtureBuild(ctx, append(flags, "-o", exe, "../../cmd/tmt-remote")...).CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, b)
	}
	return exe
}

func TestExecutableServeLifecycle(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	verifyLifecycle(t, ctx, buildRemote(t, ctx))
}

func TestExecutableHelpAndVersionUseNoState(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	exe, root := buildRemote(t, ctx), t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, exe, args...)
		cmd.Dir = root
		cmd.Env = []string{"HOME=" + root, "TMT_HOME=" + filepath.Join(root, "home"),
			"TMT_GO_HOME=" + filepath.Join(root, "go"), "TMT_EXECUTABLE=relative", "NO_COLOR=1", "LC_ALL=C"}
		var out, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &stderr
		if err := clitest.Run(cmd); err != nil || stderr.Len() != 0 {
			t.Fatalf("%q = %v, stderr %q", args, err, &stderr)
		}
		return out.String()
	}
	for _, flag := range []string{"--version", "-V"} {
		if got := run(flag); got != "remote "+Version+"\n" {
			t.Fatalf("%s = %q", flag, got)
		}
	}
	if got := run("backup", "objects", "--help"); got != run("help", "backup") || !strings.Contains(got, "--output") {
		t.Fatal(got)
	}
	help := run("--help")
	for _, alias := range []string{"-h", "help"} {
		if got := run(alias); got != help {
			t.Fatalf("%q differs from --help", alias)
		}
	}
	for _, text := range []string{"Usage: tmt remote", "Optional local remote door (pilot)", "Core never listens.", "Examples:"} {
		if !strings.Contains(help, text) {
			t.Fatalf("help missing %q: %s", text, help)
		}
	}
	if got := run("help", "status"); got != run("status", "--help") {
		t.Fatalf("status's help route changed: %q", got)
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatalf("offline commands changed the private root: %v, %v", entries, err)
	}
}

func verifyLifecycle(t *testing.T, ctx context.Context, exe string) {
	t.Helper()
	root, err := os.MkdirTemp("", "door-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	core := filepath.Join(root, "core")
	if err := os.WriteFile(core, []byte(coreFixture), 0700); err != nil {
		t.Fatal(err)
	}
	installFakeOpeners(t, root)
	configure := func(c *exec.Cmd) {
		c.Dir = root
		c.Env = []string{"HOME=" + root, "TMT_EXECUTABLE=" + core, "TMT_HOME=" + filepath.Join(root, "home"), "PATH=" + root, "NO_COLOR=1", "TMT_AGENT=1"}
	}
	run := func(success bool, args ...string) string {
		t.Helper()
		c := exec.CommandContext(ctx, exe, args...)
		configure(c)
		var stderr bytes.Buffer
		c.Stderr = &stderr
		b, err := clitest.Output(c)
		if (err == nil) != success || stderr.Len() != 0 {
			t.Fatalf("%v: %v %s %s", args, err, b, stderr.String())
		}
		return strings.TrimSpace(string(b))
	}
	expect := func(got, want string) {
		t.Helper()
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
	dir := filepath.Join(root, "state", "remote")
	read := func(name string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	expect(run(true, "status", "--json"), `{"lastPort":null,"running":false}`)
	expect(run(true, "stop", "--json"), `{"running":false}`)
	expect(run(true, "restart", "--json", "--no-open"), `{"outcome":"not-running","reason":null}`)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("discovery created state")
	}
	verifySettings(t, dir, run)
	if got := run(false, "approve", remoteprotocol.NewID(), "--json"); !strings.Contains(got, "REMOTE_NOT_RUNNING") || !strings.Contains(got, "tmt remote serve --background") {
		t.Fatalf("approve without a serving owner = %s", got)
	}
	if err := os.Remove(filepath.Join(root, "calls")); err != nil {
		t.Fatal(err)
	}
	c := exec.CommandContext(ctx, exe, "serve", "--json")
	configure(c)
	stdout, err := c.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	c.Stderr = &stderr
	if err := clitest.Start(c); err != nil {
		t.Fatal(err)
	}
	waited := false
	defer func() {
		if !waited {
			_ = c.Process.Kill()
			_ = c.Wait()
		}
	}()
	b, err := bufio.NewReader(stdout).ReadBytes('\n')
	var first descriptor
	if err != nil || json.Unmarshal(b, &first) != nil || first.State != "ready" || first.Calls != 2 {
		t.Fatalf("startup: %v %s", err, b)
	}
	origin, prefix, _ := strings.Cut(first.Address, "/r/")
	host := strings.TrimPrefix(origin, "http://")
	request := func(method, path, headers string) string {
		t.Helper()
		conn, err := net.DialTimeout("tcp4", host, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		if _, err := fmt.Fprintf(conn, "%s %s HTTP/1.1\r\nHost: %s\r\n%s", method, path, host, headers); err != nil {
			t.Fatal(err)
		}
		response, err := io.ReadAll(conn)
		if err != nil {
			t.Fatal(err)
		}
		return string(response)
	}
	if !strings.HasPrefix(request("GET", "/", "\r\n"), "HTTP/1.1 200") {
		t.Fatal("home page unavailable")
	}
	for _, o := range []string{"", "Origin: null\r\n", "Origin: https://evil.example\r\n", "Origin: chrome-extension://aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\r\n"} {
		if got := request("POST", "/r/"+prefix+"/append", o+"Content-Type: application/json\r\nContent-Length: 2\r\n\r\n{}"); !strings.HasPrefix(got, "HTTP/1.1 404") {
			t.Fatalf("origin %q: %q", o, got)
		}
	}
	for _, name := range []string{"key.lock", "machine.key", "serve.lock", "remote.db"} {
		info, err := os.Lstat(filepath.Join(dir, name))
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
			t.Fatalf("unsafe %s: %v", name, err)
		}
	}
	mountPath := "/r/" + prefix + "/x/colab/api/pages"
	if !strings.HasPrefix(request("GET", mountPath, "\r\n"), "HTTP/1.1 404") {
		t.Fatal("absent extension admitted")
	}
	verifyLateMount(t, root, func() string { return request("GET", mountPath, "\r\n") })
	calls, err := os.ReadFile(filepath.Join(root, "calls"))
	if err != nil || bytes.Count(calls, []byte("\n")) != 2 || !bytes.Contains(calls, []byte("capabilities")) || !bytes.Contains(calls, []byte("storage.root")) {
		t.Fatalf("calls %s: %v", calls, err)
	}
	key := read("machine.key")
	if len(key) != 32 {
		t.Fatal("invalid seed size")
	}
	if !strings.Contains(run(false, "serve", "--json"), "REMOTE_ALREADY_SERVING") {
		t.Fatal("duplicate admitted")
	}
	expect(run(true, "status", "--machine", "--json"), fmt.Sprintf(`{"machineId":%q,"origin":%q,"path":"/r/%s","running":true}`, first.Machine, origin, prefix))
	verifyOwnerCommands(t, root, origin, run)
	person, id := enrollDevice(t, ctx, exe, configure, first, false, run)
	otherPerson, otherID := enrollDevice(t, ctx, exe, configure, first, true, run)
	verifyLiveMutations(t, run, person, id)
	if err := c.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	err = c.Wait()
	waited = true
	if err != nil || stderr.Len() != 0 {
		t.Fatalf("shutdown: %v %s", err, stderr.String())
	}
	if _, err := os.Lstat(filepath.Join(dir, "control.sock")); !os.IsNotExist(err) {
		t.Fatal("control not removed")
	}
	verifyOfflineMutations(t, run, person, id, otherPerson, otherID)
	occupied, err := net.Listen("tcp4", host)
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	if !strings.Contains(run(false, "serve", "--background", "--json"), "REMOTE_PORT_BUSY") {
		t.Fatal("busy remembered port fell back")
	}
	if !strings.Contains(read("serve-error.json"), `"phase":"bind"`) {
		t.Fatal("missing bind record")
	}
	if !strings.Contains(run(false, "serve", "--port", strings.TrimPrefix(host, "127.0.0.1:"), "--json"), "REMOTE_PORT_BUSY") {
		t.Fatal("explicit busy port fell back")
	}
	if err := occupied.Close(); err != nil {
		t.Fatal(err)
	}
	stopped := false
	defer func() {
		if !stopped {
			cleanup := exec.CommandContext(ctx, exe, "stop", "--json")
			configure(cleanup)
			if err := clitest.Run(cleanup); err != nil {
				t.Errorf("cleanup: %v", err)
			}
		}
	}()
	initial := checkDocument(t, run(true, "serve", "--background", "--json"))
	if initial.text("address") != first.Address {
		t.Fatal("wrong background address")
	}
	owner := control.Client{Directory: dir}
	window := initial.text("windowId")
	invalid := filepath.Join(root, "invalid-capabilities")
	if err := os.WriteFile(invalid, nil, 0600); err != nil {
		t.Fatal(err)
	}
	expect(run(true, "restart", "--json"), `{"outcome":"unconfirmed","reason":"candidate"}`)
	if err := os.Remove(invalid); err != nil {
		t.Fatal(err)
	}
	before, err := owner.RestartSnapshot(ctx)
	if err != nil || before == nil || before.WindowID != window {
		t.Fatal("candidate failure disturbed owner", err)
	}
	verifyBusyRestart(t, ctx, owner, run, window)
	expect(run(true, "restart", "--json"), `{"outcome":"restarted","reason":null}`)
	after, err := owner.RestartSnapshot(ctx)
	if err != nil || after == nil || after.WindowID == window {
		t.Fatal("restart did not replace window", err)
	}
	expect(run(true, "status", "--machine", "--json"), fmt.Sprintf(`{"machineId":%q,"origin":%q,"path":"/r/%s","running":true}`, first.Machine, origin, prefix))
	expect(read("machine.key"), key)
	expect(run(true, "stop", "--json"), `{"stopped":true}`)
	const damaged = "not an object ledger"
	if err := os.WriteFile(filepath.Join(dir, "objects.db"), []byte(damaged), 0600); err != nil {
		t.Fatal(err)
	}

	answer := run(true, "serve", "--background", "--json")
	var second descriptor
	if json.Unmarshal([]byte(answer), &second) != nil || second.Address != first.Address || second.Machine != first.Machine || second.Window == first.Window || key != read("machine.key") {
		t.Fatalf("restart: %s", answer)
	}
	expect(read("serve-error.json"), "")
	objects := run(true, "status", "--objects", "--json")
	if !strings.Contains(objects, `"reason":"storage"`) || !strings.Contains(objects, `"state":"unavailable"`) {
		t.Fatalf("missing degraded status: %s", objects)
	}
	if !strings.HasPrefix(request("GET", "/", "\r\n"), "HTTP/1.1 200") {
		t.Fatal("storage failure closed door")
	}
	expect(read("objects.db"), damaged)
	expect(run(true, "restart", "--json"), `{"outcome":"unconfirmed","reason":"unknown"}`)
	expect(run(true, "status", "--machine", "--json"), fmt.Sprintf(`{"machineId":%q,"origin":%q,"path":"/r/%s","running":true}`, first.Machine, origin, prefix))
	expect(read("machine.key"), key)
	expect(run(true, "stop", "--json"), `{"stopped":true}`)
	stopped = true
	expect(run(true, "stop", "--json"), `{"running":false}`)
	expect(run(true, "status", "--json"), fmt.Sprintf(`{"lastPort":%s,"running":false}`, strings.TrimPrefix(host, "127.0.0.1:")))
	// Keep the remembered port occupied while asking for explicit zero.
	other, err := net.Listen("tcp4", host)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	stopped = false
	human := run(true, "serve", "--port", "0")
	var live struct {
		Origin  string `json:"origin"`
		Path    string `json:"path"`
		Running bool   `json:"running"`
	}
	if err := json.Unmarshal([]byte(run(true, "status", "--json")), &live); err != nil || !live.Running || live.Origin == origin || live.Path != "/r/"+prefix {
		t.Fatalf("explicit zero status: %+v %v", live, err)
	}
	if !strings.Contains(human, "\n"+live.Origin+"/\n") || strings.Contains(human, live.Path) {
		t.Fatalf("human output %q", human)
	}
	if page, err := getHome(live.Origin); err != nil || !strings.Contains(page, `src="/sdk/shell.js"`) {
		t.Fatalf("human link did not serve shell: %v", err)
	}
	expect(run(true, "stop", "--json"), `{"stopped":true}`)
	stopped = true
}

// An independent object recovery probe may arrive on the same listener.
// Refuse it without mistaking it for the one mounted GET.
func verifyLateMount(t *testing.T, root string, get func() string) {
	t.Helper()
	dir := filepath.Join(root, "state", "colab")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "door.sock")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(6 * time.Second)
	if err := l.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		for {
			c, err := l.AcceptUnix()
			if err != nil {
				done <- err
				return
			}
			_ = c.SetDeadline(deadline)
			r := bufio.NewReader(c)
			first, err := r.ReadString('\n')
			for err == nil {
				var line string
				line, err = r.ReadString('\n')
				if line == "\r\n" {
					break
				}
			}
			if err != nil {
				c.Close()
				done <- err
				return
			}
			if first == "GET /.tmt/remote/object-channel-v1 HTTP/1.1\r\n" {
				c.Close()
				continue
			}
			if first != "GET /api/pages HTTP/1.1\r\n" {
				c.Close()
				done <- fmt.Errorf("unexpected mount %q", first)
				return
			}
			_, err = io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 5\r\n\r\ncolab")
			c.Close()
			done <- err
			return
		}
	}()
	defer func() {
		_ = l.Close()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	if reply := get(); !strings.HasSuffix(reply, "\r\n\r\ncolab") {
		t.Fatalf("mount: %s", reply)
	}
}

func verifyBusyRestart(t *testing.T, ctx context.Context, owner control.Client, run runCommand, window string) {
	t.Helper()
	stream, err := owner.Begin(ctx, "pair", "")
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	offer, err := stream.Next()
	if err != nil || fields(offer).text("event") != "offer" {
		t.Fatal("expected a manual offer", err)
	}
	if got := run(true, "restart", "--json"); got != `{"outcome":"deferred","reason":"busy"}` {
		t.Fatal(got)
	}
	before, err := owner.RestartSnapshot(ctx)
	if err != nil || before == nil || before.WindowID != window {
		t.Fatal("busy restart disturbed owner", err)
	}
	if err := stream.Answer(false, nil); err != nil {
		t.Fatal(err)
	}
	ended, err := stream.Next()
	if err != nil || fields(ended).text("event") != "ended" {
		t.Fatal("lost manual offer", err)
	}
}

func TestExecutableObjectBackup(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	exe, root := buildRemote(t, ctx), t.TempDir()
	core := filepath.Join(root, "core")
	if err := os.WriteFile(core, []byte(coreFixture), 0700); err != nil {
		t.Fatal(err)
	}
	open := func(path string) objects.Handle {
		t.Helper()
		store, err := remotestore.OpenServing(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := store.Close(); err != nil {
				t.Error(err)
			}
		})
		local, err := objects.Open(ctx, store, objects.ContractQuotas(), func() int64 { return 1000 })
		if err != nil {
			t.Fatal(err)
		}
		h, err := local.Handle("colab")
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	h := open(filepath.Join(root, "state"))
	ns := objects.ID{1}
	payload := []byte("private payload")
	spec := objects.Spec{Intent: objects.ID{2}, Key: objects.Key{Namespace: ns, Object: objects.ID{3}}, Digest: sha256.Sum256(payload), Length: int64(len(payload)), Binding: []byte("private binding")}
	if _, err := h.Begin(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Append(ctx, spec.Intent, 0, payload); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Commit(ctx, spec.Intent); err != nil {
		t.Fatal(err)
	}
	list := func(handle objects.Handle) []objects.ListedObject {
		t.Helper()
		rows, err := handle.List(ctx, ns, nil, 10)
		if err != nil || len(rows) != 1 {
			t.Fatalf("list = %d rows, %v", len(rows), err)
		}
		return rows
	}
	want := list(h)
	dest := filepath.Join(root, "copy with spaces")
	path := filepath.Join(dest, "remote", "objects.db")
	run := func(success bool) []byte {
		t.Helper()
		cmd := exec.CommandContext(ctx, exe, "backup", "objects", "--output", path, "--json")
		cmd.Env = []string{"HOME=" + root, "TMT_EXECUTABLE=" + core, "TMT_HOME=" + filepath.Join(root, "home"), "PATH=" + root}
		cmd.Dir = root
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := clitest.Output(cmd)
		if (err == nil) != success || stderr.Len() != 0 || bytes.Contains(out, []byte("private binding")) || bytes.Contains(out, payload) {
			t.Fatalf("unexpected backup output or status: %v", err)
		}
		return out
	}
	out := run(true)
	var got struct {
		Path          string `json:"path"`
		Bytes         int64  `json:"bytes"`
		Objects       int64  `json:"objects"`
		SchemaVersion int    `json:"schemaVersion"`
	}
	if err := json.Unmarshal(out, &got, json.RejectUnknownMembers(true)); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 || got.Path != path || got.Bytes != info.Size() || got.Bytes <= 0 || got.Objects != 1 || got.SchemaVersion != 1 {
		t.Fatalf("backup metadata %+v, %v", got, err)
	}
	parent, err := os.Stat(filepath.Dir(path))
	if err != nil || parent.Mode().Perm() != 0700 {
		t.Fatalf("backup parent: %v %v", parent, err)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(entries) != 1 || entries[0].Name() != "objects.db" {
		t.Fatalf("backup files: %v, %v", entries, err)
	}
	if !bytes.Contains(run(false), []byte("REMOTE_BACKUP_FAILED")) {
		t.Fatal("missing overwrite refusal")
	}
	if !slices.Equal(want, list(open(dest))) || !slices.Equal(want, list(h)) {
		t.Fatal("object list changed")
	}
}
