//go:build darwin || linux

package runtime

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// CallerMarkers are the session variables native classifiers read: codex
// CallerEnvironment.thread_id (set, even empty) and pi has_marker.
type CallerMarkers struct {
	CodexThread bool
	PiMarker    bool
}

// RecognizedCaller is native RecognizedCaller: one recognized runtime
// (Single), or Conflict when two drivers recognized the caller.
type RecognizedCaller struct {
	Driver   core.DriverName
	Host     core.HostAttribution
	Conflict bool
}

// ErrCallerAncestryUnavailable is native AncestryError::Unavailable.
var ErrCallerAncestryUnavailable = errors.New("The process ancestry was incomplete or invalid.")

// errCallerAncestryTimeout is native AncestryError's Timeout display.
var errCallerAncestryTimeout = errors.New("The process ancestry probe timed out.")

type callerIdentifier struct {
	driver   core.DriverName
	identify func(callerSnapshot, CallerMarkers) (core.HostAttribution, bool, error)
}

// callerIdentifiers are the drivers with identify_caller, in native
// descriptor::ALL order.
var callerIdentifiers = [...]callerIdentifier{
	{core.DriverCodex, identifyCodexCaller},
	{"pi", identifyPiCaller},
	{"cursor-agent", identifyCursorCaller},
}

// IdentifyCaller is native Registry::identify_with (drivers.rs:287-318) on
// one bounded snapshot: a snapshot failure or a driver's Failed is the
// error; otherwise recognized reports whether any driver completed. Each
// driver reads only the argv of its own executables.
func (o Observer) IdentifyCaller(ctx context.Context, caller int, markers CallerMarkers) (RecognizedCaller, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if !validPID(caller) {
		return RecognizedCaller{}, false, ErrCallerAncestryUnavailable
	}
	table, err := o.ReadCallerProcessTable(ctx)
	if err != nil {
		return RecognizedCaller{}, false, ancestryFailure(ctx, err)
	}
	chain, err := table.chain(caller, true, 0)
	if err != nil {
		return RecognizedCaller{}, false, ancestryFailure(ctx, err)
	}
	snapshot := callerSnapshot{observer: o, ctx: ctx, table: table, chain: chain}
	var recognized RecognizedCaller
	found := false
	for _, identifier := range callerIdentifiers {
		host, completed, err := identifier.identify(snapshot, markers)
		switch {
		case err != nil:
			return RecognizedCaller{}, false, ancestryFailure(ctx, err)
		case !completed:
		case found:
			recognized = RecognizedCaller{Conflict: true}
		default:
			recognized, found = RecognizedCaller{Driver: identifier.driver, Host: host}, true
		}
	}
	return recognized, found, nil
}

// ancestryFailure is the native AncestryError display for the failures Go
// distinguishes: an expired bound, else an incomplete chain with the link that
// refused it when the native walk knows it.
func ancestryFailure(ctx context.Context, err error) error {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return errCallerAncestryTimeout
	}
	if link, ok := errors.AsType[*refusedLink](err); ok {
		return fmt.Errorf("%w %w", ErrCallerAncestryUnavailable, link)
	}
	return ErrCallerAncestryUnavailable
}

type callerSnapshot struct {
	observer Observer
	//nolint:containedctx // one snapshot serves one bounded identification
	ctx   context.Context
	table CallerProcessTable
	chain []int
}

type snapshotEntry struct {
	pid        int
	name       string
	executable string
}

func (s callerSnapshot) entries() []snapshotEntry {
	entries := make([]snapshotEntry, 0, len(s.chain))
	for _, pid := range s.chain {
		row := s.table.rows[pid]
		entries = append(entries, snapshotEntry{pid: pid, name: row.command, executable: row.rawCommand})
	}
	return entries
}

// arguments is native CallerSnapshot::arguments, trimmed by every caller.
func (s callerSnapshot) arguments(pid int) (string, error) {
	args, err := s.observer.processText(s.ctx, pid, psArgs, 16*1024)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(args), nil
}

func spaceAfter(tail string) bool {
	return tail == "" || strings.IndexFunc(tail, unicode.IsSpace) == 0
}

// commandTail strips the executable, then each alias, then a first word
// whose basename is the driver's executable.
func commandTail(args, executable, base string, aliases ...string) (string, bool) {
	for _, prefix := range append([]string{executable}, aliases...) {
		if tail, found := strings.CutPrefix(args, prefix); found && spaceAfter(tail) {
			return tail, true
		}
	}
	split := strings.IndexFunc(args, unicode.IsSpace)
	if split < 0 {
		split = len(args)
	}
	if filepath.Base(args[:split]) == base {
		return args[split:], true
	}
	return "", false
}

// identifyCodexCaller is native codex caller.rs observe_snapshot (direct
// false) and classify: an app-server word fences the nearest codex as
// Ambiguous; an observation error is Failed only with CODEX_THREAD_ID.
func identifyCodexCaller(s callerSnapshot, markers CallerMarkers) (core.HostAttribution, bool, error) {
	host, err := observeCodex(s)
	switch {
	case err != nil && markers.CodexThread:
		return 0, false, err
	case err != nil, host == 0:
		return 0, false, nil
	}
	return host, true, nil
}

