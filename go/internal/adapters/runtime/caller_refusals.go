package runtime

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json/v2"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// Native runtime/caller_refusals.rs: private, expiring suppression hints for
// optional caller-session discovery. A cache hit authorizes no effect.
const (
	CallerRefusalTTLMs   = 10 * 60 * 1000
	callerRefusalEntries = 32
	callerRefusalBytes   = 64 * 1024
	// Version 2 added external caller keys; an older document is a miss.
	callerRefusalVersion = 2
	callerRefusalsName   = "caller-session-refusals.json"
)

// CallerRefusalKey is what a refused attempt was scheduled for, in native's
// field order so either runtime reads the other's document.
type CallerRefusalKey struct {
	Harness    string              `json:"harness"`
	Session    string              `json:"session"`
	RuntimePID *uint32             `json:"runtime_pid"`
	Target     callerRefusalTarget `json:"target"`
}

// callerRefusalTarget is native's externally tagged Target enum: exactly one
// of binding, caller or nested.
type callerRefusalTarget struct {
	Binding *callerRefusalPane   `json:"binding,omitempty"`
	Caller  *callerRefusalCaller `json:"caller,omitempty"`
	Nested  *callerRefusalNested `json:"nested,omitempty"`
}

type callerRefusalPane struct {
	Binding           string  `json:"binding"`
	Pane              string  `json:"pane"`
	PanePID           uint64  `json:"pane_pid"`
	PaneIncarnation   *string `json:"pane_incarnation"`
	Host              string  `json:"host"`
	Server            string  `json:"server"`
	Socket            string  `json:"socket"`
	ServerPID         uint64  `json:"server_pid"`
	ServerIncarnation string  `json:"server_incarnation"`
}

type callerRefusalCaller struct {
	Host        string `json:"host"`
	Coordinates string `json:"coordinates"`
}

type callerRefusalNested struct {
	Tmux        *callerRefusalPane `json:"tmux"`
	Host        string             `json:"host"`
	Coordinates string             `json:"coordinates"`
}

func refusalPane(binding core.Binding) *callerRefusalPane {
	return &callerRefusalPane{
		Binding: string(binding.ID), Pane: binding.PaneID, PanePID: binding.PanePID,
		PaneIncarnation: binding.PaneIncarnation, Host: binding.Server.Host, Server: binding.Server.ID,
		Socket: binding.Server.Socket, ServerPID: binding.Server.PID, ServerIncarnation: binding.Server.StartTime,
	}
}

// BindingRefusalKey is native Key::new: a binding the caller's pane locator
// selected.
func BindingRefusalKey(harness core.DriverName, session string, runtimePID *uint32, binding core.Binding) CallerRefusalKey {
	return CallerRefusalKey{Harness: string(harness), Session: session, RuntimePID: runtimePID,
		Target: callerRefusalTarget{Binding: refusalPane(binding)}}
}

// CallerCoordinates are an external host's declared caller variables and
// the host's binding IDs, as native caller_digest hashes them. A nil value
// is an unset variable.
type CallerCoordinates struct {
	Host     string
	Env      map[string]*string
	Bindings []core.BindingID
	// Tmux and Pane are the raw TMUX and TMUX_PANE values of a nested caller.
	Tmux, Pane *string
}

// ExternalRefusalKey is native Key::caller: an external caller with no pane
// locator.
func ExternalRefusalKey(harness core.DriverName, session string, runtimePID *uint32, caller CallerCoordinates) CallerRefusalKey {
	return CallerRefusalKey{Harness: string(harness), Session: session, RuntimePID: runtimePID,
		Target: callerRefusalTarget{Caller: &callerRefusalCaller{Host: caller.Host, Coordinates: callerDigest(caller, false)}}}
}

// NestedRefusalKey is native Key::nested: a caller that names tmux and one
// external host, with the tmux pane's binding when it has one.
func NestedRefusalKey(harness core.DriverName, session string, runtimePID *uint32, caller CallerCoordinates, tmux *core.Binding) CallerRefusalKey {
	nested := &callerRefusalNested{Host: caller.Host, Coordinates: callerDigest(caller, true)}
	if tmux != nil {
		nested.Tmux = refusalPane(*tmux)
	}
	return CallerRefusalKey{Harness: string(harness), Session: session, RuntimePID: runtimePID,
		Target: callerRefusalTarget{Nested: nested}}
}

