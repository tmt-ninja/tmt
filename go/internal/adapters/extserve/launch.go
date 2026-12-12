package extserve

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// Launch is what to start. The product builds the arguments of its own
// foreground worker.
type Launch struct {
	Program   string
	Args      []string
	Handshake *Handshake
}

// failedRecord is a typed failure the worker reported, once validated.
type failedRecord struct {
	err              *StartupError
	cleanupConfirmed bool
}

// validateFailed admits exactly {code, message, hint, cleanupConfirmed}: an
// upper-case code of at most 64 bytes, a plain message of at most 1024 bytes,
// a null or plain hint of at most 512 bytes and a boolean.
func validateFailed(payload json.RawMessage) (failedRecord, bool) {
	var object map[string]json.RawMessage
	if json.Unmarshal(payload, &object) != nil || len(object) != 4 {
		return failedRecord{}, false
	}
	code, ok := jsonString(object["code"])
	if !ok {
		return failedRecord{}, false
	}
	message, ok := jsonString(object["message"])
	if !ok {
		return failedRecord{}, false
	}
	var hint *string
	switch raw, present := object["hint"]; {
	case !present:
		return failedRecord{}, false
	case string(raw) != "null":
		text, ok := jsonString(raw)
		if !ok || !plain(text, 512) {
			return failedRecord{}, false
		}
		hint = &text
	}
	var cleanupConfirmed bool
	raw, present := object["cleanupConfirmed"]
	if !present || (string(raw) != "true" && string(raw) != "false") {
		return failedRecord{}, false
	}
	cleanupConfirmed = string(raw) == "true"
	if code == "" || len(code) > 64 || !plain(message, 1024) {
		return failedRecord{}, false
	}
	for _, b := range []byte(code) {
		if !(b >= 'A' && b <= 'Z' || b == '_' || b >= '0' && b <= '9') {
			return failedRecord{}, false
		}
	}
	return failedRecord{err: &StartupError{Code: code, Message: message, Hint: hint}, cleanupConfirmed: cleanupConfirmed}, true
}

func jsonString(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 || raw[0] != '"' {
		return "", false
	}
	var text string
	return text, json.Unmarshal(raw, &text) == nil
}

// plain is at most limit bytes with no control character.
func plain(text string, limit int) bool {
	if len(text) > limit {
		return false
	}
	for _, r := range text {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// Start starts the worker and returns its validated Ready record once the
// handoff is accepted and acknowledged. The product prints the result and
// owns any failure to do so.
func Start(spec Launch, stop *atomic.Bool, validateReady func(json.RawMessage) (json.RawMessage, *StartupError)) (json.RawMessage, *StartupError) {
	handshake := spec.Handshake
	timing := handshake.Timing
	unconfirmed := handshake.Unconfirmed.clone
	cancelled := handshake.Cancelled.clone
	deadline := time.Now().Add(timing.Startup)
	parentFile, workerFile, err := sys.UnixSocketPair()
	if err != nil {
		return nil, unconfirmed()
	}
	parent, err := unixConn(parentFile)
	if err != nil {
		_ = workerFile.Close()
		return nil, unconfirmed()
	}
	defer parent.Close()
	if parent.SetWriteDeadline(deadline) != nil {
		_ = workerFile.Close()
		return nil, unconfirmed()
	}
	command := exec.Command(spec.Program, spec.Args...)
	command.Stdin = workerFile
	command.Stdout, command.Stderr = nil, nil
	err = command.Start()
	_ = workerFile.Close()
	if err != nil {
		return nil, unconfirmed()
	}
	child := command.Process

	cleanupConfirmed := false
	ready, failure := func() (json.RawMessage, *StartupError) {
		tag, value, err := ReadFrame(parent, deadline, stop, timing.RecordBytes)
		if err != nil {
			return nil, unconfirmed()
		}
		if tag == Failed {
			failed, ok := validateFailed(value)
			if !ok {
				return nil, unconfirmed()
			}
			cleanupConfirmed = failed.cleanupConfirmed
			return nil, failed.err
		}
		ready, invalid := validateReady(value)
		if invalid != nil {
			return nil, invalid
		}
		if stop.Load() {
			return nil, cancelled()
		}
		if !time.Now().Before(deadline) {
			return nil, unconfirmed()
		}
		// ONE byte: a successful write is the exact irreversible handoff cutoff.
		if n, err := parent.Write([]byte{Accept}); err != nil || n != 1 {
			return nil, unconfirmed()
		}
		return ready, nil
	}()
	if failure != nil {
		_ = parent.SetWriteDeadline(time.Now().Add(pulse))
		_, _ = parent.Write([]byte{Cancel})
		_ = parent.CloseWrite()
		cleanupDeadline := time.Now().Add(timing.CleanupWait)
		if !cleanupConfirmed {
			var keepReading atomic.Bool
			for {
				tag, value, err := ReadFrame(parent, cleanupDeadline, &keepReading, timing.RecordBytes)
				if err != nil {
					break
				}
				if tag == Failed {
					failed, ok := validateFailed(value)
					cleanupConfirmed = ok && failed.cleanupConfirmed
					break
				}
			}
		}
		if reap(child, cleanupDeadline) && cleanupConfirmed {
			if stop.Load() {
				return nil, cancelled()
			}
			return nil, failure
		}
		return nil, unconfirmed()
	}
	// From here the serve may be accepted: no cleanup, kill or automatic retry.
	var acknowledgment [1]byte
	if readExactUntil(parent, acknowledgment[:], deadline, stop) != nil || acknowledgment[0] != Accepted {
		return nil, unconfirmed()
	}
	return ready, nil
}

func unixConn(file *os.File) (*net.UnixConn, error) {
	defer file.Close()
	conn, err := net.FileConn(file)
	if err != nil {
		return nil, err
	}
	unix, ok := conn.(*net.UnixConn)
	if !ok {
		_ = conn.Close()
		return nil, net.UnknownNetworkError("not a Unix socket")
	}
	return unix, nil
}

// reap observes and reaps only our own child. A false result leaves its PID
// reserved even if the exit races the signal; it never signals after a
// successful reap. Forced termination cannot confirm that separately grouped
// descendants ended.
func reap(child *os.Process, deadline time.Time) bool {
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	_, _, err := sys.WaitChildResult(ctx, child)
	cancel()
	if err == nil {
		return true
	}
	// Before setsid the worker is not a group leader. Signal only this
	// reserved child as a fallback; never the inherited caller's group.
	_ = sys.KillChildGroup(child.Pid)
	_ = child.Kill()
	ctx, cancel = context.WithTimeout(context.Background(), time.Second)
	_, _, _ = sys.WaitChildResult(ctx, child)
	cancel()
	return false
}
