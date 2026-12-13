package remotecmd

import (
	"context"
	"encoding/json/v2"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/extserve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/control"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// Exercise the real worker's private stdin, including the point of no return.
func TestPrivateWorkerHandoff(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	exe := filepath.Join(t.TempDir(), "tmt-remote")
	if b, err := clitest.FixtureBuild(ctx, "-o", exe, "../../cmd/tmt-remote").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, b)
	}
	for _, mode := range []string{"duplicate", "unsafe-diagnostic", "cancel", "lost-ack"} {
		t.Run(mode, func(t *testing.T) {
			root, err := os.MkdirTemp("/tmp", "worker-")
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(root)
			core := filepath.Join(root, "core")
			if err := os.WriteFile(core, []byte(coreFixture), 0700); err != nil {
				t.Fatal(err)
			}
			state := filepath.Join(root, "state")
			dir := filepath.Join(state, "remote")
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			record := filepath.Join(dir, "serve-error.json")
			if mode == "duplicate" {
				store, err := remotestore.OpenServing(ctx, state)
				if err != nil {
					t.Fatal(err)
				}
				defer store.Close()
				if err := os.WriteFile(record, []byte("keep"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "unsafe-diagnostic" {
				if err := os.Symlink(core, record); err != nil {
					t.Fatal(err)
				}
			}
			address := &net.UnixAddr{Name: filepath.Join(root, "startup"), Net: "unix"}
			l, err := net.ListenUnix("unix", address)
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			parent, err := net.DialUnix("unix", nil, address)
			if err != nil {
				t.Fatal(err)
			}
			defer parent.Close()
			worker, err := l.AcceptUnix()
			if err != nil {
				t.Fatal(err)
			}
			file, err := worker.File()
			worker.Close()
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			cmd := exec.CommandContext(ctx, exe, "serve", "--foreground", "--worker")
			cmd.Stdin = file
			cmd.Dir = root
			cmd.Env = []string{"HOME=" + root, "TMT_EXECUTABLE=" + core, "TMT_HOME=" + filepath.Join(root, "home"), "PATH=/usr/bin:/bin"}
			if err := clitest.Start(cmd); err != nil {
				t.Fatal(err)
			}
			file.Close()
			defer func() {
				if cmd.ProcessState == nil {
					parent.Close()
					_ = cmd.Process.Kill()
					_ = cmd.Wait()
				}
			}()
			deadline := time.Now().Add(control.ServeStartup)
			frame := func() (byte, []byte) {
				t.Helper()
				tag, b, err := extserve.ReadFrame(parent, deadline, &atomic.Bool{}, handshake.Timing.RecordBytes)
				if err != nil {
					t.Fatal(err)
				}
				return tag, b
			}
			failure := func(code string) {
				t.Helper()
				tag, b := frame()
				var v struct {
					Code      string `json:"code"`
					Confirmed bool   `json:"cleanupConfirmed"`
				}
				if tag != extserve.Failed || json.Unmarshal(b, &v) != nil || v.Code != code || !v.Confirmed {
					t.Fatalf("failure %d %s", tag, b)
				}
				if err := cmd.Wait(); err == nil || cmd.ProcessState.ExitCode() != 1 {
					t.Fatalf("worker exit %v", err)
				}
			}
			switch mode {
			case "duplicate":
				failure("REMOTE_ALREADY_SERVING")
				if b, err := os.ReadFile(record); err != nil || string(b) != "keep" {
					t.Fatal("duplicate cleared record")
				}
				return
			case "unsafe-diagnostic":
				failure("REMOTE_STATE_UNSAFE")
				if b, err := os.ReadFile(core); err != nil || string(b) != coreFixture {
					t.Fatal("diagnostic escaped")
				}
				return
			}
			tag, b := frame()
			var ready descriptor
			if tag != extserve.Ready || json.Unmarshal(b, &ready) != nil || ready.State != "ready" {
				t.Fatalf("ready %d %s", tag, b)
			}
			key := filepath.Join(dir, "machine.key")
			before, err := os.ReadFile(key)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "cancel" {
				if _, err := parent.Write([]byte{extserve.Cancel}); err != nil {
					t.Fatal(err)
				}
				failure("REMOTE_STARTUP_CANCELLED")
			} else {
				if err := parent.CloseRead(); err != nil {
					t.Fatal(err)
				}
				if _, err := parent.Write([]byte{extserve.Accept}); err != nil {
					t.Fatal(err)
				}
				if err := parent.CloseWrite(); err != nil {
					t.Fatal(err)
				}
				origin, _, _ := strings.Cut(ready.Address, "/r/")
				response, err := getHome(origin)
				if err != nil || !strings.Contains(response, "<!doctype html>") {
					t.Fatalf("lost accepted door: %v", err)
				}
				client := control.Client{Directory: dir}
				if stopped, err := client.Stop(ctx); err != nil || !stopped {
					t.Fatalf("stop: %v %v", stopped, err)
				}
				if err := cmd.Wait(); err != nil {
					t.Fatal(err)
				}
			}
			if after, err := os.ReadFile(key); err != nil || string(before) != string(after) {
				t.Fatal("key changed")
			}
			if _, err := os.Lstat(filepath.Join(dir, "control.sock")); !os.IsNotExist(err) {
				t.Fatal("control remains")
			}
			if _, ok, err := remotestore.StoppedPort(ctx, state); err != nil || !ok {
				t.Fatalf("lease/port: %v", err)
			}
		})
	}
}

func getHome(origin string) (string, error) {
	host := strings.TrimPrefix(origin, "http://")
	conn, err := net.DialTimeout("tcp4", host, 2*time.Second)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return "", err
	}
	if _, err := io.WriteString(conn, "GET / HTTP/1.1\r\nHost: "+host+"\r\n\r\n"); err != nil {
		return "", err
	}
	b, err := io.ReadAll(conn)
	return string(b), err
}
