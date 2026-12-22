package colabcmd

import (
	"bytes"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/extserve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

func holdServeLock(t *testing.T, root string) *os.File {
	t.Helper()
	lock, err := colabstore.AcquireServeLock(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lock.Close() })
	return lock
}

// Stop has actually reached the replacement gap before the test publishes a socket or
// releases the lock. A premature not-running result must never pass as a successful stop.
func stopInGap(t *testing.T, c *command) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- c.stopServe(t.Context()) }()
	synctest.Wait()
	select {
	case err := <-done:
		t.Fatalf("stop returned with the serve lock still held: %v, %s", err, c.out)
	default:
	}
	return done
}

func TestStopDuringReplacement(t *testing.T) {
	for _, tc := range []struct {
		name, wantError              string
		refused, loseReply, keepLock bool
	}{
		{name: "missing"},
		{name: "refused", refused: true},
		{name: "lost reply", loseReply: true, wantError: "COLAB_UNAVAILABLE"},
		{name: "held after acknowledgement", keepLock: true, wantError: "COLAB_OUTCOME_UNKNOWN"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := testLocalCommand(t)
			lock := holdServeLock(t, c.root)
			socket := filepath.Join(c.root, "colab", "door.sock")
			if tc.refused {
				stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
				if err != nil {
					t.Fatal(err)
				}
				stale.SetUnlinkOnClose(false)
				if err := stale.Close(); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(socket, 0600); err != nil {
					t.Fatal(err)
				}
			}
			// Keep the real HTTP server outside the test clock. Only publish its name
			// after the client has observed the missing or refused listener.
			next := socket + ".next"
			listener, err := net.Listen("unix", next)
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			if err := os.Chmod(next, 0600); err != nil {
				t.Fatal(err)
			}
			var calls atomic.Int32
			server := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.URL.Path != serve.StopPath || calls.Add(1) != 1 {
					t.Error("unexpected stop request", r.Method, r.URL.Path)
				}
				if tc.loseReply {
					w.Header().Set("Content-Length", "100")
					w.WriteHeader(200)
					return
				}
				if !tc.keepLock {
					if err := lock.Close(); err != nil {
						t.Error(err)
					}
				}
				_, _ = w.Write([]byte(`{"stopping":true,"door":"started"}`))
			})}
			exited := make(chan error, 1)
			go func() { exited <- server.Serve(listener) }()
			defer func() {
				if err := server.Close(); err != nil {
					t.Error(err)
				}
				if err := <-exited; !errors.Is(err, http.ErrServerClosed) {
					t.Error(err)
				}
			}()
			synctest.Test(t, func(t *testing.T) {
				done := stopInGap(t, c)
				if err := os.Rename(next, socket); err != nil {
					t.Fatal(err)
				}
				err := <-done
				out := c.out.(*bytes.Buffer).String()
				if tc.wantError != "" {
					if err == nil || err.Error() != tc.wantError || out != "" {
						t.Fatal(err, out)
					}
				} else if err != nil || strings.TrimSpace(out) != `{"door":"started","state":"stopped"}` {
					t.Fatal(err, out)
				}
				if calls.Load() != 1 {
					t.Fatalf("got %d stop requests", calls.Load())
				}
			})
		})
	}
}

func TestStopReplacementDeadline(t *testing.T) {
	c, _ := testLocalCommand(t)
	holdServeLock(t, c.root)
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		err := <-stopInGap(t, c)
		if !errors.Is(err, serve.ErrNotServing) || !strings.Contains(err.Error(), "replacement") || time.Since(start) != 5*time.Second || c.out.(*bytes.Buffer).Len() != 0 {
			t.Fatal(err, time.Since(start), c.out)
		}
	})
}

func TestStopReleasedBeforeListener(t *testing.T) {
	for _, tc := range []struct {
		name, record string
		unknown      bool
	}{
		{"missing", "", false},
		{"cleared", "", false},
		{"cleanup failure", `{"version":1,"phase":"cleanup","code":"COLAB_OUTCOME_UNKNOWN","message":"private detail"}`, true},
		{"unreadable", "{", true},
		{"oversized", strings.Repeat(" ", 16384) + `{"phase":"serve"}`, true},
		{"serve failure", `{"version":1,"phase":"serve","code":"COLAB_SERVE_FAILED","message":"failed"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := testLocalCommand(t)
			lock := holdServeLock(t, c.root)
			synctest.Test(t, func(t *testing.T) {
				done := stopInGap(t, c)
				if tc.name != "missing" {
					if err := os.WriteFile(filepath.Join(c.root, "colab", "serve-error.json"), []byte(tc.record), 0600); err != nil {
						t.Fatal(err)
					}
				}
				if err := lock.Close(); err != nil {
					t.Fatal(err)
				}
				err := <-done
				out := c.out.(*bytes.Buffer).String()
				if tc.unknown {
					var failure *extserve.StartupError
					if !errors.As(err, &failure) || failure.Code != "COLAB_OUTCOME_UNKNOWN" || out != "" {
						t.Fatal(err, out)
					}
					if !strings.Contains(failure.Message, "tmt remote status --json") || strings.Contains(failure.Message, "private detail") {
						t.Fatal(err, out)
					}
				} else if err != nil || strings.TrimSpace(out) != `{"door":null,"state":"stopped"}` {
					t.Fatal(err, out)
				}
			})
		})
	}
}

func TestStopWithoutServe(t *testing.T) {
	c, _ := testLocalCommand(t)
	if err := c.stopServe(t.Context()); err != nil || strings.TrimSpace(c.out.(*bytes.Buffer).String()) != `{"door":null,"state":"not-running"}` {
		t.Fatal(err, c.out)
	}
	if _, err := os.Stat(filepath.Join(c.root, "colab")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("stop created state", err)
	}
}

// A serve from before the status route cannot name its release, but is still
// told apart from one of this release.
func TestOlderServeNamesBothReleases(t *testing.T) {
	const commands = " is installed. Run tmt colab stop, then tmt colab serve --background."
	for _, tc := range []struct {
		name, body, want string
		status           int
	}{
		{"before the route", `{"code":"NOT FOUND"}`, "Colab is already serving with an older release; release " + Version + commands, 404},
		{"another release", `{"running":"0.1.0-alpha.1"}`, "Colab is already serving with 0.1.0-alpha.1; release " + Version + commands, 200},
		{"this release", `{"running":"` + Version + `"}`, "", 200},
		{"draining", `{"code":"UNAVAILABLE"}`, "", 503},
		{"unreadable", `{`, "", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := testLocalCommand(t)
			holdServeLock(t, c.root)
			listener, err := net.Listen("unix", filepath.Join(c.root, "colab", "door.sock"))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(listener.Addr().String(), 0600); err != nil {
				t.Fatal(err)
			}
			server := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.URL.Path != serve.ReleaseStatusPath {
					t.Error("unexpected request", r.Method, r.URL.Path)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})}
			exited := make(chan error, 1)
			go func() { exited <- server.Serve(listener) }()
			defer func() {
				_ = server.Close()
				<-exited
			}()
			if got := c.olderServe(t.Context()); got != tc.want {
				t.Fatalf("%q, want %q", got, tc.want)
			}
		})
	}
}
