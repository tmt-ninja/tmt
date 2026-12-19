package operations

import (
	"context"
	"database/sql"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	session_ "github.com/tmt-ninja/tmt/go/internal/adapters/remote/session"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

// Native tests/admission/observation_fence.rs: Core observations must not
// own the session currency fence or a store transaction while blocked.

type during uint8

const (
	duringCurrency during = iota
	duringRevoke
	duringClose
)

var fencedReads = []string{"agents.list", "identities.status", "check", "requests.show", "result"}

// observationBarrier makes the fake Core's observations wait on a private
// socket. sun_path is short, so it lives in its own short temp directory.
func observationBarrier(t *testing.T, core *coreFixture) net.Listener {
	t.Helper()
	dir, err := os.MkdirTemp("", "obs")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "s")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	core.write("observation", path)
	return listener
}

// entered waits for Core to reach the barrier and returns its release.
func entered(t *testing.T, listener net.Listener, operation string) func() {
	t.Helper()
	listener.(*net.UnixListener).SetDeadline(time.Now().Add(5 * time.Second))
	conn, err := listener.Accept()
	if err != nil {
		t.Fatalf("Core observation did not reach its barrier: %s: %v", operation, err)
	}
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	marker := make([]byte, 1)
	if _, err := io.ReadFull(conn, marker); err != nil || marker[0] != 'r' {
		conn.Close()
		t.Fatalf("barrier marker %q: %v", marker, err)
	}
	released := false
	release := func() {
		if !released {
			released = true
			defer conn.Close()
			// The post-read authority check can mask a failed Core call.
			// Require proof that Core was still waiting for our release.
			conn.SetDeadline(time.Now().Add(5 * time.Second))
			if _, err := conn.Write([]byte("x")); err != nil {
				t.Errorf("%s: release Core observation: %v", operation, err)
				return
			}
			if n, err := io.ReadFull(conn, marker); err != nil || marker[0] != 'a' {
				t.Errorf("%s: Core did not acknowledge release: %q (%v)", operation, marker[:n], err)
			}
		}
	}
	// Release on failure so Core is reaped before the private root goes.
	t.Cleanup(release)
	return release
}

func (d *ownerDoor) opened() (string, session_.OwnerBinding) {
	d.t.Helper()
	id := remoteprotocol.NewID()
	nonce := []byte(`{"clientNonce":"` + id[:8] + id[9:13] + id[14:18] + id[19:23] + id[24:] + `"}`)
	wire := d.wire("new", 0, "session.open", nonce)
	opened, ok := d.sessions.Open(d.t.Context(), d.requestOrigin(), encode(d.t, wire))
	if !ok || opened.Cookie == "" {
		d.t.Fatal("session.open refused")
	}
	session := d.verifyReply(d.reply(opened.Response), wire)["sessionId"].(string)
	cookie, _, _ := strings.Cut(opened.Cookie, ";")
	admitted, ok := d.sessions.Context(d.t.Context(), &cookie)
	if !ok {
		d.t.Fatal("cookie context refused")
	}
	return session, session_.OwnerBinding{Session: admitted.Session, DeviceID: admitted.Context.DeviceID, GrantRevision: admitted.Context.GrantRevision}
}

func overlap(t *testing.T, operation string, change during) {
	door := newOwnerDoor(t, doorOptions{kind: "browser"})
	core := newCoreFixture(t)
	core.write("agents", `{"identities":[]}`)
	operations := core.operations()
	session, binding := door.opened()
	if live, err := door.sessions.Current(t.Context(), binding); !live || err != nil {
		t.Fatal("not current after open")
	}
	id := remoteprotocol.NewID()
	request := "req_" + id
	var payload any
	switch operation {
	case "agents.list":
		payload = object_()
	case "identities.status":
		payload = object_("version", 1, "operation", operation, "input", object_("identityIds", []string{id}))
	case "check":
		payload = object_("agentId", id, "lines", 1)
	case "requests.show":
		payload = object_("version", 1, "operation", operation, "input", object_("requestId", request))
	case "result":
		payload = object_("requestId", request)
	}
	wire := door.wire(session, 1, operation, mustJSON(payload))
	listener := observationBarrier(t, core)
	transport := session_.NewMessageService(door.sessions, 65536, operations)
	type outcome struct {
		reply []byte
		err   error
	}
	reading := make(chan outcome, 1)
	go func() {
		reply, err := transport.Append(context.Background(), door.requestOrigin(), encode(t, wire))
		reading <- outcome{reply, err}
	}()
	release := entered(t, listener, operation)
	verified := func() map[string]any {
		result := <-reading
		if result.err != nil {
			t.Fatalf("%s: %v", operation, result.err)
		}
		return door.verifyReply(door.reply(result.reply), wire)
	}
	if change == duringCurrency {
		current, err := door.sessions.Current(t.Context(), binding)
		release()
		reply := verified()
		if err != nil || !current || has(reply, "error") {
			t.Fatalf("%s: owner session must stay current while Core observation is held (%v): %v", operation, current, reply)
		}
	} else {
		// Only the observation needs a goroutine. Finish the change on
		// this side of the barrier before allowing Core to answer.
		var err error
		if change == duringClose {
			door.sessions.EndDevice(t.Context(), door.grant.ClientID)
		} else {
			// An independent connection detects a retained observation transaction.
			var revoker *sql.DB
			revoker, err = sql.Open("sqlite", "file:"+filepath.Join(door.root, "remote", "remote.db")+"?_txlock=immediate&_pragma=busy_timeout(5000)")
			if err == nil {
				err = independentRevoke(t.Context(), revoker, door.grant.ClientID)
				revoker.Close()
			}
		}
		release()
		reply := verified()
		live, unknown := door.sessions.Current(t.Context(), binding)
		if err != nil || path(reply, "error", "code") != "REMOTE_CLOSED" || has(reply, "identities") || live || unknown != nil {
			t.Fatalf("%s: change %v, reply %v; Core payload must not escape after authority loss", operation, err, reply)
		}
	}
	if calls := len(core.calls()); calls != 1 {
		t.Fatalf("%s: %d Core calls; only the admitted observation", operation, calls)
	}
}

func TestObjectCurrencySucceedsWhileCoreObservationsAreHeld(t *testing.T) {
	for _, operation := range fencedReads {
		overlap(t, operation, duringCurrency)
	}
}

func TestGrantRevokedDuringCoreObservationRefusesItsResult(t *testing.T) {
	for _, operation := range fencedReads {
		overlap(t, operation, duringRevoke)
	}
}

func TestSessionClosedDuringCoreObservationRefusesItsResult(t *testing.T) {
	for _, operation := range fencedReads {
		overlap(t, operation, duringClose)
	}
}
