package workspace

import (
	"encoding/base64"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"github.com/tmt-ninja/tmt/go/internal/adapters/jsondocument"
	"strings"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/adapters/extcmd"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

var errSnapshot = errors.New("Malformed or unsupported workspace snapshot.")

// Snapshot is version 1 recovery content, without live authority.
type Snapshot struct {
	CapturedAtMs uint64            `json:"capturedAtMs"`
	Server       SnapshotServer    `json:"server"`
	Sessions     []SnapshotSession `json:"sessions"`
	Windows      []SnapshotWindow  `json:"windows"`
	Panes        []SnapshotPane    `json:"panes"`
	// Listed says that the release which wrote this also keeps the list of owed
	// members. An older release ignores it.
	Listed bool `json:"listed,omitzero"`
}

type SnapshotServer struct {
	// Host is empty for tmux, else the host whose driver described the server.
	Host    string
	Socket  string
	Process core.ProcessIncarnation
	ID      *string
}

type SnapshotSession struct {
	ID      string         `json:"id"`
	Name    string         `json:"name"`
	Windows []SnapshotLink `json:"windows"`
}

type SnapshotLink struct {
	Index  uint64 `json:"index"`
	Window string `json:"window"`
	Active bool   `json:"active"`
}

type SnapshotWindow struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Layout        string `json:"layout"`
	VisibleLayout string `json:"visibleLayout"`
	Width         uint64 `json:"width"`
	Height        uint64 `json:"height"`
	ActivePane    string `json:"activePane"`
}

type SnapshotPane struct {
	ID       string            `json:"id"`
	Window   string            `json:"window"`
	Index    uint64            `json:"index"`
	Left     uint64            `json:"left"`
	Top      uint64            `json:"top"`
	Width    uint64            `json:"width"`
	Height   uint64            `json:"height"`
	Cwd      string            `json:"cwd"`
	Identity *SnapshotIdentity `json:"identity"`
	Command  *SnapshotCommand  `json:"command"`
	// StandsFor is the saved pane that a restore opened this one for.
	StandsFor string `json:"standsFor,omitzero"`
	// LeftBy is the member who had this pane and opens elsewhere, or was taken
	// out. It is worked out at a restore and not saved.
	LeftBy string `json:"-"`
	// Native is the pane ID of a host other than tmux.
	Native string `json:"native,omitzero"`
}

type SnapshotIdentity struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Lifetime string  `json:"lifetime"`
	Binding  string  `json:"binding"`
	Harness  *string `json:"harness"`
	Session  *string `json:"session"`
	Mode     *string `json:"mode"`
	Channel  *bool   `json:"channel"`
	// Unverified says what the pane could not prove when this member was saved
	// from the record alone. A release that does not know it ignores it.
	Unverified *string `json:"unverified,omitempty"`
	// Ended says that the member's agent had ended before this save.
	Ended    bool `json:"ended,omitzero"`
	Headless bool `json:"headless,omitzero"`
}

type SnapshotCommand struct {
	Argv  []string
	Owner core.ProcessIncarnation
}

type snapshotProcessWire struct {
	PID           uint64 `json:"pid"`
	StartIdentity string `json:"start"`
}

func (s SnapshotServer) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Host    string              `json:"host,omitzero"`
		Socket  string              `json:"socket"`
		Process snapshotProcessWire `json:"process"`
		ID      *string             `json:"id"`
	}{s.Host, s.Socket, snapshotProcessWire(s.Process), s.ID})
}

func (c SnapshotCommand) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Argv  []string            `json:"argv"`
		Owner snapshotProcessWire `json:"owner"`
	}{c.Argv, snapshotProcessWire(c.Owner)})
}

// EncodeSnapshot emits the native compact v1 document. It shares the same
// bounds and topology checks as acquisition.
func EncodeSnapshot(snapshot Snapshot) ([]byte, error) {
	bytes, err := json.Marshal(struct {
		Version uint64 `json:"version"`
		Snapshot
	}{Version: 1, Snapshot: snapshot})
	if err != nil {
		return nil, err
	}
	if _, err := DecodeSnapshot(bytes); err != nil {
		return nil, err
	}
	return bytes, nil
}

type snapshotObject map[string]jsontext.Value

type snapshotDecoder struct{ invalid bool }

func (d *snapshotDecoder) check(ok bool) {
	d.invalid = d.invalid || !ok
}

func (d *snapshotDecoder) object(value jsontext.Value) snapshotObject {
	var fields snapshotObject
	d.check(value.Kind() == '{' && json.Unmarshal(value, &fields) == nil)
	return fields
}

