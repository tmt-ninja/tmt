package operations_test

import (
	"bufio"
	"encoding/json/v2"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/control"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/operations"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/pairing"
)

func TestOwnerControlDefersRestartAndSettlesHoldOnce(t *testing.T) {
	for _, action := range []string{"confirm", "cancel", "refuse", "duplicate-confirm", "extra", "shutdown"} {
		t.Run(action, func(t *testing.T) {
			root, err := os.MkdirTemp("/tmp", "held-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.RemoveAll(root); err != nil {
					t.Error(err)
				}
			})
			h := operations.NewControlHold(t, root)
			stop := new(atomic.Bool)
			const origin = "http://127.0.0.1:12345"
			server, err := control.Bind(h.Store, control.Config{Origin: origin, Prefix: "/r/k7qxm4tz2pbwn6rh", Stop: stop, Approval: h.Approval, Sessions: h.Sessions, Devices: operations.NewDevices(h.Sessions, nil), Pairing: pairing.New(h.Machine, h.Window, [32]byte{}, origin, h.Store), Restart: &control.RestartView{Background: true}})
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- server.Serve(func(work func()) { go work() }) }()
			t.Cleanup(func() {
				if err := server.Close(); err != nil {
					t.Error(err)
				}
				if err := <-done; err != nil {
					t.Error(err)
				}
			})
			client := control.Client{Directory: filepath.Join(root, "remote")}
			busy := func() {
				t.Helper()
				if yes, err := client.RestartStop(t.Context(), h.Window); err != nil || yes || stop.Load() || h.Phase() != "held" || h.Sends() != 0 {
					t.Fatal("restart changed held work", yes, err)
				}
			}
			busy()
			open := func(op string) (net.Conn, *bufio.Reader) {
				c, err := client.Connect(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { c.Close() })
				c.SetDeadline(time.Now().Add(4 * time.Second))
				if _, err := fmt.Fprintf(c, "{\"op\":%q,\"operationId\":%q}\n", op, h.ID); err != nil {
					t.Fatal(err)
				}
				return c, bufio.NewReader(c)
			}
			next := func(r *bufio.Reader) map[string]any {
				t.Helper()
				b, err := r.ReadBytes('\n')
				var m map[string]any
				if err != nil || json.Unmarshal(b, &m) != nil {
					t.Fatal(string(b), err)
				}
				return m
			}
			op := "approve"
			if action == "cancel" {
				op = action
			}
			c, r := open(op)
			if action != "cancel" {
				v := next(r)
				if v["event"] != "held" || v["clientId"] != h.ClientID || v["recipientId"] != h.Recipient || v["message"] != "[remote: Test device]\nfrozen" {
					t.Fatal(v)
				}
				busy()
				var answer string
				switch action {
				case "shutdown":
					if err := server.Close(); err != nil {
						t.Fatal(err)
					}
				case "duplicate-confirm":
					answer = `{"op":"refuse","op":"confirm"}`
				case "extra":
					answer = `{"op":"confirm","x":true}`
				default:
					answer = fmt.Sprintf(`{"op":%q}`, action)
				}
				if answer != "" {
					if _, err := fmt.Fprintln(c, answer); err != nil {
						t.Fatal(err)
					}
				}
			}
			v := next(r)
			if action != "cancel" && v["event"] != "ended" {
				t.Fatal(v)
			}
			if action == "confirm" {
				id, _ := v["requestId"].(string)
				if v["state"] != "accepted" || v["operationId"] != h.ID || !strings.HasPrefix(id, "req_") || h.Sends() != 1 {
					t.Fatal(v)
				}
				_, retry := open("approve")
				if next(retry)["error"] == nil || h.Sends() != 1 {
					t.Fatal("replayed")
				}
			} else if v["state"] != "cancelled" || h.Phase() != "cancelled" || h.Sends() != 0 {
				t.Fatal(v, h.Phase(), h.Sends())
			}
		})
	}
}