// callerDigest is native caller_digest: SHA-256 over a length-prefixed
// encoding of the host name, each declared variable in sorted order with
// whether it is set and its raw bytes, then the sorted binding IDs; a nested
// digest has its own tag and then TMUX and TMUX_PANE the same way.
func callerDigest(caller CallerCoordinates, nested bool) string {
	hash := sha256.New()
	field := func(value []byte) {
		_ = binary.Write(hash, binary.BigEndian, uint64(len(value)))
		hash.Write(value)
	}
	count := func(n int) {
		var size [8]byte
		binary.BigEndian.PutUint64(size[:], uint64(n))
		field(size[:])
	}
	value := func(value *string) {
		if value == nil {
			field([]byte{0})
			return
		}
		field([]byte{1})
		field([]byte(*value))
	}
	tag := "tmt-caller-coordinates-1"
	if nested {
		tag = "tmt-nested-caller-coordinates-1"
	}
	field([]byte(tag))
	field([]byte(caller.Host))
	names := make([]string, 0, len(caller.Env))
	for name := range caller.Env {
		names = append(names, name)
	}
	slices.Sort(names)
	count(len(names))
	for _, name := range names {
		field([]byte(name))
		value(caller.Env[name])
	}
	ids := slices.Clone(caller.Bindings)
	slices.Sort(ids)
	count(len(ids))
	for _, id := range ids {
		field([]byte(id))
	}
	if nested {
		value(caller.Tmux)
		value(caller.Pane)
	}
	return hex.EncodeToString(hash.Sum(nil))
}

type callerRefusalHint struct {
	Key         CallerRefusalKey `json:"key"`
	RefusedAtMs uint64           `json:"refused_at_ms"`
	Layer       string           `json:"layer"`
}

type callerRefusalDocument struct {
	Version uint8               `json:"version"`
	Entries []callerRefusalHint `json:"entries"`
}

// CallerRefusals is native Refusals: one bounded document in the global
// directory.
type CallerRefusals struct{ path string }

func CallerRefusalsIn(directory string) CallerRefusals {
	return CallerRefusals{path: filepath.Join(directory, callerRefusalsName)}
}

// Lookup returns the layer of a fresh hint for key.
func (r CallerRefusals) Lookup(key CallerRefusalKey, nowMs uint64) (string, bool) {
	document, ok := r.read()
	if !ok {
		return "", false
	}
	for _, entry := range document.Entries {
		if sameRefusalKey(entry.Key, key) && freshRefusal(entry.RefusedAtMs, nowMs) {
			return entry.Layer, true
		}
	}
	return "", false
}

// Remember is native Refusals::remember: best effort, bounded and atomic.
// A lost hint causes another verified attempt, never unverified admission.
func (r CallerRefusals) Remember(key CallerRefusalKey, layer string, nowMs uint64) {
	if len(layer) > 64 {
		return
	}
	var entries []callerRefusalHint
	if document, ok := r.read(); ok {
		entries = document.Entries
	}
	entries = slices.DeleteFunc(entries, func(entry callerRefusalHint) bool {
		return !freshRefusal(entry.RefusedAtMs, nowMs) || sameRefusalKey(entry.Key, key)
	})
	entries = append(entries, callerRefusalHint{Key: key, RefusedAtMs: nowMs, Layer: layer})
	slices.SortStableFunc(entries, func(a, b callerRefusalHint) int {
		switch {
		case a.RefusedAtMs < b.RefusedAtMs:
			return -1
		case a.RefusedAtMs > b.RefusedAtMs:
			return 1
		}
		return 0
	})
	if len(entries) > callerRefusalEntries {
		entries = entries[len(entries)-callerRefusalEntries:]
	}
	body, err := json.Marshal(callerRefusalDocument{Version: callerRefusalVersion, Entries: entries})
	if err != nil || len(body) > callerRefusalBytes {
		return
	}
	// Native private_file::replace creates the directory first.
	if os.MkdirAll(filepath.Dir(r.path), hintDirectoryMode) != nil {
		return
	}
	_ = replacePrivateFile(r.path, body)
}

func (r CallerRefusals) read() (callerRefusalDocument, bool) {
	file, err := sys.OpenReadOnlyNoFollow(r.path)
	if err != nil {
		return callerRefusalDocument{}, false
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return callerRefusalDocument{}, false
	}
	body, err := io.ReadAll(io.LimitReader(file, callerRefusalBytes+1))
	if err != nil || len(body) > callerRefusalBytes {
		return callerRefusalDocument{}, false
	}
	var document callerRefusalDocument
	if json.Unmarshal(body, &document, json.RejectUnknownMembers(true)) != nil ||
		document.Version != callerRefusalVersion || len(document.Entries) > callerRefusalEntries {
		return callerRefusalDocument{}, false
	}
	return document, true
}

func sameRefusalKey(a, b CallerRefusalKey) bool {
	left, err := json.Marshal(a)
	if err != nil {
		return false
	}
	right, err := json.Marshal(b)
	return err == nil && bytes.Equal(left, right)
}

func freshRefusal(refusedAtMs, nowMs uint64) bool {
	return nowMs >= refusedAtMs && nowMs-refusedAtMs < CallerRefusalTTLMs
}

// replacePrivateFile writes body to an owner-only file beside path and
// renames it over path, so a reader sees the old or the new document.
func replacePrivateFile(path string, body []byte) error {
	temp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	name := temp.Name()
	defer func() { _ = os.Remove(name) }()
	if _, err := temp.Write(body); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}