func (d *snapshotDecoder) text(value jsontext.Value) string {
	var result string
	d.check(value.Kind() == '"' && json.Unmarshal(value, &result) == nil &&
		len(result) <= 32*1024 && !strings.ContainsRune(result, '\x00'))
	return result
}

func (d *snapshotDecoder) number(value jsontext.Value) uint64 {
	var result uint64
	d.check(value.Kind() == '0' && json.Unmarshal(value, &result) == nil && core.ValidJSSafeInteger(result))
	return result
}

func (d *snapshotDecoder) boolean(value jsontext.Value) bool {
	var result bool
	d.check((value.Kind() == 't' || value.Kind() == 'f') && json.Unmarshal(value, &result) == nil)
	return result
}

func snapshotNullable[T any](value jsontext.Value, decode func(jsontext.Value) T) *T {
	if value.Kind() == 'n' {
		return nil
	}
	result := decode(value)
	return &result
}

func snapshotList[T any](d *snapshotDecoder, value jsontext.Value, decode func(jsontext.Value) T) []T {
	var elements []jsontext.Value
	if value.Kind() != '[' || json.Unmarshal(value, &elements) != nil || len(elements) > maxPanes {
		d.invalid = true
		return nil
	}
	result := make([]T, 0, len(elements))
	for _, element := range elements {
		result = append(result, decode(element))
	}
	return result
}

func (d *snapshotDecoder) process(value jsontext.Value) core.ProcessIncarnation {
	obj := d.object(value)
	pid, start := d.number(obj["pid"]), d.text(obj["start"])
	process := core.ProcessIncarnation{PID: pid, StartIdentity: start}
	d.check(validSnapshotProcess(process))
	return process
}

func validSnapshotProcess(process core.ProcessIncarnation) bool {
	start := process.StartIdentity
	return process.PID > 0 && core.ValidJSSafeInteger(process.PID) && len(start) <= 256 &&
		strings.TrimSpace(start) != "" && !strings.ContainsFunc(start, unicode.IsControl)
}

func (d *snapshotDecoder) identity(value jsontext.Value) SnapshotIdentity {
	obj := d.object(value)
	var unverified *string
	if reason, found := obj["unverified"]; found {
		unverified = snapshotNullable(reason, d.text)
	}
	ended := false
	if value, found := obj["ended"]; found {
		ended = d.boolean(value)
	}
	headless := false
	if value, found := obj["headless"]; found {
		headless = d.boolean(value)
	}
	return SnapshotIdentity{
		Headless:   headless,
		Unverified: unverified, Ended: ended,
		ID: d.text(obj["id"]), Name: d.text(obj["name"]), Lifetime: d.text(obj["lifetime"]), Binding: d.text(obj["binding"]),
		Harness: snapshotNullable(obj["harness"], d.text), Session: snapshotNullable(obj["session"], d.text),
		Mode: snapshotNullable(obj["mode"], d.text), Channel: snapshotNullable(obj["channel"], d.boolean),
	}
}

func (d *snapshotDecoder) command(value jsontext.Value) SnapshotCommand {
	obj := d.object(value)
	argv := snapshotList(d, obj["argv"], d.text)
	// The v1 document stores the literal native command name independently of
	// the executable chosen by a later restore.
	d.check(len(argv) >= 2 && argv[0] == "tmt" && extcmd.ValidName(argv[1]))
	return SnapshotCommand{Argv: argv, Owner: d.process(obj["owner"])}
}

// editableDocument is native json_document::parse in front of a typed decode
// (workspace/wire.rs:99, :137, :243, generations.rs:62, capture.rs:67): a
// number means what JavaScript makes of it, so a whole value written 1.0 or
// 1e3 reads as that integer and a value outside binary64 reads as null.
func editableDocument(data []byte, invalid error) ([]byte, error) {
	normalized, err := jsondocument.Normalize(data)
	if err != nil {
		return nil, invalid
	}
	return normalized, nil
}

func decodeSnapshotCommandMarker(value string) *SnapshotCommand {
	if value == "" || len(value) > 48*1024 || strings.ContainsAny(value, "\r\n") {
		return nil
	}
	body, err := base64.RawURLEncoding.Strict().DecodeString(value)
	if err != nil {
		return nil
	}
	if body, err = editableDocument(body, errSnapshot); err != nil {
		return nil
	}
	var d snapshotDecoder
	command := d.command(body)
	if d.invalid {
		return nil
	}
	return &command
}

