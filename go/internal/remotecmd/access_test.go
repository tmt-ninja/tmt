package remotecmd

import (
	"bytes"
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

type accessWorld struct {
	t         *testing.T
	ctx       context.Context
	exe, root string
}

func (w accessWorld) configure(c *exec.Cmd) {
	c.Dir = w.root
	c.Env = []string{"HOME=" + w.root, "TMT_EXECUTABLE=" + filepath.Join(w.root, "core"), "TMT_HOME=" + filepath.Join(w.root, "home"), "PATH=" + w.root, "NO_COLOR=1", "TMT_AGENT=1"}
}

func (w accessWorld) run(success bool, args ...string) string {
	w.t.Helper()
	c := exec.CommandContext(w.ctx, w.exe, args...)
	w.configure(c)
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	if err := clitest.Run(c); (err == nil) != success {
		w.t.Fatalf("%v: %v %s", args, err, out.String())
	}
	return strings.TrimSpace(out.String())
}

func (w accessWorld) refused(code string, args ...string) {
	w.t.Helper()
	if got := w.run(false, args...); !strings.Contains(got, code) {
		w.t.Fatalf("%v = %s; want %s", args, got, code)
	}
}

func TestExecutableRemoteOff(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	root, err := os.MkdirTemp("/tmp", "off-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	if err := os.WriteFile(filepath.Join(root, "core"), []byte(coreFixture), 0700); err != nil {
		t.Fatal(err)
	}
	w := accessWorld{t: t, ctx: ctx, exe: buildRemote(t, ctx), root: root}
	defer func() {
		c := exec.CommandContext(ctx, w.exe, "stop", "--json")
		w.configure(c)
		if err := clitest.Run(c); err != nil {
			t.Errorf("cleanup: %v", err)
		}
	}()
	state := filepath.Join(root, "state")
	serve := func() string {
		t.Helper()
		address := checkDocument(t, w.run(true, "serve", "--background", "--json")).text("address")
		origin, _, _ := strings.Cut(address, "/r/")
		return strings.TrimPrefix(origin, "http://")
	}
	closed := func(host string) bool {
		conn, err := net.DialTimeout("tcp4", host, time.Second)
		if err == nil {
			_ = conn.Close()
		}
		return err != nil
	}

	host := serve()
	if got := w.run(true, "off", "--json"); got != `{"access":"off","stopped":true}` || !closed(host) {
		t.Fatalf("off = %s", got)
	}
	for _, args := range [][]string{
		{"serve", "--json"}, {"serve", "--background", "--json"}, {"serve", "--port", "0", "--json"},
		{"serve", "--listen", "127.0.0.1:0", "--public-origin", "https://door.example", "--tls", "proxy", "--proxy-peers", "127.0.0.1/32", "--json"},
		{"open", "/remote/", "--open", "--json"}, {"pair", "--json"},
	} {
		w.refused(remotestore.AccessOff, args...)
	}
	if got := w.run(true, "off"); !strings.Contains(got, "tmt remote on") || !strings.Contains(got, "paired devices") {
		t.Fatalf("human off = %s", got)
	}
	if got := w.run(true, "status"); !strings.Contains(got, "turned off") {
		t.Fatalf("human status = %s", got)
	}
	if got := checkDocument(t, w.run(true, "status", "--json")); len(got) != 2 {
		t.Fatalf("stopped status = %v", got)
	}

	if got := w.run(false, "on"); !strings.Contains(got, "was not turned on") || !strings.Contains(got, "Run tmt remote on in a terminal") {
		t.Fatalf("on without a terminal = %s", got)
	}
	w.refused(remotestore.AccessOff, "serve", "--json")
	if err := remotestore.SetAccess(state, true); err != nil {
		t.Fatal(err)
	}

	// A door that never got a stop request ends by itself.
	host = serve()
	if err := remotestore.SetAccess(state, false); err != nil {
		t.Fatal(err)
	}
	turned := time.Now()
	for !closed(host) {
		if time.Since(turned) > 5*time.Second {
			t.Fatal("the door still listens 5 s after Remote was turned off")
		}
		time.Sleep(50 * time.Millisecond)
	}
	waiting, stop := context.WithTimeout(ctx, 5*time.Second-time.Since(turned))
	defer stop()
	if err := remotestore.ConfirmStop(waiting, state); err != nil {
		t.Fatalf("the door process did not end within 5 s: %v", err)
	}

	settings := filepath.Join(state, "remote", "settings.json")
	if err := os.WriteFile(settings, []byte(`{"enabled":`), 0600); err != nil {
		t.Fatal(err)
	}
	w.refused(remotestore.AccessDamaged, "serve", "--json")
	w.refused(remotestore.AccessDamaged, "settings", "open", "on", "--json")
	if got := checkDocument(t, w.run(true, "settings", "--json")).text("access"); got != "damaged" {
		t.Fatalf("damaged access = %q", got)
	}
}
