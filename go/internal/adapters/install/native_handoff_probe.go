package install

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// nativeHandoffUnsupported is native handoff.rs Unsupported: the fixed advice
// followed by why the candidate's probe was refused. It is still
// ErrNativeHandoffUnsupported to errors.Is.
type nativeHandoffUnsupported struct{ reason string }

func (e nativeHandoffUnsupported) Error() string {
	return ErrNativeHandoffUnsupported.Error() + " (probe: " + e.reason + ")"
}
func (e nativeHandoffUnsupported) Is(target error) bool { return target == ErrNativeHandoffUnsupported }

// nativeProbeExcerptLimit is native PROBE_EXCERPT_LIMIT, in bytes.
const nativeProbeExcerptLimit = 256

// sanitizeNativeProbeExcerpt is native sanitize_excerpt: lossy UTF-8, every
// control character a space, cut before the byte limit, then trimmed. Nothing
// a candidate printed reaches the terminal with a control sequence in it.
func sanitizeNativeProbeExcerpt(raw []byte, limit int) string {
	var clean strings.Builder
	for len(raw) > 0 {
		char, size := utf8.DecodeRune(raw)
		raw = raw[size:]
		if unicode.IsControl(char) {
			char = ' '
		}
		if clean.Len()+utf8.RuneLen(char) > limit {
			break
		}
		clean.WriteRune(char)
	}
	return strings.TrimSpace(clean.String())
}

// nativeProbeRefusal names why a probe does not prove the protocol, in
// native's order (handoff.rs :571-603): the command's own failure, then any
// stderr, then the JSON. nil means the candidate speaks the protocol.
func nativeProbeRefusal(probe ports.Bounded, err error, elapsed, limit time.Duration, protocol int, strict bool) error {
	refuse := func(format string, args ...any) error {
		return nativeHandoffUnsupported{fmt.Sprintf(format, args...)}
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return refuse("timed out after %dms (limit %dms)", elapsed.Milliseconds(), limit.Milliseconds())
	case probe.Truncated || errors.Is(err, process.ErrOutputLimit):
		return refuse("command failed (OutputLimit)")
	case errors.Is(err, process.ErrChildNotStarted):
		return refuse("command failed (Spawn)")
	case err != nil:
		return refuse("command failed (Io)")
	}
	if probe.ExitCode != 0 {
		reason := "exited with code " + strconv.Itoa(probe.ExitCode)
		if probe.Signal != 0 {
			reason = "terminated by signal " + strconv.Itoa(probe.Signal)
		}
		if excerpt := sanitizeNativeProbeExcerpt(probe.Stderr, nativeProbeExcerptLimit); excerpt != "" {
			reason += ", stderr: " + excerpt
		}
		return nativeHandoffUnsupported{reason}
	}
	if len(probe.Stderr) != 0 {
		return refuse("unexpected stderr: %s", sanitizeNativeProbeExcerpt(probe.Stderr, nativeProbeExcerptLimit))
	}
	var value any
	if decodeErr := json.Unmarshal(probe.Stdout, &value); decodeErr != nil {
		// The detail is this decoder's wording, not serde's; native's own
		// test holds only the "invalid JSON:" prefix.
		return refuse("invalid JSON: %s", sanitizeNativeProbeExcerpt([]byte(decodeErr.Error()), nativeProbeExcerptLimit))
	}
	if strict {
		// Go-only: a PR probe with a duplicate member is refused, with the
		// advice alone. Native's decoder keeps the last value.
		if _, malformed := scanNativePRJSON(probe.Stdout); malformed != nil {
			return ErrNativeHandoffUnsupported
		}
	}
	if detail := describeNativeProbeMismatch(probe.Stdout, protocol); detail != "" {
		return refuse("JSON mismatch: %s", detail)
	}
	return nil
}

// describeNativeProbeMismatch is native describe_json_mismatch against the
// expected {"protocol": N}; empty when the probe is exactly that.
func describeNativeProbeMismatch(body []byte, protocol int) string {
	excerpt := func(format string, args ...any) string {
		return sanitizeNativeProbeExcerpt(fmt.Appendf(nil, format, args...), nativeProbeExcerptLimit)
	}
	compact := func(raw []byte) string {
		var out bytes.Buffer
		if json.Compact(&out, raw) != nil {
			return string(raw)
		}
		return out.String()
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	if open, err := decoder.Token(); err != nil || open != json.Delim('{') {
		return excerpt("expected JSON object, got %s", compact(body))
	}
	var found json.RawMessage
	var extra []string
	for decoder.More() {
		key, err := decoder.Token()
		name, isText := key.(string)
		var member json.RawMessage
		if err != nil || !isText || decoder.Decode(&member) != nil {
			return "value differed from expected probe version"
		}
		if name == "protocol" {
			found = member
		} else {
			extra = append(extra, name)
		}
	}
	expected := strconv.Itoa(protocol)
	switch {
	case found == nil:
		return excerpt("missing field %q (expected %s)", "protocol", expected)
	case compact(found) != expected:
		return excerpt("field %q: expected %s, got %s", "protocol", expected, compact(found))
	case len(extra) != 0:
		return excerpt("unexpected field %q", extra[0])
	}
	return ""
}
