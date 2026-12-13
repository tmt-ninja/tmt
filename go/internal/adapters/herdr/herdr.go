package herdr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const maxOutput = 1024 * 1024
const herdrFloor = "0.9.1"

var passedEnv = [...]string{
	"PATH", "HOME", "USER", "LOGNAME", "LANG", "LC_ALL", "LC_CTYPE", "TMPDIR",
	"TERM", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME",
	"XDG_RUNTIME_DIR", "HERDR_SOCKET_PATH",
}

type object map[string]json.RawMessage

func field[T any](row object, key string) T {
	var value T
	if raw, ok := row[key]; ok && json.Unmarshal(raw, &value) == nil {
		return value
	}
	var zero T
	return zero
}

// Herdr errors carry their own code until the operation can interpret it.
type herdrFailure struct {
	apiCode string
	message string
	code    driverprotocol.ErrorCode
}

func (e *herdrFailure) protocol() *driverprotocol.DriverError {
	if e == nil {
		return nil
	}
	return driverprotocol.NewDriverError(e.code, e.message)
}

func malformed(message string) *herdrFailure {
	return &herdrFailure{message: message, code: driverprotocol.ErrorFailed}
}

func notStarted() *herdrFailure {
	return &herdrFailure{message: "herdr could not be run", code: driverprotocol.ErrorUnavailable}
}

func unfinished() *herdrFailure {
	return malformed("herdr did not finish in time")
}

func asciiCode(value string) bool {
	if len(value) == 0 || len(value) > 64 {
		return false
	}
	for i := range len(value) {
		c := value[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

func apiFailure(body json.RawMessage) *herdrFailure {
	var row object
	if json.Unmarshal(body, &row) != nil {
		return nil
	}
	code := field[string](row, "code")
	if !asciiCode(code) {
		return nil
	}
	message := field[*string](row, "message")
	if message == nil || len(*message) > 256 || strings.ContainsFunc(*message, unicode.IsControl) {
		message = new("unknown error")
	}
	protocol := driverprotocol.ErrorFailed
	switch code {
	case "pane_not_found":
		protocol = driverprotocol.ErrorNotFound
	case "server_not_running":
		protocol = driverprotocol.ErrorUnavailable
	}
	return &herdrFailure{apiCode: code, message: fmt.Sprintf("Herdr: %s (%s)", *message, code), code: protocol}
}

func deadline(ms uint64) time.Time {
	const marginMs = 20
	if ms <= marginMs {
		return time.Now()
	}
	// time.Duration cannot represent all the unsigned wire values.
	if ms-marginMs > uint64(math.MaxInt64/int64(time.Millisecond)) {
		return time.Now().Add(time.Duration(math.MaxInt64))
	}
	return time.Now().Add(time.Duration(ms-marginMs) * time.Millisecond)
}

func (d *driver) run(program, overlay string, until time.Time, args ...string) (ports.Bounded, *herdrFailure) {
	env := make([]string, 0, len(passedEnv))
	for _, key := range passedEnv {
		if value, present := invoke.LookupEnv(key); present {
			env = append(env, key+"="+value)
		}
	}
	argv := make([]string, 0, len(args)+2)
	if overlay != "" {
		argv = append(argv, overlay)
	}
	argv = append(argv, program)
	argv = append(argv, args...)
	left := time.Until(until)
	if left <= 0 {
		return ports.Bounded{}, unfinished()
	}
	result, err := d.process.Run(context.Background(), ports.ProcessSpec{
		Path: "/usr/bin/env", Args: argv, Env: env, Timeout: left, MaxOut: maxOutput,
	})
	switch {
	case errors.Is(err, process.ErrChildNotStarted):
		return ports.Bounded{}, notStarted()
	case err != nil || result.Truncated:
		return ports.Bounded{}, unfinished()
	case result.ExitCode == 127 && result.Signal == 0:
		return ports.Bounded{}, notStarted()
	default:
		return result, nil
	}
}

func jsonDocument(body []byte) (object, *herdrFailure) {
	if !utf8.Valid(body) || !json.Valid(body) {
		return nil, malformed("Herdr returned malformed JSON")
	}
	var row object
	// A syntactically valid scalar has no fields, just as a serde Value.
	_ = json.Unmarshal(body, &row)
	return row, nil
}

func (d *driver) execute(socket string, until time.Time, args ...string) ([]byte, *herdrFailure) {
	var overlay string
	if socket != "" {
		overlay = "HERDR_SOCKET_PATH=" + socket
	}
	out, err := d.run("herdr", overlay, until, args...)
	if err != nil {
		return nil, err
	}
	switch {
	case out.Signal == 0 && out.ExitCode == 0:
		return out.Stdout, nil
	case out.Signal == 0 && out.ExitCode == 1:
		doc, err := jsonDocument(out.Stderr)
		if err == nil {
			if failure := apiFailure(doc["error"]); failure != nil {
				return nil, failure
			}
		}
		return nil, malformed("Herdr failed without a documented error")
	default:
		return nil, malformed("Herdr exited unexpectedly")
	}
}

func (d *driver) call(socket string, until time.Time, args ...string) (object, *herdrFailure) {
	raw, err := d.execute(socket, until, args...)
	if err != nil {
		return nil, err
	}
	doc, err := jsonDocument(raw)
	if err != nil {
		return nil, err
	}
	result, ok := doc["result"]
	if !ok {
		return nil, malformed("Herdr returned no result")
	}
	return jsonDocument(result)
}

func (d *driver) running(socket string, until time.Time) (string, *herdrFailure) {
	raw, err := d.execute(socket, until, "status", "server", "--json")
	if err != nil {
		return "", err
	}
	doc, err := jsonDocument(raw)
	if err != nil || !field[bool](doc, "running") {
		return "", err
	}
	selected := field[string](doc, "socket")
	if !strings.HasPrefix(selected, "/") {
		return "", malformed("Herdr did not report its socket")
	}
	version := field[*string](doc, "version")
	found := "an unknown version"
	if version != nil && len(*version) <= 32 {
		found = *version
	}
	if version != nil {
		parsed, err := release.ParseSemanticVersion(*version)
		floor, _ := release.ParseSemanticVersion(herdrFloor)
		if err == nil && parsed.Compare(floor) >= 0 {
			return selected, nil
		}
	}
	return "", &herdrFailure{message: fmt.Sprintf("Herdr %s or later is needed (found %s)", herdrFloor, found), code: driverprotocol.ErrorUnavailable}
}
