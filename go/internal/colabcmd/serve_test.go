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

func TestTheHubSwitch(t *testing.T) {
	for _, row := range []struct {
		env, args string
		hub, ok   bool
	}{{"", "", false, true}, {"", "--hub", true, true}, {"1", "--foreground", true, true}, {"0", "", false, false}, {"true", "", false, false}, {"", "--hub --hub", false, false}} {
		t.Setenv("TMT_COLAB_HUB", row.env)
		o, err := parseServe(strings.Fields(row.args))
		if (err == nil) != row.ok || err == nil && o.hub != row.hub {
			t.Errorf("%+v: hub %v, %v", row, o.hub, err)
		}
	}
}

// A released build says no before it changes anything: a space with the mark
// of a hub could not be opened by an earlier version.
func TestAReleasedServeRefusesToBecomeAHub(t *testing.T) {
	if networkColab {
		t.Skip("this build may serve a hub")
	}
	root := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	c := &command{root: root, exe: exe}
	if err := c.serve(t.Context(), serveOptions{hub: true}, nil); err == nil || !strings.Contains(err.Error(), "cannot serve a hub yet") {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
}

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

// A command that needs a running Colab starts it, once, and then does its work.
func TestCommandStartsColabItself(t *testing.T) {
	c, run := testLocalCommand(t)
	run("page", "create", "--title", "Files", "--no-open")
	starts := 0
	c.start = func(serveOptions) (object, error) {
		starts++
		serveLocalCommand(t, c)
		return object{}, nil
	}
	for range 2 {
		if got := run("attachment", "pending"); len(got["slots"].([]any)) != 0 {
			t.Fatal(got)
		}
	}
	if starts != 1 {
		t.Fatalf("Colab was started %d times", starts)
	}
}

func TestCommandSaysWhyColabDidNotStart(t *testing.T) {
	c, run := testLocalCommand(t)
	run("page", "create", "--title", "Files", "--no-open")
	args := []string{"attachment", "pending"}
	for _, tc := range []struct {
		start    error
		code, in string
	}{
		{extserve.NewStartupError("COLAB_START_FAILED", "No room for the log."), "COLAB_START_FAILED", "No room for the log."},
		// Something serves, but not at this socket: the second try is the last.
		{extserve.NewStartupError("COLAB_ALREADY_SERVING", "x"), "COLAB_UNAVAILABLE", "tmt colab serve"},
	} {
		c.start = func(serveOptions) (object, error) { return nil, tc.start }
		err := c.local(t.Context(), args)
		if err == nil {
			t.Fatal("answered without a serve")
		}
		if code, text := c.refusal(args, err); code != tc.code || !strings.Contains(text, tc.in) || strings.Contains(text, "no such file") {
			t.Error(code, text)
		}
	}
}
