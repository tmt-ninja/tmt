package callersession

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Marker is a provider's caller-session coordinates named by the caller's
// environment.
type Marker struct {
	Harness     string
	Coordinates Coordinates
}

type markerState uint8

const (
	markerAbsent markerState = iota
	markerInvalid
	markerValid
)

// markerReaders are native drivers' caller_session() for the first-party
// lifecycle harnesses (claude.rs:465, codex.rs:653, pi.rs:655, agy.rs:641).
var markerReaders = []struct {
	harness string
	read    func(lookup func(string) (string, bool)) (Coordinates, markerState)
}{
	{"agy", func(lookup func(string) (string, bool)) (Coordinates, markerState) {
		session, set := lookup("ANTIGRAVITY_CONVERSATION_ID")
		return classify(set, canonicalUUIDSession(session, set))
	}},
	{"claude", func(lookup func(string) (string, bool)) (Coordinates, markerState) {
		session, sessionSet := lookup("CLAUDE_CODE_SESSION_ID")
		pid, pidSet := lookup("CLAUDE_PID")
		coordinates := canonicalUUIDSession(session, sessionSet)
		if coordinates != nil {
			// claude/caller_session.rs runtime_pid: a nonzero u32 as text.
			// Rust's u32 parse also takes leading zeros and one leading '+'.
			digits := strings.TrimPrefix(pid, "+")
			value, err := strconv.ParseUint(digits, 10, 32)
			if !pidSet || err != nil || value == 0 || digits == "" || digits[0] < '0' || digits[0] > '9' {
				coordinates = nil
			} else {
				runtime := uint32(value)
				coordinates.RuntimePID = &runtime
			}
		}
		return classify(sessionSet || pidSet, coordinates)
	}},
	{"codex", func(lookup func(string) (string, bool)) (Coordinates, markerState) {
		session, set := lookup("CODEX_THREAD_ID")
		return classify(set, canonicalUUIDSession(session, set))
	}},
	{"pi", func(lookup func(string) (string, bool)) (Coordinates, markerState) {
		session, set := lookup("PI_SESSION_ID")
		var coordinates *Coordinates
		// pi/caller_session.rs: never a path separator or dot component.
		if set && !strings.ContainsAny(session, `/\`) && session != "." && session != ".." && validProviderSession(session) {
			coordinates = &Coordinates{Session: session}
		}
		return classify(set, coordinates)
	}},
}

func classify(present bool, coordinates *Coordinates) (Coordinates, markerState) {
	switch {
	case coordinates != nil:
		return *coordinates, markerValid
	case present:
		return Coordinates{}, markerInvalid
	default:
		return Coordinates{}, markerAbsent
	}
}

func canonicalUUIDSession(value string, set bool) *Coordinates {
	if !set {
		return nil
	}
	if !canonicalUUID(value) {
		return nil
	}
	return &Coordinates{Session: value}
}

// canonicalUUID is Uuid::parse_str(value).to_string() == value: the
// lowercase hyphenated form.
func canonicalUUID(value string) bool {
	if len(value) != 36 {
		return false
	}
	for i := range len(value) {
		switch c := value[i]; {
		case i == 8 || i == 13 || i == 18 || i == 23:
			if c != '-' {
				return false
			}
		case c >= '0' && c <= '9', c >= 'a' && c <= 'f':
		default:
			return false
		}
	}
	return true
}

// validProviderSession is native ProviderSessionId::new: 1..=256 bytes, not
// blank, no control characters.
func validProviderSession(value string) bool {
	if len(value) == 0 || len(value) > 256 || strings.TrimSpace(value) == "" || !utf8.ValidString(value) {
		return false
	}
	return !strings.ContainsFunc(value, unicode.IsControl)
}

// SelectMarker is native caller_session_command.rs select_markers: an
// invalid marker or two valid ones refuse with the environment layer; no
// marker is no candidate.
func SelectMarker(lookup func(string) (string, bool)) (*Marker, string) {
	var selected *Marker
	conflict := false
	for _, reader := range markerReaders {
		coordinates, state := reader.read(lookup)
		switch state {
		case markerInvalid:
			return nil, "environment (invalid " + reader.harness + " marker)"
		case markerValid:
			conflict = conflict || selected != nil
			selected = &Marker{Harness: reader.harness, Coordinates: coordinates}
		}
	}
	if conflict {
		return nil, "environment (conflicting caller sessions)"
	}
	return selected, ""
}