func observeCodex(s callerSnapshot) (core.HostAttribution, error) {
	var observed core.HostAttribution
	entries := s.entries()
	for i, entry := range entries {
		if filepath.Base(entry.name) != "codex" {
			continue
		}
		args, err := s.arguments(entry.pid)
		if err != nil {
			return 0, err
		}
		tail, ok := commandTail(args, entry.executable, "codex", "codex")
		if !ok {
			return 0, ErrCallerAncestryUnavailable
		}
		if containsWord(tail, "app-server") && s.observer.runnerAbove(s.ctx, func(n int) (int, string) {
			if i+n >= len(entries) {
				return 0, ""
			}
			return entries[i+n].pid, entries[i+n].executable
		}) == 0 {
			return core.HostAmbiguous, nil
		}
		if observed == 0 {
			observed = core.HostIndependent
		}
	}
	return observed, nil
}

// identifyPiCaller is native pi caller.rs observe_snapshot and classify: a
// pi-rpc executable or an rpc mode is Ambiguous; with a Pi session marker,
// an error or no Pi ancestor is Failed.
func identifyPiCaller(s callerSnapshot, markers CallerMarkers) (core.HostAttribution, bool, error) {
	host, err := observePi(s)
	switch {
	case err != nil && markers.PiMarker:
		return 0, false, err
	case err != nil:
		return 0, false, nil
	case host == 0 && markers.PiMarker:
		return 0, false, ErrCallerAncestryUnavailable
	case host == 0:
		return 0, false, nil
	}
	return host, true, nil
}

func observePi(s callerSnapshot) (core.HostAttribution, error) {
	var observed core.HostAttribution
	for _, entry := range s.entries() {
		switch filepath.Base(entry.name) {
		case "pi-rpc":
			return core.HostAmbiguous, nil
		case "pi":
			args, err := s.arguments(entry.pid)
			if err != nil {
				return 0, err
			}
			tail, ok := commandTail(args, entry.executable, "pi", "pi")
			if !ok {
				return 0, ErrCallerAncestryUnavailable
			}
			if piRPCTail(tail) {
				return core.HostAmbiguous, nil
			}
			if observed == 0 {
				observed = core.HostIndependent
			}
		}
	}
	return observed, nil
}

func piRPCTail(tail string) bool {
	expectsMode := false
	for _, word := range strings.Fields(tail) {
		if word == "--" {
			break
		}
		if expectsMode {
			if word == "rpc" {
				return true
			}
			expectsMode = false
			continue
		}
		if word == "--mode=rpc" {
			return true
		}
		expectsMode = word == "--mode"
	}
	return false
}

// identifyCursorCaller is native cursor caller.rs identify_caller: any
// observation error is Failed; two cursor-agent ancestors, or one that is
// not an interactive terminal session, is Ambiguous.
func identifyCursorCaller(s callerSnapshot, _ CallerMarkers) (core.HostAttribution, bool, error) {
	var first *snapshotEntry
	for _, entry := range s.entries() {
		if filepath.Base(entry.name) != "cursor-agent" {
			continue
		}
		if first != nil {
			return core.HostAmbiguous, true, nil
		}
		first = &entry
	}
	if first == nil {
		return 0, false, nil
	}
	args, err := s.arguments(first.pid)
	if err != nil {
		return 0, false, err
	}
	if args == "" {
		return 0, false, ErrCallerAncestryUnavailable
	}
	tail, ok := commandTail(args, first.executable, "cursor-agent")
	if ok && cursorInteractive(tail) {
		return core.HostIndependent, true, nil
	}
	return core.HostAmbiguous, true, nil
}

// cursorInteractive is native cursor caller.rs interactive: ps loses
// quoting, so unknown modes, options and ambiguous positional input stay
// fenced.
func cursorInteractive(tail string) bool {
	words := strings.Fields(tail)
	for _, word := range words {
		switch word {
		case "acp", "worker", "background", "server", "daemon":
			return false
		}
	}
	explicit := len(words) > 0 && (words[0] == "agent" || words[0] == "resume")
	if explicit {
		words = words[1:]
	}
	for i := 0; i < len(words); i++ {
		word := words[i]
		flag, inline, hasInline := strings.Cut(word, "=")
		switch {
		case (flag == "--continue" || flag == "--plan") && !hasInline:
		case flag == "--resume":
			if hasInline {
				if inline == "" {
					return false
				}
			} else if i+1 < len(words) && !strings.HasPrefix(words[i+1], "-") {
				i++
			}
		case flag == "--model" || flag == "--workspace" || flag == "--mode" || flag == "--sandbox":
			value := inline
			if !hasInline {
				if i+1 >= len(words) {
					return false
				}
				i++
				value = words[i]
			}
			if value == "" || strings.HasPrefix(value, "-") {
				return false
			}
			if flag == "--mode" && value != "plan" && value != "ask" {
				return false
			}
			if flag == "--sandbox" && value != "enabled" && value != "disabled" {
				return false
			}
		case explicit && !strings.HasPrefix(word, "-"):
		default:
			return false
		}
	}
	return true
}

func containsWord(text, word string) bool {
	for _, field := range strings.Fields(text) {
		if field == word {
			return true
		}
	}
	return false
}
