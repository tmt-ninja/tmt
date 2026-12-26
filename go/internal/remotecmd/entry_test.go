package remotecmd

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/door"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/session"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

const entryOrigin = "https://desk.example"

// entryTransport is the TLS terminator in front of one listener: it sends a
// request for the public origin to that listener in clear text.
// got, when set, takes what came back last: a status, or the error of no answer.
type entryTransport struct {
	listener, host, origin string
	got                    *exchange
}

type exchange struct {
	status int
	err    error
}

func (e entryTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	inner := r.Clone(r.Context())
	inner.URL.Scheme, inner.URL.Host, inner.Host = "http", e.listener, e.host
	if e.origin != "" {
		inner.Header.Set("Origin", e.origin)
	}
	res, err := http.DefaultTransport.RoundTrip(inner)
	if e.got != nil {
		*e.got = exchange{err: err}
		if err == nil {
			e.got.status = res.StatusCode
		}
	}
	return res, err
}

// One process has two entries. Neither accepts what belongs to the other, and
// the network entry reaches nothing but pairing and its own session.
func TestExecutableServesTwoSeparateEntries(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	root, err := os.MkdirTemp("", "two-")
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
	for _, path := range []string{"/", "/remote/", "/remote/pair", "/remote/settings", "/page/", "/colab/", "/p/abcd", "/read/abcd", "/sdk/mount",
		prefix + "/x/colab/", prefix + "/x/colab/page", prefix + "/x/-/diagnostics", prefix + "/x/-/members"} {
		if got := get(backend, public, path); got != 404 {
			t.Errorf("network entry %s = %d", path, got)
		}
	}

	// A paired browser reads the current window here to sign in again. The
	// answer has no mount, although Colab is mounted on this machine.
	r, err := http.NewRequestWithContext(ctx, "POST", "http://"+backend+"/sdk/mount", strings.NewReader(`{"path":"/page/"}`))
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
	var got exchange
	front := entryTransport{listener: backend, host: public, got: &got}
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
	answer := func(session, operation, input string) string {
		t.Helper()
		reply, err := device.signed(ctx, session, operation, jsontext.Value(input))
		if err != nil {
			t.Fatalf("%s got no signed answer: status %d, %v; %v", operation, got.status, got.err, err)
		}
		return string(reply.Payload)
	}
	ask := func(operation, input string) string {
		t.Helper()
		session, err := device.open(ctx)
		if err != nil {
			t.Fatalf("open: status %d, %v; %v", got.status, got.err, err)
		}
		return answer(session, operation, input)
	}
	// The other entry cleans up its own sessions in the same store meanwhile.
	kept, err := device.open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * session.MaintenanceInterval)
	if got := answer(kept, "network.status", `{}`); !strings.Contains(got, `"memberId"`) {
		t.Fatalf("a session of two seconds = %s", got)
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

	sessionRows := func(id string) (n int) {
		t.Helper()
		db, err := sql.Open("sqlite", filepath.Join(state, "remote", "remote.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM sessions WHERE session_id=?", id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := sessionRows(kept); n != 1 {
		t.Fatalf("a live session has %d rows", n)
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
	// The run before left no session, and its ID means nothing in the new window.
	if _, err := device.signed(ctx, kept, "network.status", jsontext.Value(`{}`)); err == nil || got.status != 404 {
		t.Fatalf("a session of the run before = %d, %v", got.status, err)
	}
	if n := sessionRows(kept); n != 0 {
		t.Fatalf("the run before left %d rows of a session", n)
	}
	if got := w.run(true, "restart"); !strings.Contains(got, "Its network entry is open again at "+entryOrigin) {
		t.Fatalf("restart = %s", got)
	}
	// A device that replaced its key has no use of the old one, also after one more restart.
	old, err := json.Marshal(file)
	if err != nil {
		t.Fatal(err)
	}
	var before deviceFile
	if err := json.Unmarshal(old, &before); err != nil {
		t.Fatal(err)
	}
	if err := login(ctx, old, save, "", "", log, log, front); err != nil {
		t.Fatal("rotate on the network entry:", err)
	}
	if got := checkDocument(t, w.run(true, "restart", "--json")); got.text("outcome") != "restarted" {
		t.Fatalf("restart after the rotation = %v", got)
	}
	device = file.Current
	device.transport, before.Current.transport = front, front
	if got := ask("network.status", `{}`); !strings.Contains(got, `"memberId"`) {
		t.Fatalf("network.status with the new key = %s", got)
	}
	// The new key found the window of this run. The old one is refused in that window.
	if device.Window == before.Current.Window || device.Client == before.Current.Client {
		t.Fatalf("the restart kept the window %s, or the rotation the device %s", device.Window, device.Client)
	}
	before.Current.Window = device.Window
	refused, err := before.Current.signed(ctx, "new", "session.open", map[string]string{"clientNonce": nonce()})
	if err != nil || refused.SessionID != "new" || !strings.Contains(string(refused.Payload), `"code":"REMOTE_DEVICE_REVOKED"`) {
		t.Fatalf("the replaced key in the new window = %s, status %d, %v", refused.Payload, got.status, err)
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
	if got := w.foregroundStart(); !strings.Contains(got, reopen) || strings.Contains(got, "Network entry ready") {
		t.Fatalf("a plain start in the foreground = %s", got)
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

	// A record that cannot be shown safely is none, and ends no start.
	change := func(query string, args ...any) {
		t.Helper()
		db, err := sql.Open("sqlite", filepath.Join(state, "remote", "remote.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	records := badRecords(t)
	_, records["a reminder that does not fit"] = wideEntry(t)
	for name, record := range records {
		change("INSERT INTO network_entry VALUES (1, ?) ON CONFLICT(singleton) DO UPDATE SET binding=excluded.binding", record)
		if got := w.run(true, "serve", "--background"); !strings.Contains(got, "Door ready") || strings.Contains(got, "network entry") {
			t.Fatalf("a start with a record of %s = %s", name, got)
		}
		w.run(true, "stop", "--json")
	}

	// A record that can be neither written nor read ends no start.
	change("DROP TABLE network_entry; CREATE VIEW network_entry AS SELECT 1 AS other")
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

// foregroundStart is all that serve --foreground prints. It writes the whole
// text before it looks for a stop, so its first line is enough to wait for.
func (w accessWorld) foregroundStart() string {
	w.t.Helper()
	c := exec.CommandContext(w.ctx, w.exe, "serve", "--foreground")
	w.configure(c)
	stdout, err := c.StdoutPipe()
	if err != nil {
		w.t.Fatal(err)
	}
	if err := clitest.Start(c); err != nil {
		w.t.Fatal(err)
	}
	out := bufio.NewReader(stdout)
	first, err := out.ReadString('\n')
	if err != nil {
		w.t.Fatalf("serve --foreground = %q: %v, %v", first, err, c.Wait())
	}
	w.run(true, "stop", "--json")
	rest, err := io.ReadAll(out)
	if err := errors.Join(err, c.Wait()); err != nil {
		w.t.Fatalf("serve --foreground: %v %s%s", err, first, rest)
	}
	return first + string(rest)
}

// badRecords are records of an entry in valid JSON that no serve would have written.
func badRecords(t *testing.T) map[string]string {
	t.Helper()
	records := map[string]string{}
	for name, change := range map[string]func(*door.NetworkBinding){
		"control characters in the origin": func(b *door.NetworkBinding) { b.PublicOrigin = "https://desk.tail.ts.net\x1b]0;x\a" },
		"a command in the origin":          func(b *door.NetworkBinding) { b.PublicOrigin = "https://desk.tail.ts.net; echo x" },
		"a port that is no number":         func(b *door.NetworkBinding) { b.PublicOrigin = "https://desk.tail.ts.net:$(x)" },
		"a listener that is no address":    func(b *door.NetworkBinding) { b.Listen = "127.0.0.1:port" },
		"control characters in the peers":  func(b *door.NetworkBinding) { b.ProxyPeers = "127.0.0.1/32\r" },
		"another way of TLS":               func(b *door.NetworkBinding) { b.TLS = "none" },
		"control characters in a path":     func(b *door.NetworkBinding) { b.TLS, b.ProxyPeers, b.Cert, b.Key = "direct", "", "/a\nb", "/k" },
		"a hidden character in a path":     func(b *door.NetworkBinding) { b.TLS, b.ProxyPeers, b.Cert, b.Key = "direct", "", "/a\u202eb", "/k" },
		"an option as a path":              func(b *door.NetworkBinding) { b.TLS, b.ProxyPeers, b.Cert, b.Key = "direct", "", "--x", "/k" },
		"too many peers":                   func(b *door.NetworkBinding) { b.ProxyPeers += strings.Repeat(",127.0.0.1/32", 400) },
	} {
		b := door.NetworkBinding{Listen: "127.0.0.1:18762", PublicOrigin: "https://desk.tail.ts.net:8443", TLS: "proxy", ProxyPeers: "127.0.0.1/32"}
		if raw, err := json.Marshal(b); err != nil || rememberedEntry(string(raw)) == nil {
			t.Fatalf("a good record counts as none: %s, %v", raw, err)
		}
		change(&b)
		raw, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		records[name] = string(raw)
	}
	return records
}

// wideEntry is an entry that can be kept, but whose reminder is too long for the
// readiness: these separators take three bytes in the record and six there.
func wideEntry(t *testing.T) (door.NetworkBinding, string) {
	t.Helper()
	b := door.NetworkBinding{Listen: "127.0.0.1:18762", PublicOrigin: "https://desk.tail.ts.net:8443", TLS: "direct", Cert: "/" + strings.Repeat("\u2028", 640), Key: "/k"}
	raw, err := json.Marshal(b)
	if err != nil || rememberedEntry(string(raw)) == nil {
		t.Fatalf("the wide entry counts as none (%d bytes): %v", len(raw), err)
	}
	return b, string(raw)
}

func TestTheReadinessLeavesOutAReminderThatDoesNotFit(t *testing.T) {
	ready := descriptor{Address: "http://127.0.0.1:65535/r/" + strings.Repeat("a", 32), Binding: "loopback-http", Machine: remoteprotocol.NewID(), Profile: "local-v1", Calls: 2, State: "ready", Window: remoteprotocol.NewID()}
	small := door.NetworkBinding{Listen: "127.0.0.1:18762", PublicOrigin: "https://desk.example", TLS: "proxy", ProxyPeers: "127.0.0.1/32"}
	if got := ready.withLastEntry(&small); got.LastEntry == nil || *got.LastEntry != small {
		t.Fatalf("a short reminder is missing: %+v", got)
	}
	wide, _ := wideEntry(t)
	if got := ready.withLastEntry(&wide); got != ready || !handshake.ReadyFits(got) {
		t.Fatalf("a reminder that does not fit = %+v", got)
	}
}

func TestANewEntryThatCannotBeKeptRemovesTheOldRecord(t *testing.T) {
	ctx := t.Context()
	store, err := remotestore.OpenServing(ctx, filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	b := door.NetworkBinding{Listen: "127.0.0.1:18762", PublicOrigin: "https://desk.example", TLS: "proxy", ProxyPeers: "127.0.0.1/32"}
	if err := rememberEntry(ctx, store, b); err != nil {
		t.Fatal(err)
	}
	if raw, err := store.RememberedEntry(ctx); err != nil || rememberedEntry(raw) == nil {
		t.Fatalf("the first entry was not kept: %q, %v", raw, err)
	}
	b.Listen, b.ProxyPeers = "127.0.0.1:18763", b.ProxyPeers+strings.Repeat(",127.0.0.1/32", 400)
	if err := b.Check(); err != nil {
		t.Fatal("serve would not take the second entry:", err)
	}
	if err := rememberEntry(ctx, store, b); err == nil {
		t.Fatal("a record that is too long was kept")
	}
	if raw, err := store.RememberedEntry(ctx); err != nil || raw != "" {
		t.Fatalf("the record of the entry before = %q, %v", raw, err)
	}
}

func TestARecordThatServeWouldNotTakeIsNone(t *testing.T) {
	for name, record := range badRecords(t) {
		if got := rememberedEntry(record); got != nil {
			t.Errorf("%s: %+v", name, *got)
		}
	}
}

// A restart that comes from another folder finds the certificate again, although
// the person gave its path from the folder where Remote was started.
func TestARestartFromAnotherFolderKeepsADirectCertificate(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	root, err := os.MkdirTemp("", "direct-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	if err := os.WriteFile(filepath.Join(root, "core"), []byte(coreFixture), 0700); err != nil {
		t.Fatal(err)
	}
	other := httptest.NewUnstartedServer(nil)
	other.StartTLS()
	cert, roots := other.TLS.Certificates[0], other.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	other.Close()
	key, err := x509.MarshalPKCS8PrivateKey(cert.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	for name, block := range map[string]*pem.Block{"cert.pem": {Type: "CERTIFICATE", Bytes: cert.Certificate[0]}, "key.pem": {Type: "PRIVATE KEY", Bytes: key}} {
		if err := os.WriteFile(filepath.Join(root, name), pem.EncodeToMemory(block), 0600); err != nil {
			t.Fatal(err)
		}
	}
	w := accessWorld{t: t, ctx: ctx, exe: buildRemote(t, ctx), root: root}
	defer func() {
		c := exec.CommandContext(context.WithoutCancel(ctx), w.exe, "stop", "--json")
		w.configure(c)
		if err := clitest.Run(c); err != nil {
			t.Errorf("cleanup: %v", err)
		}
	}()
	free, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	listen := free.Addr().String()
	if err := free.Close(); err != nil {
		t.Fatal(err)
	}
	answers := func() {
		t.Helper()
		transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp4", listen)
		}}
		defer transport.CloseIdleConnections()
		res, err := (&http.Client{Transport: transport, Timeout: 10 * time.Second}).Get("https://example.com/")
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusNotFound {
			t.Fatalf("the entry answers %d", res.StatusCode)
		}
	}
	w.run(true, "serve", "--background", "--listen", listen, "--public-origin", "https://example.com", "--tls", "direct", "--tls-cert", "cert.pem", "--tls-key", "key.pem")
	answers()
	c := exec.CommandContext(ctx, w.exe, "restart", "--json")
	w.configure(c)
	c.Dir = t.TempDir()
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	if err := clitest.Run(c); err != nil {
		t.Fatalf("restart: %v %s", err, out.String())
	}
	if got := checkDocument(t, strings.TrimSpace(out.String())); got.text("outcome") != "restarted" || got.text("networkOrigin") != "https://example.com" {
		t.Fatalf("restart = %v", got)
	}
	answers()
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
