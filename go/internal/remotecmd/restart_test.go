package remotecmd

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/v2"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/control"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/mount"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// A scripted owner controls the exact point at which the reply is lost.
// Keep the remembered port occupied so a replacement can never bind it.
func TestRestartNeverRetriesStopOrChoosesAnotherPort(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	exe, err := clitest.CachedBuild(ctx, "../../cmd/tmt-remote")
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"legacy", "lost", "busy-port"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			deadline, _ := ctx.Deadline()
			root, err := os.MkdirTemp("/tmp", "restart-")
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(root)
			core := filepath.Join(root, "core")
			if err := os.WriteFile(core, []byte(coreFixture), 0700); err != nil {
				t.Fatal(err)
			}
			occupied, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer occupied.Close()
			port := uint16(occupied.Addr().(*net.TCPAddr).Port)
			state := filepath.Join(root, "state")
			var path string
			err = remotestore.WithDoor(ctx, state, nil, func(store *remotestore.Store, _ remotestore.MachineKey, _ *os.File) error {
				machine, err := store.Machine(ctx)
				if err != nil {
					return err
				}
				path = machine.RoutePrefix
				return store.RememberPort(ctx, port)
			})
			if err != nil {
				t.Fatal(err)
			}
			socket := filepath.Join(state, "remote", control.Socket)
			listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			if err := listener.SetDeadline(deadline); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(socket, 0600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(ctx, exe, "restart", "--json", "--no-open")
			cmd.Dir = root
			cmd.Env = []string{"HOME=" + root, "TMT_EXECUTABLE=" + core, "TMT_HOME=" + filepath.Join(root, "home"), "PATH=/usr/bin:/bin", "NO_COLOR=1"}
			var out, diagnostic bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &diagnostic
			if err := clitest.Start(cmd); err != nil {
				t.Fatal(err)
			}
			waited := false
			defer func() {
				if !waited {
					cancel()
					_ = cmd.Wait()
				}
			}()
			origin, window := "http://"+occupied.Addr().String(), remoteprotocol.NewID()
			exchange := func(op string, reply any) {
				t.Helper()
				conn, err := listener.AcceptUnix()
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close()
				if err := conn.SetDeadline(deadline); err != nil {
					t.Fatal(err)
				}
				line, err := bufio.NewReader(conn).ReadString('\n')
				if err != nil {
					t.Fatal(err)
				}
				request := checkDocument(t, line)
				if request.text("op") != op || op == "restart-stop" && request.text("windowId") != window {
					t.Fatal("unexpected operation or owner", request)
				}
				if mode == "busy-port" && op == "restart-stop" {
					if err := listener.Close(); err != nil {
						t.Fatal(err)
					}
				}
				if reply != nil {
					raw, err := json.Marshal(reply)
					if err != nil {
						t.Fatal(err)
					}
					if _, err := fmt.Fprintln(conn, string(raw)); err != nil {
						t.Fatal(err)
					}
				}
			}
			outcome, reason := "unconfirmed", "unknown"
			if mode == "legacy" {
				exchange("restart-snapshot", map[string]any{"error": map[string]string{"code": "REMOTE_INPUT_INVALID", "message": "Unknown control operation."}})
				outcome, reason = "deferred", "legacy"
			} else {
				exchange("restart-snapshot", map[string]any{"background": true, "windowId": window, "origin": origin, "path": path, "registrations": mount.Registrations()})
				if mode == "lost" {
					exchange("restart-stop", nil)
					exchange("status", map[string]any{"running": true, "origin": origin, "path": path})
				} else {
					// Unlink before sending the acknowledgment to model release before the
					// replacement launcher checks for a possible successor.

					exchange("restart-stop", map[string]bool{"stopping": true})
					reason = "startup"
				}
			}
			err = cmd.Wait()
			waited = true
			if err != nil || diagnostic.Len() != 0 {
				t.Fatal(err, diagnostic.String())
			}
			got := checkDocument(t, out.String())
			if got.text("outcome") != outcome || got.text("reason") != reason {
				t.Fatal(out.String())
			}
			if calls, err := os.ReadFile(filepath.Join(root, "calls")); err != nil || mode != "busy-port" && strings.Count(string(calls), "storage.root") != 1 {
				t.Fatal("unexpected startup or retry", err)
			}
			if p, ok, err := remotestore.StoppedPort(ctx, state); err != nil || !ok || p != port {
				t.Fatal("endpoint changed", err)
			}
		})
	}
}
