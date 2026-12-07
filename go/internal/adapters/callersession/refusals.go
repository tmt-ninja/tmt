// Package callersession holds native caller-session discovery's private
// state: the expiring refusal hints a later attempt may skip on. A hint
// authorizes no effect.
package callersession

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// The native runtime/caller_refusals.rs constants and file name. The file
// is shared with native on one root, so its bytes match serde_json's.
const (
	TTLMs        = 10 * 60 * 1000
	maxEntries   = 32
	maxBytes     = 64 * 1024
	version      = 2
	RefusalsFile = "caller-session-refusals.json"
)

// Pane is one stored binding's pane and server, as a refusal key holds it.
type Pane struct {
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

func paneOf(binding core.Binding) Pane {
	return Pane{
		Binding: string(binding.ID), Pane: binding.PaneID, PanePID: binding.PanePID,
		PaneIncarnation: binding.PaneIncarnation, Host: binding.Server.Host, Server: binding.Server.ID,
		Socket: binding.Server.Socket, ServerPID: binding.Server.PID, ServerIncarnation: binding.Server.StartTime,
	}
}

type callerTarget struct {
	Host        string `json:"host"`
	Coordinates string `json:"coordinates"`
}

type nestedTarget struct {
	Tmux        *Pane  `json:"tmux"`
	Host        string `json:"host"`
	Coordinates string `json:"coordinates"`
}

// target is native's externally tagged, snake_case Target enum: exactly one
// field is set.
type target struct {
	Binding *Pane         `json:"binding,omitempty"`
	Caller  *callerTarget `json:"caller,omitempty"`
	Nested  *nestedTarget `json:"nested,omitempty"`
}

func (t target) valid() bool {
	set := 0
	for _, present := range []bool{t.Binding != nil, t.Caller != nil, t.Nested != nil} {
		if present {
			set++
		}
	}
	return set == 1
}

// Key is what one refused attempt was scheduled for.
type Key struct {
	Harness    string  `json:"harness"`
	Session    string  `json:"session"`
	RuntimePID *uint32 `json:"runtime_pid"`
	Target     target  `json:"target"`
}

// Coordinates is a caller marker: the provider session and, when the
// provider names it, its runtime process.
type Coordinates struct {
	Session    string
	RuntimePID *uint32
}

// BindingKey is native Key::new: the binding the caller's pane locator
// selected.
func BindingKey(harness string, coordinates Coordinates, binding core.Binding) Key {
	pane := paneOf(binding)
	return Key{Harness: harness, Session: coordinates.Session, RuntimePID: coordinates.RuntimePID,
		Target: target{Binding: &pane}}
}

// HostCaller is an approved external host's name, its declared caller
// variable names and the caller's values for them.
type HostCaller struct {
	Name      string
	CallerEnv []string
	Lookup    func(string) ([]byte, bool)
}

// CallerKey is native Key::caller: an external caller with no pane locator.
func CallerKey(harness string, coordinates Coordinates, host HostCaller, bindingIDs []string) Key {
	return Key{Harness: harness, Session: coordinates.Session, RuntimePID: coordinates.RuntimePID,
		Target: target{Caller: &callerTarget{Host: host.Name, Coordinates: callerDigest(host, bindingIDs, nil)}}}
}

// TmuxCaller is the raw TMUX and TMUX_PANE values of a nested caller.
type TmuxCaller struct {
	Tmux, Pane []byte
	HasTmux    bool
	HasPane    bool
}

// NestedKey is native Key::nested: tmux variables beside one external host.
func NestedKey(harness string, coordinates Coordinates, host HostCaller, tmux *core.Binding, caller TmuxCaller,
	bindingIDs []string,
) Key {
	nested := &nestedTarget{Host: host.Name, Coordinates: callerDigest(host, bindingIDs, &caller)}
	if tmux != nil {
		pane := paneOf(*tmux)
		nested.Tmux = &pane
	}
	return Key{Harness: harness, Session: coordinates.Session, RuntimePID: coordinates.RuntimePID,
		Target: target{Nested: nested}}
}

// callerDigest is native caller_digest: SHA-256 over a length-prefixed
// encoding of a tag, the host name, each declared caller variable (sorted,
// deduplicated) with whether it is set and its raw bytes, the sorted binding
// IDs, and for a nested caller TMUX and TMUX_PANE.
func callerDigest(host HostCaller, bindingIDs []string, nested *TmuxCaller) string {
	hash := sha256.New()
	field := func(value []byte) {
		var size [8]byte
		binary.BigEndian.PutUint64(size[:], uint64(len(value)))
		hash.Write(size[:])
		hash.Write(value)
	}
	count := func(n int) {
		var size [8]byte
		binary.BigEndian.PutUint64(size[:], uint64(n))
		field(size[:])
	}
	value := func(raw []byte, set bool) {
		if !set {
			field([]byte{0})
			return
		}
		field([]byte{1})
		field(raw)
	}
	if nested != nil {
		field([]byte("tmt-nested-caller-coordinates-1"))
	} else {
		field([]byte("tmt-caller-coordinates-1"))
	}
	field([]byte(host.Name))
	names := slices.Clone(host.CallerEnv)
	sort.Strings(names)
	names = slices.Compact(names)
	count(len(names))
	for _, name := range names {
		field([]byte(name))
		var raw []byte
		var set bool
		if host.Lookup != nil {
			raw, set = host.Lookup(name)
		}
		value(raw, set)
	}
	ids := slices.Clone(bindingIDs)
	sort.Strings(ids)
	count(len(ids))
	for _, id := range ids {
		field([]byte(id))
	}
	if nested != nil {
		value(nested.Tmux, nested.HasTmux)
		value(nested.Pane, nested.HasPane)
	}
	return hex.EncodeToString(hash.Sum(nil))
}

type hint struct {
	Key         Key    `json:"key"`
	RefusedAtMs uint64 `json:"refused_at_ms"`
	Layer       string `json:"layer"`
}

type document struct {
	Version uint8  `json:"version"`
	Entries []hint `json:"entries"`
}

// Refusals is native Refusals::in_directory.
type Refusals struct{ path string }

func InDirectory(directory string) Refusals {
	return Refusals{path: filepath.Join(directory, RefusalsFile)}
}

func fresh(refusedAt, now uint64) bool {
	return now >= refusedAt && now-refusedAt < TTLMs
}

// Lookup is the layer of a fresh hint for key, if any.
func (r Refusals) Lookup(key Key, nowMs uint64) (string, bool) {
	doc, ok := r.read()
	if !ok {
		return "", false
	}
	for _, entry := range doc.Entries {
		if keysEqual(entry.Key, key) && fresh(entry.RefusedAtMs, nowMs) {
			return entry.Layer, true
		}
	}
	return "", false
}

// Remember is best effort, bounded and atomic. Concurrent writers may lose a
// hint; that causes another verified attempt, never unverified admission.
func (r Refusals) Remember(key Key, layer string, nowMs uint64) {
	if len(layer) > 64 {
		return
	}
	var entries []hint
	if doc, ok := r.read(); ok {
		entries = doc.Entries
	}
	entries = slices.DeleteFunc(entries, func(entry hint) bool {
		return !fresh(entry.RefusedAtMs, nowMs) || keysEqual(entry.Key, key)
	})
	entries = append(entries, hint{Key: key, RefusedAtMs: nowMs, Layer: layer})
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].RefusedAtMs < entries[j].RefusedAtMs })
	if len(entries) > maxEntries {
		entries = entries[len(entries)-maxEntries:]
	}
	data, err := encode(document{Version: version, Entries: entries})
	if err != nil || len(data) > maxBytes {
		return
	}
	_ = replacePrivate(r.path, data)
}

