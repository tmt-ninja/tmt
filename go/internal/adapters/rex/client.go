package rex

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const maxOutput = 4 * 1024 * 1024

//go:embed script.lua
var script string

// Rex's own locators and settings are left out: the call names its server, and
// an inherited client, session or block must not redirect it.
var passedEnv = [...]string{
	"PATH", "HOME", "USER", "LOGNAME", "LANG", "LC_ALL", "LC_CTYPE", "TMPDIR",
	"TERM", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_RUNTIME_DIR",
}

// The Rex app puts its command on PATH only inside its own terminals. A tmt
// that runs elsewhere, such as the clock, needs the app's fixed location.
const macCommand = "Library/Application Support/com.superlogical.rex/RexServer/Versions/Current/Rex Server.app/Contents/MacOS/rex"

type failure = driverprotocol.DriverError

func fail(code driverprotocol.ErrorCode, message string) *failure {
	return driverprotocol.NewDriverError(code, message)
}

func notRunning() *failure {
	return fail(driverprotocol.ErrorUnavailable, "the Rex server is not running")
}

func deadline(ms uint64) time.Time {
	const marginMs = 20
	if ms <= marginMs {
		return time.Now()
	}
	return time.Now().Add(time.Duration(min(ms-marginMs, math.MaxInt64/uint64(time.Millisecond))) * time.Millisecond)
}

func validSocket(socket string) bool {
	return strings.HasPrefix(socket, "/") && len(socket) > 1 && !strings.ContainsFunc(socket, unicode.IsControl)
}

func serverURL(socket string) string {
	return (&url.URL{Scheme: "unix", Path: socket}).String()
}

// localSocket reads the socket of a Rex server on this machine. Any other
// address is another machine, whose processes this one cannot check.
func localSocket(server string) (string, bool) {
	parsed, err := url.Parse(server)
	if err != nil || parsed.Scheme != "unix" || parsed.Host != "" || !validSocket(parsed.Path) {
		return "", false
	}
	return parsed.Path, true
}

func command() (string, bool) {
	search, _ := invoke.LookupEnv("PATH")
	home, _ := invoke.LookupEnv("HOME")
	candidates := make([]string, 0, 16)
	for _, dir := range filepath.SplitList(search) {
		if filepath.IsAbs(dir) {
			candidates = append(candidates, filepath.Join(dir, "rex"))
		}
	}
	if filepath.IsAbs(home) {
		candidates = append(candidates, filepath.Join(home, macCommand))
	}
	for _, path := range candidates {
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
			return path, true
		}
	}
	return "", false
}

// run starts one Rex command that never starts a server.
func (d *driver) run(socket string, until time.Time, stdin []byte, args ...string) ([]byte, *failure) {
	path, ok := command()
	if !ok {
		return nil, fail(driverprotocol.ErrorUnavailable, "the rex command was not found")
	}
	left := time.Until(until)
	if left <= 0 {
		return nil, fail(driverprotocol.ErrorFailed, "Rex did not finish in time")
	}
	env := make([]string, 0, len(passedEnv))
	for _, key := range passedEnv {
		if value, present := invoke.LookupEnv(key); present {
			env = append(env, key+"="+value)
		}
	}
	argv := []string{"--autostart=false", "--color=never", "--timeout", left.String()}
	if socket != "" {
		argv = append(argv, "--server", serverURL(socket))
	}
	result, err := d.process.Run(context.Background(), ports.ProcessSpec{
		Path: path, Args: append(argv, args...), Env: env, Stdin: stdin, Timeout: left, MaxOut: maxOutput,
	})
	switch {
	case errors.Is(err, process.ErrChildNotStarted):
		return nil, fail(driverprotocol.ErrorUnavailable, "the rex command could not be run")
	case err != nil || result.Truncated:
		return nil, fail(driverprotocol.ErrorFailed, "Rex did not finish in time")
	case result.Signal == 0 && result.ExitCode == 0:
		return result.Stdout, nil
	case noServer(string(result.Stderr)):
		return nil, notRunning()
	default:
		return nil, fail(driverprotocol.ErrorFailed, "Rex refused the call")
	}
}

// Rex names a missing server in its message only: its status command exits 1
// for it, as for any other failure.
func noServer(message string) bool {
	return strings.HasPrefix(message, "Error: no Rex server is running at ") ||
		strings.HasPrefix(message, "Error: rex server is not running\n")
}

type scriptRequest struct {
	Op     string    `json:"op"`
	Block  string    `json:"block,omitempty"`
	Blocks *[]string `json:"blocks,omitempty"`
	Limit  int       `json:"limit,omitempty"`
	Text   string    `json:"text"`
	Enter  bool      `json:"enter,omitempty"`
	Caller string    `json:"caller,omitempty"`
	PID    uint64    `json:"pid,omitempty"`
}

// call runs one operation of the script. The request goes through stdin, so
// message text never appears in a process list.
func call[T any](d *driver, socket string, until time.Time, request scriptRequest) (T, *failure) {
	var answer struct {
		OK    *T      `json:"ok"`
		Err   string  `json:"err"`
		Cause *string `json:"cause"`
	}
	var none T
	body, err := json.Marshal(request)
	if err != nil {
		return none, fail(driverprotocol.ErrorBadRequest, "the request could not be encoded")
	}
	out, refused := d.run(socket, until, body, "do", "--eval", script, "--args", "-", "--json")
	if refused != nil {
		return none, refused
	}
	if json.Unmarshal(out, &answer) != nil || (answer.OK == nil) == (answer.Err == "") {
		return none, fail(driverprotocol.ErrorFailed, "Rex returned a malformed answer")
	}
	if answer.OK != nil {
		return *answer.OK, nil
	}
	return none, scriptFailure(answer.Err)
}

func scriptFailure(code string) *failure {
	switch code {
	case "not_found", "session_not_found":
		return fail(driverprotocol.ErrorNotFound, "the pane is gone")
	case "uncertain":
		return fail(driverprotocol.ErrorFailed, "Rex did not confirm the input")
	case "other_session":
		return fail(driverprotocol.ErrorFailed, "the pane is in another Rex session; switch to it in the Rex app")
	}
	if code == "" || len(code) > 64 || strings.Trim(code, "abcdefghijklmnopqrstuvwxyz0123456789_") != "" {
		code = "unknown"
	}
	return fail(driverprotocol.ErrorFailed, fmt.Sprintf("Rex failed the call (%s)", code))
}