// DecodeSnapshot validates the native v1 wire and linked topology. It retains
// literal argv and never resolves a command, socket or provider.
func DecodeSnapshot(data []byte) (Snapshot, error) {
	if len(data) > maxDocumentBytes {
		return Snapshot{}, errSnapshot
	}
	data, err := editableDocument(data, errSnapshot)
	if err != nil {
		return Snapshot{}, err
	}
	var d snapshotDecoder
	doc := d.object(data)
	d.check(d.number(doc["version"]) == 1)
	server := d.object(doc["server"])
	host := ""
	if value, found := server["host"]; found {
		host = d.text(value)
	}
	snapshot := Snapshot{
		CapturedAtMs: d.number(doc["capturedAtMs"]),
		Server: SnapshotServer{Host: host, Socket: d.text(server["socket"]), Process: d.process(server["process"]),
			ID: snapshotNullable(server["id"], d.text)},
		Sessions: snapshotList(&d, doc["sessions"], func(value jsontext.Value) SnapshotSession {
			obj := d.object(value)
			return SnapshotSession{ID: d.text(obj["id"]), Name: d.text(obj["name"]),
				Windows: snapshotList(&d, obj["windows"], func(value jsontext.Value) SnapshotLink {
					link := d.object(value)
					return SnapshotLink{Index: d.number(link["index"]), Window: d.text(link["window"]), Active: d.boolean(link["active"])}
				})}
		}),
		Windows: snapshotList(&d, doc["windows"], func(value jsontext.Value) SnapshotWindow {
			obj := d.object(value)
			return SnapshotWindow{ID: d.text(obj["id"]), Name: d.text(obj["name"]), Layout: d.text(obj["layout"]),
				VisibleLayout: d.text(obj["visibleLayout"]), Width: d.number(obj["width"]), Height: d.number(obj["height"]),
				ActivePane: d.text(obj["activePane"])}
		}),
		Panes: snapshotList(&d, doc["panes"], func(value jsontext.Value) SnapshotPane {
			obj := d.object(value)
			standsFor := ""
			if value, found := obj["standsFor"]; found {
				standsFor = d.text(value)
			}
			native := ""
			if value, found := obj["native"]; found {
				native = d.text(value)
			}
			return SnapshotPane{StandsFor: standsFor, Native: native, ID: d.text(obj["id"]), Window: d.text(obj["window"]), Index: d.number(obj["index"]),
				Left: d.number(obj["left"]), Top: d.number(obj["top"]), Width: d.number(obj["width"]), Height: d.number(obj["height"]),
				Cwd: d.text(obj["cwd"]), Identity: snapshotNullable(obj["identity"], d.identity),
				Command: snapshotNullable(obj["command"], d.command)}
		}),
	}
	if value, found := doc["listed"]; found {
		snapshot.Listed = d.boolean(value)
	}
	if d.invalid || !snapshot.consistent() {
		return Snapshot{}, errSnapshot
	}
	return snapshot, nil
}

func (s Snapshot) consistent() bool {
	if s.Server.Socket == "" || len(s.Sessions) == 0 || len(s.Panes) == 0 ||
		s.Server.Host == "" && s.Server.ID != nil && !core.IsCanonicalIdentityID(strings.ToLower(*s.Server.ID)) {
		return false
	}
	windows := make(map[string]SnapshotWindow, len(s.Windows))
	for _, window := range s.Windows {
		windows[window.ID] = window
	}
	panes := make(map[string]SnapshotPane, len(s.Panes))
	for _, pane := range s.Panes {
		if _, found := windows[pane.Window]; !found || pane.Cwd == "" || pane.Width == 0 || pane.Height == 0 {
			return false
		}
		panes[pane.ID] = pane
	}
	if len(windows) != len(s.Windows) || len(panes) != len(s.Panes) {
		return false
	}
	for _, window := range s.Windows {
		active, found := panes[window.ActivePane]
		if !found || active.Window != window.ID || window.Layout == "" || window.Width == 0 || window.Height == 0 {
			return false
		}
	}
	sessions := make(map[string]struct{}, len(s.Sessions))
	for _, session := range s.Sessions {
		sessions[session.ID] = struct{}{}
		indexes := make(map[uint64]struct{}, len(session.Windows))
		active := 0
		for _, link := range session.Windows {
			if _, found := windows[link.Window]; !found {
				return false
			}
			indexes[link.Index] = struct{}{}
			if link.Active {
				active++
			}
		}
		if active != 1 || len(indexes) != len(session.Windows) {
			return false
		}
	}
	return len(sessions) == len(s.Sessions)
}

func (s Snapshot) agentCount() int {
	ids := make(map[string]struct{})
	for _, pane := range s.Panes {
		if pane.Identity != nil {
			ids[pane.Identity.ID] = struct{}{}
		}
	}
	return len(ids)
}
