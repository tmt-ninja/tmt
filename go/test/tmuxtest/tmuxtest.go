// Package tmuxtest starts a private tmux server for one test. It is the only
// way Go tests reach tmux (the repository's host tmux safety rule): TMUX and TMUX_PANE are
// removed, the socket lives in t.TempDir(), it is asserted not to be the host
// default before any server command, and only this server is ever killed.
// Owner: tmt-go-lead.
package tmuxtest

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/test/providerblock"
)

// hostTmpDir is TMUX_TMPDIR as the test process started, read at package
// initialization (before any TestMain moves the default namespace), so the
// host-default assertion keeps naming the real host socket.
var hostTmpDir = os.Getenv("TMUX_TMPDIR")

// Server is one private tmux server.
type Server struct {
	Socket string
	t      *testing.T
}

// HostDefaultSocket is the socket a bare tmux would reach for this user.
func HostDefaultSocket() string {
	dir := hostTmpDir
	if dir == "" {
		dir = "/tmp"
	}
	return filepath.Join(dir, "tmux-"+strconv.Itoa(os.Getuid()), "default")
}

func sameFile(a, b string) bool {
	ra, errA := filepath.EvalSymlinks(filepath.Dir(a))
	rb, errB := filepath.EvalSymlinks(filepath.Dir(b))
	if errA != nil || errB != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	return filepath.Join(ra, filepath.Base(a)) == filepath.Join(rb, filepath.Base(b))
}

// Start creates a detached session "t" on a private socket; Cleanup kills it.
func Start(t *testing.T) *Server {
	t.Helper()
	return start(t, false)
}

// StartDefault owns a server at the default socket of a new private
// namespace. Test clients reach it without -S by setting TMUX_TMPDIR to
// the socket's grandparent and removing both caller variables.
func StartDefault(t *testing.T) *Server {
	t.Helper()
	return start(t, true)
}

func start(t *testing.T, privateDefault bool) *Server {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	dir, err := os.MkdirTemp("", "tmtgo-tmux-") // short path: socket paths are length-limited
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "s")
	if privateDefault {
		parent := filepath.Join(dir, "tmux-"+strconv.Itoa(os.Getuid()))
		if err := os.Mkdir(parent, 0700); err != nil {
			t.Fatal(err)
		}
		socket = filepath.Join(parent, "default")
	}
	s := &Server{Socket: socket, t: t}
	if sameFile(s.Socket, HostDefaultSocket()) || sameFile(s.Socket, "/private/tmp/tmux-"+strconv.Itoa(os.Getuid())+"/default") {
		t.Fatalf("refusing host default socket %s", s.Socket)
	}
	// Panes run a non-login /bin/sh. tmux's default login zsh runs macOS
	// path_helper, which puts system and Homebrew directories ahead of the
	// test's PATH, so a PATH lookup could reach a real provider binary.
	config := filepath.Join(dir, "tmux.conf")
	if err := os.WriteFile(config, []byte(paneShellConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	// The server's global PATH is the system tool path with the provider
	// blocker, never the host PATH (~/.local/bin holds real provider CLIs).
	safe := mustGuard(SystemPath)
	s.Run("-f", config, "new-session", "-d", "-s", "t", "-x", "120", "-y", "40", "-e", "PATH="+safe)
	s.Run("set-environment", "-g", "PATH", safe)
	s.watchOwner(os.Getpid())
	t.Cleanup(func() {
		cmd, err := s.cmd("kill-server")
		if err != nil {
			t.Error(err)
			return
		}
		_, _ = cmd.CombinedOutput()
	})
	return s
}

// Existing addresses a private server that another test process started,
// for example a re-executed child. It never starts or owns the server.
func Existing(t *testing.T, socket string) *Server {
	t.Helper()
	if sameFile(socket, HostDefaultSocket()) || sameFile(socket, "/private/tmp/tmux-"+strconv.Itoa(os.Getuid())+"/default") {
		t.Fatalf("refusing host default socket %s", socket)
	}
	return &Server{Socket: socket, t: t}
}

// Alive reports whether the private server still answers.
func (s *Server) Alive() bool {
	s.t.Helper()
	cmd, err := s.cmd("list-sessions")
	if err != nil {
		s.t.Fatal(err)
	}
	return cmd.Run() == nil
}

// watchOwner ties the server's lifetime to the test process. t.Cleanup never
// runs when the test binary is killed (a go test -timeout, a SIGKILL), and the
// detached server would outlive it as an orphan. A background job inside the
// server ends its own server, by its exact private socket, once the owner
// process is gone.
func (s *Server) watchOwner(pid int) {
	s.t.Helper()
	tmux, err := exec.LookPath("tmux")
	if err != nil {
		s.t.Fatal(err)
	}
	if tmux, err = filepath.Abs(tmux); err != nil {
		s.t.Fatal(err)
	}
	script := "while /bin/kill -0 " + strconv.Itoa(pid) + " 2>/dev/null; do /bin/sleep 1; done; exec " +
		shellQuote(tmux) + " -S " + shellQuote(s.Socket) + " kill-server"
	s.Run("run-shell", "-b", script)
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'"'"'`) + "'"
}

// Namespace is the empty private TMUX_TMPDIR shared by this test process. A
// TestMain may export it so in-process code sees the same default namespace
// as the children started with Env.
func Namespace() (string, error) {
	guard, err := privateGuard()
	return guard.root, err
}

// Env is the environment for any child that must reach this server only.
//
// TMUX_TMPDIR is replaced with one empty private directory per test process,
// so a child that reads tmux's default socket (caller discovery without a
// selector, as native does) finds no server rather than the host's.
//
// A private server's panes inherit this environment, so it also drops the
// agent seat's own identity and provider variables (TMT_*, CLAUDE*, CODEX_*,
// PI_*, provider API keys) while they still hold the value this test process
// inherited from the host. A value a test set itself (a private TMT_HOME, a
// fake CODEX_HOME, an explicit empty value) is kept. A pane must never see
// the seat's launch observation or claim its PID.
func Env() []string {
	env := GuardEnv()
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "TMUX=") || strings.HasPrefix(kv, "TMUX_PANE=") ||
			strings.HasPrefix(kv, "TMUX_TMPDIR=") || strings.HasPrefix(kv, invoke.TmuxGuardEnv+"=") ||
			inheritedSeatVariable(kv) {
			continue
		}
		if path, ok := strings.CutPrefix(kv, "PATH="); ok {
			kv = "PATH=" + mustGuard(path)
		}
		env = append(env, kv)
	}
	return env
}

