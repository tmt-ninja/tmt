package control

import (
	"bufio"
	"context"
	"encoding/json/v2"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func reply(t *testing.T, line string) (Client, <-chan map[string]any) {
	t.Helper()
	dir := root(t)
	path := filepath.Join(dir, "control.sock")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	check(t, err)
	check(t, os.Chmod(path, 0600))
	got := make(chan map[string]any, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(2 * time.Second))
		b, err := bufio.NewReader(c).ReadBytes('\n')
		var v map[string]any
		if err != nil || json.Unmarshal(b, &v) != nil {
			t.Error("invalid request")
			return
		}
		got <- v
		if line != "" {
			_, _ = c.Write([]byte(line + "\n"))
		}
	}()
	t.Cleanup(func() { l.Close(); <-done })
	return Client{Directory: dir}, got
}

const fields = `"running":true,"origin":"http://127.0.0.1:12345","path":"/r/k7qxm4tz2pbwn6rh"`

func TestDiscoveryRejectsMalformedPeers(t *testing.T) {
	for name, line := range map[string]string{
		"missing": "", "not status": "{}", "truncated": "{", "duplicate": `{` + fields + `,"running":true}`,
		"extra":     `{` + fields + `,"machineId":"00000000-0000-4000-8000-000000000001"}`,
		"zero port": `{"running":true,"origin":"http://127.0.0.1:0","path":"/r/k7qxm4tz2pbwn6rh"}`,
		"host":      `{"running":true,"origin":"http://localhost:12345","path":"/r/k7qxm4tz2pbwn6rh"}`,
		"prefix":    `{"running":true,"origin":"http://127.0.0.1:12345","path":"/r/foo"}`,
		"stopped":   `{"running":false,"lastPort":null}`, "error shape": `{"error":{"code":"REMOTE_IO","message":"x","extra":1}}`,
		"sharing state": `{` + fields + `,"sharing":"none"}`, "sharing shape": `{` + fields + `,"sharing":{}}`,
		"error code": `{"error":{"code":"BAD","message":"x"}}`} {
		t.Run(name, func(t *testing.T) {
			c, _ := reply(t, line)
			_, err := c.Status(t.Context(), Ordinary)
			code(t, err, "REMOTE_IO")
		})
	}
	for _, id := range []string{"", "00000000-0000-0000-0000-000000000000", "00000000-0000-1000-8000-000000000001", "00000000-0000-4000-8000-00000000000A"} {
		t.Run("machine "+id, func(t *testing.T) {
			c, _ := reply(t, `{`+fields+`,"machineId":"`+id+`"}`)
			_, err := c.Status(t.Context(), Machine)
			code(t, err, "REMOTE_IO")
		})
	}
	for name, items := range map[string]string{"null": "null", "wrong shape": "{}", "missing reason": `[{"extension":"colab","state":"unavailable"}]`, "bad reason": `[{"extension":"colab","state":"unavailable","reason":"unknown"}]`, "duplicate": `[{"extension":"colab","state":"ready"},{"extension":"colab","state":"starting"}]`, "reserved": `[{"extension":"remote","state":"ready"}]`, "extra": `[{"extension":"colab","state":"ready","reason":null}]`, "unknown": `[{"extension":"colab","state":"offline"}]`} {
		t.Run("objects "+name, func(t *testing.T) {
			c, _ := reply(t, `{`+fields+`,"objectChannels":`+items+`}`)
			_, err := c.Status(t.Context(), Objects)
			code(t, err, "REMOTE_IO")
		})
	}
}

func TestStatusTellsOfTheSharingLine(t *testing.T) {
	for _, state := range []string{"trying", "connected", "refused"} {
		line := `{` + fields + `,"sharing":"` + state + `"}`
		c, _ := reply(t, line)
		if got, err := c.Status(t.Context(), Ordinary); err != nil || string(got["sharing"]) != `"`+state+`"` {
			t.Errorf("%s: %v %v", state, got, err)
		}
		c, _ = reply(t, line)
		_, err := c.Status(t.Context(), Machine)
		code(t, err, "REMOTE_IO")
	}
}

