package remotecmd

import (
	"context"
	"database/sql"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/door"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

const entryOrigin = "https://desk.example"

// entryTransport is the TLS terminator in front of one listener: it sends a
// request for the public origin to that listener in clear text.
type entryTransport struct{ listener, host, origin string }

func (e entryTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	inner := r.Clone(r.Context())
	inner.URL.Scheme, inner.URL.Host, inner.Host = "http", e.listener, e.host
	if e.origin != "" {
		inner.Header.Set("Origin", e.origin)
	}
	return http.DefaultTransport.RoundTrip(inner)
}

// One process has two entries. Neither accepts what belongs to the other, and
// the network entry reaches nothing but pairing and its own session.
func TestExecutableServesTwoSeparateEntries(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	root, err := os.MkdirTemp("/tmp", "two-")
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
	// A mounted Colab does not keep the network entry from starting, because
	// that entry has no route to it.
	state := filepath.Join(root, "state")
	if err := os.MkdirAll(filepath.Join(state, "colab"), 0700); err != nil {
		t.Fatal(err)
	}
	colab, err := net.Listen("unix", filepath.Join(state, "colab", "door.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer colab.Close()

	free, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	backend := free.Addr().String()
	if err := free.Close(); err != nil {
		t.Fatal(err)
	}
	ready := checkDocument(t, w.run(true, "serve", "--background", "--json", "--listen", backend, "--public-origin", entryOrigin, "--tls", "proxy", "--proxy-peers", "127.0.0.1/32"))
	local, prefix, _ := strings.Cut(ready.text("address"), "/r/")
	prefix = "/r/" + prefix
	if ready.text("binding") != "loopback-http" || ready.text("networkAddress") != entryOrigin+prefix {
		t.Fatalf("ready = %v", ready)
	}
	loopback := strings.TrimPrefix(local, "http://")
	status := checkDocument(t, w.run(true, "status", "--json"))
	if got := string(status["origins"]); status.text("origin") != local || got != `["`+local+`","`+entryOrigin+`"]` {
		t.Fatalf("status = %v", status)
	}
	// Colab reads this form strictly to find the loopback entry.
	if machine := checkDocument(t, w.run(true, "status", "--machine", "--json")); len(machine) != 4 || machine.text("origin") != local || machine.text("machineId") == "" {
		t.Fatalf("machine status = %v", machine)
	}

	get := func(listener, host, path string) int {
		t.Helper()
		r, err := http.NewRequestWithContext(ctx, "GET", "http://"+listener+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		r.Host = host
		res, err := http.DefaultTransport.RoundTrip(r)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	public := strings.TrimPrefix(entryOrigin, "https://")
	if a, b := get(loopback, loopback, "/remote/pair"), get(backend, public, prefix+"/join"); a != 200 || b != 200 {
		t.Fatalf("entries answer %d and %d", a, b)
	}
	if a, b := get(loopback, public, "/remote/pair"), get(backend, loopback, prefix+"/join"); a != 400 || b != 400 {
		t.Fatalf("the other entry's host = %d and %d", a, b)
	}
	if got := get(loopback, loopback, prefix+"/join"); got != 404 {
		t.Fatalf("network enrolment on loopback = %d", got)
	}
	for _, path := range []string{"/", "/remote/", "/remote/pair", "/remote/settings", "/colab/", "/p/abcd", "/read/abcd", "/sdk/mount",
		prefix + "/x/colab/", prefix + "/x/colab/page", prefix + "/x/-/diagnostics", prefix + "/x/-/members"} {
		if got := get(backend, public, path); got != 404 {
			t.Errorf("network entry %s = %d", path, got)
		}
	}

	// A paired browser reads the current window here to sign in again. The
	// answer has no mount, although Colab is mounted on this machine.
	r, err := http.NewRequestWithContext(ctx, "POST", "http://"+backend+"/sdk/mount", strings.NewReader(`{"path":"/colab/"}`))
	if err != nil {
		t.Fatal(err)
	}
	r.Host = public
	r.Header = http.Header{"Origin": {entryOrigin}, "Content-Type": {"application/json"}}
	res, err := http.DefaultTransport.RoundTrip(r)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("window lookup = %d, %v", res.StatusCode, err)
	}
	if found := checkDocument(t, string(raw)); found.text("address") != entryOrigin+prefix || string(found["extension"]) != "null" || string(found["mount"]) != "null" {
		t.Fatalf("window lookup = %s", raw)
	}

	invite := checkDocument(t, w.run(true, "members", "invite", "Pat", "--role", "owner", "--json"))
	helper := checkDocument(t, w.run(true, "agents", "create", "Helper", "--owner", invite.text("memberId"), "--json"))
	_, secret, _ := strings.Cut(helper.text("url"), "#")
	log, err := os.CreateTemp(root, "login")
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	var file deviceFile
	save := func(raw []byte) error { return json.Unmarshal(raw, &file) }
	front := entryTransport{listener: backend, host: public}
	if err := login(ctx, nil, save, entryOrigin+prefix, secret, log, log, front); err != nil || file.Current == nil {
		t.Fatal("pair on the network entry:", err)
	}
	device := file.Current
	for _, origin := range []string{"", local} {
		device.transport = entryTransport{listener: loopback, host: loopback, origin: origin}
		if _, err := device.open(ctx); err == nil {
			t.Fatalf("a network device opened a loopback session (origin %q)", origin)
		}
	}
	device.transport = front
	// Each request has a session of its own, so that a refusal is about the
	// operation and not about a sequence that was used before.
	ask := func(operation, input string) string {
		t.Helper()
		session, err := device.open(ctx)
		if err != nil {
			t.Fatal("open:", err)
		}
		reply, err := device.signed(ctx, session, operation, jsontext.Value(input))
		if err != nil {
			t.Fatalf("%s got no signed answer: %v", operation, err)
		}
		return string(reply.Payload)
	}
	if got := ask("network.status", `{}`); !strings.Contains(got, `"memberId"`) {
		t.Fatalf("network.status = %s", got)
	}
	calls, err := os.ReadFile(filepath.Join(root, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	const job = `"jobId":"11111111-1111-4111-8111-111111111111","revision":1`
	const add = `"mutation":{"kind":"job.add","candidate":{"message":"run it","schedule":{"kind":"every","zone":"UTC","seconds":60,"anchorMs":0}}}`
	for _, refused := range []struct{ operation, input string }{
		// No request from the network adds, changes or runs a job (#8762).
		{"orchestration.write", `{"phase":"preview",` + add + `}`},
		{"orchestration.write", `{"phase":"apply",` + add + `,"expectedConfigurationRevision":0,"previewAtMs":1,"previewDigest":"` + strings.Repeat("1", 64) + `","consent":true}`},
		{"orchestration.job.run", `{` + job + `,"slotMs":1}`},
		{"orchestration.job.hold", `{` + job + `,"pausedBy":"owner"}`},
		{"orchestration.read", `{"view":"jobs"}`},
		{"requests.dispatch", `{}`}, {"agents.list", `{}`}, {"remote.management.read", `{}`}, {"network.revoke", `{}`},
	} {
		if got := ask(refused.operation, refused.input); !strings.Contains(got, `"code":"REMOTE_SCOPE_DENIED"`) {
			t.Errorf("%s %s = %s", refused.operation, refused.input, got)
		}
	}
	if after, err := os.ReadFile(filepath.Join(root, "calls")); err != nil || string(after) != string(calls) {
		t.Errorf("a refused request reached Core: %s, %v", after[min(len(after), len(calls)):], err)
	}

	// A restart, as an upgrade makes it, keeps the entry of the run that it
	// replaces: the same port, and a paired device signs in again by itself.
	if got := checkDocument(t, w.run(true, "restart", "--json")); got.text("outcome") != "restarted" || got.text("networkOrigin") != entryOrigin {
		t.Fatalf("restart = %v", got)
	}
	if again := checkDocument(t, w.run(true, "status", "--json")); string(again["origins"]) != string(status["origins"]) {
		t.Fatalf("status after the restart = %v", again)
	}
	if got := ask("network.status", `{}`); !strings.Contains(got, `"memberId"`) {
		t.Fatalf("network.status after the restart = %s", got)
	}
	if got := w.run(true, "restart"); !strings.Contains(got, "Its network entry is open again at "+entryOrigin) {
		t.Fatalf("restart = %s", got)
	}
	w.run(true, "members", "remove-machine", device.Client, "--json")
	if _, err := device.open(ctx); err == nil {
		t.Fatal("a revoked device opened a session")
	}

	// After a stop nothing opens the entry by itself; a person gets the command.
	reopen := "tmt remote serve --background --listen " + backend + " --proxy-peers 127.0.0.1/32 --public-origin " + entryOrigin + " --tls proxy"
	if got := w.run(true, "stop"); !strings.Contains(got, reopen) {
		t.Fatalf("stop = %s", got)
	}
	if got := w.run(true, "serve", "--background"); !strings.Contains(got, reopen) || strings.Contains(got, "Network entry ready") {
		t.Fatalf("a plain start = %s", got)
	}
	if got := w.run(true, "restart", "--json"); strings.Contains(got, "networkOrigin") {
		t.Fatalf("restart without an entry = %s", got)
	}
	if got := string(checkDocument(t, w.run(true, "status", "--json"))["origins"]); got != "" {
		t.Fatalf("a start or a restart opened the entry again: %s", got)
	}
	if conn, err := net.DialTimeout("tcp4", backend, time.Second); err == nil {
		conn.Close()
		t.Fatal("the port of the entry is open")
	}
	// Turned off, a person is told once more and not at every later start.
	if got := w.run(true, "off", "--json"); strings.Contains(got, backend) {
		t.Fatalf("off --json = %s", got)
	}
	if got := w.run(true, "off"); !strings.Contains(got, reopen) {
		t.Fatalf("off = %s", got)
	}
	if got := w.run(true, "off"); strings.Contains(got, "network entry") {
		t.Fatalf("off again = %s", got)
	}
	if err := remotestore.SetAccess(state, true); err != nil {
		t.Fatal(err)
	}
	if got := w.run(true, "serve", "--background"); strings.Contains(got, "network entry") {
		t.Fatalf("a start after off = %s", got)
	}
	w.run(true, "stop", "--json")

	// A record that can be neither written nor read ends no start.
	db, err := sql.Open("sqlite", filepath.Join(state, "remote", "remote.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "DROP TABLE network_entry; CREATE VIEW network_entry AS SELECT 1 AS other"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if got := w.run(true, "serve", "--background", "--listen", backend, "--public-origin", entryOrigin, "--tls", "proxy", "--proxy-peers", "127.0.0.1/32"); !strings.Contains(got, "Network entry ready at "+entryOrigin) {
		t.Fatalf("a start that cannot write the record = %s", got)
	}
	w.run(true, "stop", "--json")
	w.run(true, "serve", "--background")
	w.run(true, "off")
	for _, host := range []string{loopback, backend} {
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			conn, err := net.DialTimeout("tcp4", host, time.Second)
			if err != nil {
				break
			}
			conn.Close()
			if time.Now().After(deadline) {
				t.Fatalf("%s still listens after the stop", host)
			}
		}
	}
	if err := remotestore.ConfirmStop(ctx, state); err != nil {
		t.Fatal(err)
	}
}

func TestOnlyAnEntryBehindAProxyCarriesColab(t *testing.T) {
	for _, tc := range []struct {
		built bool
		tls   string
		want  bool
	}{{true, "proxy", true}, {true, "direct", false}, {false, "proxy", false}, {false, "direct", false}} {
		if got := carriesColab(tc.built, door.NetworkBinding{TLS: tc.tls}); got != tc.want {
			t.Errorf("built %t, --tls %s: carries Colab = %t", tc.built, tc.tls, got)
		}
	}
}