// mustGuard puts the provider blocker ahead of every non-private PATH entry.
func mustGuard(path string) string {
	guarded, err := providerblock.Guard(path)
	if err != nil {
		panic(fmt.Sprintf("tmuxtest: provider blocker: %v", err))
	}
	return guarded
}

// keptTMTVariables are the TMT_ test controls a private server's children
// still need; every other TMT_ variable belongs to the host agent seat.
var keptTMTVariables = map[string]bool{"TMT_GO_PARITY_NATIVE": true}

// hostSeat holds the seat variables exactly as the host handed them to this
// test process, captured before any test can change them.
var hostSeat = func() map[string]string {
	seat := map[string]string{}
	for _, kv := range os.Environ() {
		if name, value, _ := strings.Cut(kv, "="); seatVariable(name) {
			seat[name] = value
		}
	}
	return seat
}()

func inheritedSeatVariable(kv string) bool {
	name, value, _ := strings.Cut(kv, "=")
	inherited, ok := hostSeat[name]
	return ok && inherited == value
}

func seatVariable(name string) bool {
	if strings.HasPrefix(name, "TMT_") {
		return !keptTMTVariables[name]
	}
	for _, prefix := range []string{"CLAUDE", "CODEX_", "PI_", "ANTHROPIC_", "OPENAI_", "GEMINI_"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

func (s *Server) cmd(args ...string) (*exec.Cmd, error) {
	args = append([]string{"-S", s.Socket}, args...)
	env := Env()
	if err := CheckCommand(args, env); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	s.t.Cleanup(cancel)
	c := exec.CommandContext(ctx, "tmux", args...)
	c.Env = withPanePath(env, args)
	return c, nil
}

// SystemPath is the operating-system and tmux tool path a private server
// starts with (the same directories as clitest.ToolPath).
const SystemPath = "/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"

// paneShellConfig is the private server's only configuration.
const paneShellConfig = "set -g default-shell /bin/sh\nset -g default-command \"exec /bin/sh\"\n"

// withPanePath makes an -e PATH=... argument effective. tmux gives a new pane
// the PATH of the client process that asked for it and ignores -e PATH, so
// the client runs with the PATH the pane must see.
func withPanePath(env, args []string) []string {
	path, ok := "", false
	for i := 0; i+1 < len(args); i++ {
		if value, found := strings.CutPrefix(args[i+1], "PATH="); args[i] == "-e" && found {
			path, ok = "PATH="+mustGuard(value), true
		}
	}
	if !ok {
		return env
	}
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if !strings.HasPrefix(kv, "PATH=") {
			out = append(out, kv)
		}
	}
	return append(out, path)
}

// Run runs one tmux command on this server and fails the test on error.
func (s *Server) Run(args ...string) string {
	s.t.Helper()
	cmd, err := s.cmd(args...)
	if err != nil {
		s.t.Fatal(err)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		s.t.Fatalf("tmux %v: %v: %s", args, err, out)
	}
	return string(out)
}