func TestAbsentOwnerAndConnectedErrorStayDistinct(t *testing.T) {
	c := Client{Directory: filepath.Join(root(t), "remote")}
	if got, err := c.Status(t.Context(), Ordinary); err != nil || got != nil {
		t.Fatal(got, err)
	}
	if _, err := os.Stat(c.Directory); !os.IsNotExist(err) {
		t.Fatal("created state")
	}
	for _, kind := range []string{"REMOTE_CONTROL_UNSUPPORTED", "REMOTE_INPUT_INVALID", "REMOTE_NOT_RUNNING"} {
		for _, projection := range []Projection{Ordinary, Machine, Objects} {
			peer, _ := reply(t, `{"error":{"code":"`+kind+`","message":"Unknown control operation."}}`)
			_, err := peer.Status(t.Context(), projection)
			want := kind
			if projection == Ordinary && kind != "REMOTE_NOT_RUNNING" {
				want = "REMOTE_SERVE_OUTDATED"
			}
			code(t, err, want)
		}
	}
}
func TestMutationAndStopNeverRetryAnUncertainAnswer(t *testing.T) {
	for _, kind := range []string{"members.mutate", "members.machine.mutate", "stop", "restart-stop", "restart-snapshot"} {
		t.Run(kind, func(t *testing.T) {
			answer := `{"stopping":true,"extra":true}`
			if kind == "members.mutate" || kind == "members.machine.mutate" {
				answer = ""
			}
			c, requests := reply(t, answer)
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			var err error
			switch kind {
			case "stop":
				_, err = c.Stop(ctx)
			case "restart-stop":
				_, err = c.RestartStop(ctx, "old")
			case "restart-snapshot":
				_, err = c.RestartSnapshot(ctx)
			default:
				_, err = c.Members(ctx, kind, map[string]any{})
			}
			want := "REMOTE_IO"
			if kind == "members.mutate" || kind == "members.machine.mutate" {
				want = "REMOTE_MEMBER_UNCONFIRMED"
			}
			code(t, err, want)
			if req := <-requests; req["op"] != kind || ctx.Err() != nil {
				t.Fatal(req, ctx.Err())
			}
		})
	}
}

func TestRestartRejectsMalformedSnapshotsAndLostReplies(t *testing.T) {
	const valid = `{"background":true,"windowId":"00000000-0000-4000-8000-000000000001","origin":"http://127.0.0.1:12345","path":"/r/k7qxm4tz2pbwn6rh","registrations":[]}`
	for _, bad := range []struct{ old, new string }{
		{"127.0.0.1", "localhost"}, {":12345", ":01234"}, {"k7qxm4tz2pbwn6rh", "short"}, {"00000000-0000-4000-8000-000000000001", "wrong"}, {"[]", "null"}, {"true", "null"}, {"[]", `[],"extra":1`},
	} {
		t.Run(bad.old+bad.new, func(t *testing.T) {
			c, _ := reply(t, strings.Replace(valid, bad.old, bad.new, 1))
			_, err := c.RestartSnapshot(t.Context())
			code(t, err, "REMOTE_IO")
		})
	}
	c, _ := reply(t, "")
	_, err := c.RestartStop(t.Context(), "original")
	code(t, err, "REMOTE_IO")
	absent := Client{Directory: root(t)}
	if snap, err := absent.RestartSnapshot(t.Context()); snap != nil || err != nil {
		t.Fatal(snap, err)
	}
	_, err = absent.RestartStop(t.Context(), "original")
	code(t, err, "REMOTE_IO")
	legacy, _ := reply(t, `{"error":{"code":"REMOTE_INPUT_INVALID","message":"Unknown control operation."}}`)
	_, err = legacy.RestartSnapshot(t.Context())
	code(t, err, "REMOTE_SERVE_OUTDATED")
}
func TestPrivateLineBoundaryAndPipelinedRefusal(t *testing.T) {
	f := fresh(t)
	f.start()
	const request = `{"op":"status"}`
	if got := f.call(strings.Repeat(" ", 24*1024-len(request)) + request); got["running"] != true {
		t.Fatal(got)
	}
	c := f.connect()
	send(t, c, "{\"op\":\"pair\"}\n{\"op\":\"refuse\"}")
	r := bufio.NewReader(c)
	if receive(t, r)["event"] != "offer" || receive(t, r)["reason"] != "refused" {
		t.Fatal("lost buffered answer")
	}
}

func TestInteractivePairRejectsOldOfferBeforeDisclosure(t *testing.T) {
	for _, marker := range []string{"", `,"ownerPolicyVersion":1`, `,"ownerPolicyVersion":"2"`} {
		peer, got := reply(t, `{"event":"offer","link":"private-old-owner-link"`+marker+`}`)
		s, err := peer.Begin(t.Context(), "pair", "")
		check(t, err)
		d, err := s.Next()
		s.Close()
		code(t, err, "REMOTE_SERVE_OUTDATED")
		if d != nil || strings.Contains(err.Error(), "private-old-owner-link") || (<-got)["op"] != "pair" {
			t.Fatal("offer leaked before policy check")
		}
	}
}

func TestPairEndWinsOverAnIncompleteOwnerAnswer(t *testing.T) {
	peer, _ := reply(t, "{\"event\":\"candidate\"}\n{\"event\":\"ended\",\"reason\":\"expired\"}")
	s, err := peer.Begin(t.Context(), "pair", "")
	check(t, err)
	defer s.Close()
	event, err := s.Next()
	check(t, err)
	if document(event).text("event") != "candidate" {
		t.Fatal(event)
	}
	r, w, err := os.Pipe()
	check(t, err)
	defer r.Close()
	defer w.Close()
	_, err = w.WriteString("con")
	check(t, err)
	if _, answered, err := s.AnswerLine(r); err != nil || answered {
		t.Fatal("waited for owner beyond expiry", err)
	}
	end, err := s.Next()
	check(t, err)
	if document(end).text("reason") != "expired" {
		t.Fatal(end)
	}
}
