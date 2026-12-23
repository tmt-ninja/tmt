package remotecmd

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// A command that needs Remote starts it. A refusal says what did not happen and
// what to run next, and leaves nothing behind.
func TestExecutableStartsRemoteOrSaysTheNextCommand(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	root, err := os.MkdirTemp("/tmp", "say-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	if err := os.WriteFile(filepath.Join(root, "core"), []byte(coreFixture), 0700); err != nil {
		t.Fatal(err)
	}
	w := accessWorld{t: t, ctx: ctx, exe: buildRemote(t, ctx), root: root}
	defer func() {
		c := exec.CommandContext(context.WithoutCancel(ctx), w.exe, "stop", "--json")
		w.configure(c)
		if err := clitest.Run(c); err != nil {
			t.Errorf("cleanup: %v", err)
		}
	}()
	running := func() bool {
		t.Helper()
		return string(checkDocument(t, w.run(true, "status", "--json"))["running"]) != "false"
	}
	says := func(code string, args []string, words ...string) {
		t.Helper()
		got := checkDocument(t, w.run(false, args...)).object("error")
		for _, word := range words {
			if got.text("code") != code || !strings.Contains(got.text("message"), word) {
				t.Errorf("%v = %v, want %s with %q", args, got, code, word)
			}
		}
	}
	network := func(origin string, more ...string) []string {
		return append([]string{"serve", "--background", "--json", "--listen", "127.0.0.1:0", "--public-origin", origin, "--tls", "proxy", "--proxy-peers", "127.0.0.1/32"}, more...)
	}

	says("REMOTE_INPUT_INVALID", []string{"open", "/r/other", "--no-open", "--json"}, "target")
	says("REMOTE_NOT_RUNNING", []string{"members", "invite", "Pat", "--json"}, "Nothing was changed", "tmt remote serve --background --listen")
	says("REMOTE_INPUT_INVALID", []string{"agents", "create", "--json"}, "No agent was invited", "tmt remote agents create <name>")
	says("REMOTE_INPUT_INVALID", []string{"members", "confirm", "x", "--json"}, "No device was confirmed", "<four words>")
	if running() {
		t.Fatal("a refused command started Remote")
	}
	// Settings for serve in the environment never open the network entry here.
	open := exec.CommandContext(ctx, w.exe, "open", "/remote/", "--no-open", "--json")
	w.configure(open)
	open.Env = append(open.Env, "TMT_REMOTE_LISTEN=127.0.0.1:0", "TMT_REMOTE_PUBLIC_ORIGIN="+entryOrigin, "TMT_REMOTE_TLS=proxy", "TMT_REMOTE_PROXY_PEERS=127.0.0.1/32")
	out, err := clitest.Output(open)
	if err != nil {
		t.Fatalf("open: %v %s", err, out)
	}
	if got := checkDocument(t, string(out)); !strings.HasPrefix(got.text("link"), "http://127.0.0.1:") || !running() {
		t.Fatalf("open = %v", got)
	}
	if status := checkDocument(t, w.run(true, "status", "--json")); status["origins"] != nil {
		t.Fatalf("open started the network entry: %v", status)
	}
	says("REMOTE_NETWORK_CLOSED", []string{"members", "invite", "Pat", "--json"}, "Nothing was changed", "tmt remote stop", "--listen")
	says("REMOTE_NETWORK_CLOSED", []string{"members", "confirm", remoteprotocol.NewID(), "a", "b", "c", "d", "--json"}, "Nothing was changed")
	w.run(true, "stop", "--json")

	busy, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	taken := network(entryOrigin)
	taken[4] = busy.Addr().String()
	says("REMOTE_BIND_FAILED", taken, "did not start", busy.Addr().String(), "--listen <ip:port>")
	says("REMOTE_BINDING_INVALID", network("http://desk.example"), "--public-origin")
	says("REMOTE_BINDING_INVALID", network(entryOrigin, "--tls-key", "/key"), "--tls-key")

	w.run(true, network(entryOrigin)...)
	says("REMOTE_MEMBER_AMBIGUOUS", []string{"agents", "create", "Helper", "--json"}, "no owner", "--role owner")
	w.run(true, "members", "invite", "Pat", "--role", "owner", "--json")
	w.run(true, "members", "invite", "Kim", "--role", "owner", "--json")
	says("REMOTE_MEMBER_AMBIGUOUS", []string{"agents", "create", "Helper", "--json"}, "more than one owner", "--owner <member-id>")
}
