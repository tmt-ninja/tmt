package control

import (
	"bufio"
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/objecthub"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/operations"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/pairing"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/session"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

func TestMain(m *testing.M) { os.Exit(clitest.RunGuarded(m, false)) }

const origin = "http://127.0.0.1:4567"

type fixture struct {
	t               *testing.T
	dir             string
	store           *remotestore.Store
	cfg             Config
	server          *Server
	client          Client
	window, machine string
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func code(t *testing.T, err error, want string) {
	t.Helper()
	var e *remoteprotocol.Error
	if !errors.As(err, &e) || e.Code != want {
		t.Fatalf("got %v, want %s", err, want)
	}
}
func root(t *testing.T) string {
	p, err := os.MkdirTemp("/tmp", "rc-")
	check(t, err)
	t.Cleanup(func() {
		if err := os.RemoveAll(p); err != nil {
			t.Error(err)
		}
	})
	return p
}
func fresh(t *testing.T) *fixture {
	data := root(t)
	s, err := remotestore.OpenServing(t.Context(), data)
	check(t, err)
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	m, err := s.Machine(t.Context())
	check(t, err)
	w := remoteprotocol.NewID()
	live := session.New(session.Config{Store: s, MachineID: m.ID, WindowID: w, DoorOrigin: origin, Idle: session.Idle})
	devices := operations.NewDevices(live, nil)
	f := &fixture{t: t, dir: filepath.Join(data, "remote"), store: s, window: w, machine: m.ID}
	f.client = Client{Directory: f.dir}
	f.cfg = Config{Origin: origin, Prefix: m.RoutePrefix, Pairing: pairing.New(m.ID, w, [32]byte{}, origin, s), Devices: devices,
		Approval: operations.NewApproval(live, operations.New(nil, nil, 65536, devices)), Sessions: live, Stop: &atomic.Bool{},
		Restart: &RestartView{Background: true, Registrations: []map[string]any{}}, Objects: observation{}, ValidTarget: func(v string) bool { return v == "/colab" }}
	return f
}

type observation struct {
	busy bool
	err  error
}

func (observation) Snapshot() []objecthub.Status {
	return []objecthub.Status{{Extension: "colab", State: "ready"}}
}
func (o observation) WhileIdle(ctx context.Context, run func()) (bool, error) {
	if o.busy || o.err != nil {
		return false, o.err
	}
	run()
	return true, nil
}
func (f *fixture) start() {
	f.t.Helper()
	s, err := Bind(f.store, f.cfg)
	check(f.t, err)
	f.server = s
	done := make(chan error, 1)
	go func() { done <- s.Serve(func(run func()) { go run() }) }()
	f.t.Cleanup(func() {
		if err := s.Close(); err != nil {
			f.t.Error(err)
		}
		select {
		case err := <-done:
			if err != nil {
				f.t.Error(err)
			}
		case <-time.After(3 * time.Second):
			f.t.Error("accept loop leaked")
		}
	})
}
func (f *fixture) connect() net.Conn {
	f.t.Helper()
	c, err := f.client.Connect(f.t.Context())
	check(f.t, err)
	f.t.Cleanup(func() { c.Close() })
	check(f.t, c.SetDeadline(time.Now().Add(4*time.Second)))
	return c
}
func send(t *testing.T, c net.Conn, s string) {
	t.Helper()
	_, err := io.WriteString(c, s+"\n")
	check(t, err)
}
func receive(t *testing.T, r *bufio.Reader) map[string]any {
	t.Helper()
	b, err := r.ReadBytes('\n')
	check(t, err)
	var v map[string]any
	check(t, json.Unmarshal(b, &v))
	return v
}
func (f *fixture) call(s string) map[string]any {
	f.t.Helper()
	c := f.connect()
	defer c.Close()
	send(f.t, c, s)
	return receive(f.t, bufio.NewReader(c))
}
func (f *fixture) refuse(s, want string) {
	f.t.Helper()
	v := f.call(s)
	e, _ := v["error"].(map[string]any)
	if len(v) != 1 || len(e) != 2 || e["code"] != want || e["message"] == nil {
		f.t.Fatalf("%s: got %v want %s", s, v, want)
	}
}

func TestPrivateEndpointRefusesSubstitution(t *testing.T) {
	for _, kind := range []string{"regular", "symlink", "public socket", "public directory", "closed lease"} {
		t.Run(kind, func(t *testing.T) {
			f := fresh(t)
			p := filepath.Join(f.dir, "control.sock")
			switch kind {
			case "regular":
				check(t, os.WriteFile(p, []byte("untouched"), 0600))
			case "symlink":
				check(t, os.Symlink("remote.db", p))
			case "public socket":
				l, err := net.Listen("unix", p)
				check(t, err)
				defer l.Close()
				check(t, os.Chmod(p, 0660))
			case "public directory":
				check(t, os.Chmod(f.dir, 0755))
			case "closed lease":
				check(t, f.store.Close())
				if _, err := Bind(f.store, f.cfg); err == nil {
					t.Fatal("bound without lease")
				}
				return
			}
			if _, err := f.client.Connect(t.Context()); err == nil {
				t.Fatal("unsafe connect")
			} else {
				code(t, err, "REMOTE_STATE_UNSAFE")
			}
			if kind == "public socket" {
				return
			}
			_, err := Bind(f.store, f.cfg)
			code(t, err, "REMOTE_STATE_UNSAFE")
			if kind == "regular" || kind == "symlink" {
				if _, err := os.Lstat(p); err != nil {
					t.Fatal("removed foreign entry")
				}
			}
		})
	}
}
func TestInvalidFramesCloseWithoutDispatch(t *testing.T) {
	f := fresh(t)
	f.start()
	const stop = `{"op":"stop"}`
	for name, frame := range map[string]string{
		"duplicate": `{"op":"status","op":"stop"}` + "\n",
		// Keep the write side open. The first excess byte must end the
		// request without waiting for a delimiter. Sending a suffix here
		// leaves unread bytes and Linux reports ECONNRESET instead of EOF.
		"oversize": strings.Repeat(" ", 24*1024+1-len(stop)) + stop,
		"syntax":   "{\n",
		"utf8":     "\"\xff\"\n",
		"trailing": stop + "{}\n",
	} {
		t.Run(name, func(t *testing.T) {
			c := f.connect()
			n, err := io.WriteString(c, frame)
			check(t, err)
			if n != len(frame) {
				t.Fatal("short fixture write", n)
			}
			var one [1]byte
			n, err = c.Read(one[:])
			if n != 0 || err != io.EOF || f.cfg.Stop.Load() {
				t.Fatal(n, err)
			}
		})
	}
}

func TestOversizeDelimitedStopCannotBeDecoded(t *testing.T) {
	frame := strings.Repeat(" ", 24*1024) + `{"op":"stop"}` + "\n"
	for _, size := range []int{LineBytes + 1, len(frame)} {
		r := bufio.NewReaderSize(strings.NewReader(frame), size)
		if request, err := readLine(r); err == nil || request != nil {
			t.Fatalf("accepted oversized stop with buffer %d", size)
		}
	}
}

func TestControlRefusesUnknownAndInexactRequests(t *testing.T) {
	f := fresh(t)
	f.start()
	for _, row := range []struct{ name, line string }{
		{"unknown", `{"op":"devices.list"}`}, {"summary", `{"op":"members.summary"}`}, {"stop extra", `{"op":"stop","force":true}`},
		{"mixed", `{"op":"status","objects":true,"machine":true}`}, {"status false", `{"op":"status","machine":false}`},
		{"snapshot extra", `{"op":"restart-snapshot","windowId":"x"}`}, {"member extra", `{"op":"members.read","input":{},"extra":1}`},
	} {
		t.Run(row.name, func(t *testing.T) { f.refuse(row.line, "REMOTE_CONTROL_UNSUPPORTED") })
	}
	for _, row := range []struct{ name, line string }{
		{"zero diagnostics", `{"op":"diagnostics","sinceMs":0}`}, {"far diagnostics", `{"op":"diagnostics","sinceMs":86400001}`}, {"extra diagnostics", `{"op":"diagnostics","sinceMs":1,"x":1}`},
		{"unsafe target", `{"op":"auto-pair","target":"https://example.com"}`}, {"extra target", `{"op":"auto-pair","target":"/colab","extra":1}`}, {"cancel id", `{"op":"auto-cancel","offerId":null}`},
		{"approve id", `{"op":"approve"}`}, {"cancel hold", `{"op":"cancel","operationId":3}`},
		{"page size", `{"op":"members.list","limit":0,"cursor":null}`}, {"bad cursor", `{"op":"members.machines","limit":1,"memberId":"foo","cursor":1}`},
		{"unknown view", `{"op":"members.read","input":{"view":"status"}}`},
		{"extra view", `{"op":"members.read","input":{"view":"designation","x":1}}`},
		{"missing target", `{"op":"members.mutate","input":{"action":"revoke"}}`},
		{"missing enabled", `{"op":"members.mutate","input":{"action":"sending","target":{"memberId":"x","remoteId":"x","memberRevision":1}}}`},
		{"machine typo", `{"op":"members.machine.mutate","input":{"action":"revoke"}}`},
		{"undeclared target", `{"op":"members.machine.mutate","input":{"action":"undesignate","target":null}}`},
	} {
		t.Run(row.name, func(t *testing.T) { f.refuse(row.line, "REMOTE_INPUT_INVALID") })
	}
	if f.cfg.Stop.Load() || f.cfg.Pairing.Descriptor("") != nil {
		t.Fatal("refusal changed state")
	}
}

func TestRestartAdmissionFailsClosed(t *testing.T) {
	for _, kind := range []string{"missing view", "foreground", "window", "extra", "stopping", "no approval", "active offer", "object busy", "object error", "poisoned observation", "spent deadline"} {
		t.Run(kind, func(t *testing.T) {
			f := fresh(t)
			id := f.window
			extra := ""
			want := "REMOTE_IO"
			switch kind {
			case "missing view":
				f.cfg.Restart = nil
				want = "REMOTE_SERVE_OUTDATED"
			case "foreground":
				f.cfg.Restart.Background = false
			case "window":
				id = remoteprotocol.NewID()
			case "extra":
				extra = `,"x":true`
			case "stopping":
				f.cfg.Stop.Store(true)
			case "no approval":
				f.cfg.Approval = nil
			case "active offer":
				_, err := f.cfg.Pairing.Open(nil)
				check(t, err)
				want = ""
			case "object busy":
				f.cfg.Objects = observation{busy: true}
				want = ""
			case "object error":
				f.cfg.Objects = observation{err: errors.New("unreadable")}
				want = "REMOTE_OBJECTS_UNAVAILABLE"
			case "poisoned observation":
				f.start()
				check(t, f.store.Close())
				f.refuse(`{"op":"restart-stop","windowId":"`+id+`"}`, "REMOTE_STATE_UNAVAILABLE")
				if f.cfg.Stop.Load() {
					t.Fatal("admitted unreadable store")
				}
				return
			case "spent deadline":
				ok, err := f.cfg.Pairing.WhileIdle(time.Now(), func() (bool, error) { t.Fatal("renewed budget"); return true, nil })
				check(t, err)
				if ok {
					t.Fatal("spent")
				}
				return
			}
			f.start()
			line := `{"op":"restart-stop","windowId":"` + id + `"` + extra + `}`
			if want != "" {
				f.refuse(line, want)
			} else if got := f.call(line); len(got) != 1 || got["stopping"] != false {
				t.Fatal(got)
			}
			if f.cfg.Stop.Load() != (kind == "stopping") {
				t.Fatal("changed owner")
			}
			if kind == "active offer" && f.cfg.Pairing.Descriptor("") == nil {
				t.Fatal("lost offer")
			}
		})
	}
}
func TestManualOfferRefusesWrongOwnerAnswers(t *testing.T) {
	for name, answer := range map[string]string{"decline": `{"op":"refuse"}`, "unknown policy": `{"op":"confirm","policy":{"x":true}}`, "null policy": `{"op":"confirm","policy":null}`, "extra": `{"op":"confirm","force":true}`, "bad talk": `{"op":"confirm","policy":{"talk":null}}`} {
		t.Run(name, func(t *testing.T) {
			f := fresh(t)
			f.start()
			c := f.connect()
			r := bufio.NewReader(c)
			send(t, c, `{"op":"pair"}`)
			offer := receive(t, r)
			f.refuse(`{"op":"auto-pair","target":"/colab"}`, "REMOTE_PAIRING_BUSY")
			id := offer["descriptor"].(map[string]any)["offerId"].(string)
			f.call(`{"op":"auto-cancel","offerId":"` + id + `"}`)
			if f.cfg.Pairing.Descriptor("") == nil {
				t.Fatal("auto-cancel ended manual offer")
			}
			send(t, c, answer)
			if e := receive(t, r); e["event"] != "ended" || e["reason"] != "refused" {
				t.Fatal(e)
			}
		})
	}
}