func (r Refusals) read() (document, bool) {
	file, err := sys.OpenReadOnlyNoFollow(r.path)
	if err != nil {
		return document{}, false
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil || len(data) > maxBytes {
		return document{}, false
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var doc document
	if decoder.Decode(&doc) != nil || decoder.More() || doc.Version != version || len(doc.Entries) > maxEntries {
		return document{}, false
	}
	for _, entry := range doc.Entries {
		if !entry.Key.Target.valid() {
			return document{}, false
		}
	}
	return doc, true
}

func keysEqual(a, b Key) bool {
	left, errLeft := encode(a)
	right, errRight := encode(b)
	return errLeft == nil && errRight == nil && bytes.Equal(left, right)
}

// encode is serde_json's compact form: no HTML escaping, no trailing newline.
func encode(value any) ([]byte, error) {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(out.Bytes(), []byte("\n")), nil
}

// replacePrivate is native private_file::replace: a 0600 create-new stage
// beside the file, synced, then renamed over it.
func replacePrivate(path string, data []byte) error {
	directory, name := filepath.Dir(path), filepath.Base(path)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	staging := filepath.Join(directory, "."+name+"."+strconv.Itoa(os.Getpid())+".tmp")
	file, err := os.OpenFile(staging, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(staging, path)
	}
	if err != nil {
		_ = os.Remove(staging)
		return err
	}
	return nil
}
