package workspace

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/config"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

const builtinStoreKey = "pty"

// BuiltinSnapshot is the native v1 recovery document for built-in members.
type BuiltinSnapshot struct {
	CapturedAtMs uint64          `json:"capturedAtMs"`
	Members      []BuiltinMember `json:"members"`
	// Listed is the same as in a tmux snapshot.
	Listed bool `json:"listed,omitzero"`
}

type BuiltinMember struct {
	Cwd      *string          `json:"cwd"`
	Identity SnapshotIdentity `json:"identity"`
}

func EncodeBuiltin(snapshot BuiltinSnapshot) ([]byte, error) {
	data, err := json.Marshal(struct {
		Version int    `json:"version"`
		Host    string `json:"host"`
		BuiltinSnapshot
	}{Version: 1, Host: builtinStoreKey, BuiltinSnapshot: snapshot}, json.FormatNilSliceAsNull(false))
	if err != nil {
		return nil, err
	}
	if _, err := DecodeBuiltin(data); err != nil {
		return nil, err
	}
	return data, nil
}

func DecodeBuiltin(data []byte) (BuiltinSnapshot, error) {
	if len(data) > maxDocumentBytes {
		return BuiltinSnapshot{}, errSnapshot
	}
	data, err := editableDocument(data, errSnapshot)
	if err != nil {
		return BuiltinSnapshot{}, err
	}
	var decoder snapshotDecoder
	document := decoder.object(data)
	decoder.check(decoder.number(document["version"]) == 1 && decoder.text(document["host"]) == builtinStoreKey)
	captured := decoder.number(document["capturedAtMs"])
	members := snapshotList(&decoder, document["members"], func(value jsontext.Value) BuiltinMember {
		member := decoder.object(value)
		return BuiltinMember{
			Cwd: snapshotNullable(member["cwd"], decoder.text), Identity: decoder.identity(member["identity"]),
		}
	})
	listed := false
	if value, found := document["listed"]; found {
		listed = decoder.boolean(value)
	}
	bindings := make(map[string]bool, len(members))
	for _, member := range members {
		binding := member.Identity.Binding
		decoder.check(!bindings[binding])
		bindings[binding] = true
	}
	if decoder.invalid {
		return BuiltinSnapshot{}, errSnapshot
	}
	return BuiltinSnapshot{CapturedAtMs: captured, Members: members, Listed: listed}, nil
}

func (s BuiltinSnapshot) agents() int {
	ids := make(map[string]struct{}, len(s.Members))
	for _, member := range s.Members {
		ids[member.Identity.ID] = struct{}{}
	}
	return len(ids)
}

// BuiltinDocument pins an exact built-in recovery document and its inventory entry.
type BuiltinDocument struct {
	snapshot BuiltinSnapshot
	bytes    []byte
	entry    SnapshotEntry
	baseline *Generation
	// unreadable is the preferred generation, when this one stands in for it.
	unreadable *Generation
	// rebuilt says that the index is damaged.
	rebuilt bool
}

func readBuiltinDocument(store *os.File, name string) (BuiltinDocument, error) {
	data, err := readPrivateDocument(store, name, errSnapshot)
	if err != nil {
		return BuiltinDocument{}, err
	}
	builtin, err := DecodeBuiltin(data)
	if err != nil {
		return BuiltinDocument{}, err
	}
	return BuiltinDocument{snapshot: builtin, bytes: data, entry: SnapshotEntry{
		Digest: digestHex(data), CapturedAtMs: builtin.CapturedAtMs, Panes: len(builtin.Members), Agents: builtin.agents(),
	}}, nil
}

// InventoryBuiltin reads built-in recovery without initializing storage.
func InventoryBuiltin(root home.Root) ([]SnapshotEntry, error) {
	store, err := openStoreKey(root, builtinStoreKey)
	if errors.Is(err, fs.ErrNotExist) {
		return []SnapshotEntry{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer store.Close()
	return inventoryStore(store, func(name string, catalogue *Catalogue, entry *Generation) (SnapshotEntry, error) {
		doc, err := readBuiltinSelection(store, name, catalogue, entry)
		return doc.entry, err
	})
}

func readBuiltinSelection(store *os.File, name string, catalogue *Catalogue, entry *Generation) (BuiltinDocument, error) {
	doc, err := readBuiltinDocument(store, name)
	if err != nil || entry == nil {
		return doc, err
	}
	if doc.entry.Digest != entry.ID[2:] || doc.entry.CapturedAtMs != entry.CapturedAtMs ||
		doc.entry.Panes != int(entry.Panes) || doc.entry.Agents != int(entry.Agents) {
		return BuiltinDocument{}, errCatalogue
	}
	doc.entry.Generation = &entry.ID
	doc.entry.Shrink = entry.Shrink
	doc.entry.Protected = catalogue.Protected != nil && *catalogue.Protected == entry.ID
	return doc, nil
}

// BuiltinMemberFolder reads a recorded folder for an exact built-in member.
// It prefers the protected baseline, then the newest matching committed
// generation. The caller decides whether the returned folder still exists.
func BuiltinMemberFolder(root home.Root, identity core.IdentityID) (*string, error) {
	enabled, err := config.WorkspaceCaptureEnabled(root)
	if err != nil || !enabled {
		return nil, err
	}
	store, err := openStoreKey(root, builtinStoreKey)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer store.Close()
	catalogue, err := readCatalogue(store)
	if err != nil || catalogue == nil {
		return nil, err
	}
	folder := func(entry Generation) (*string, error) {
		document, err := readBuiltinSelection(store, "auto-"+entry.ID[2:]+".json", catalogue, &entry)
		if err != nil {
			return nil, err
		}
		for _, member := range document.snapshot.Members {
			if member.Identity.ID == string(identity) {
				return member.Cwd, nil
			}
		}
		return nil, nil
	}
	if catalogue.Protected != nil {
		protected, _ := catalogue.Find(*catalogue.Protected)
		if cwd, err := folder(protected); cwd != nil || err != nil {
			return cwd, err
		}
	}
	for _, generation := range slices.Backward(catalogue.Entries) {
		if cwd, err := folder(generation); cwd != nil || err != nil {
			return cwd, err
		}
	}
	return nil, nil
}

// AcquireBuiltin opens a named or committed built-in snapshot without host IO.
func AcquireBuiltin(root home.Root, selector string) (BuiltinDocument, error) {
	return acquireBuiltin(root, selector, "")
}

func acquireBuiltin(root home.Root, selector, expect string) (BuiltinDocument, error) {
	generation := strings.HasPrefix(selector, "g:")
	if selector != "" && !(generation && validGenerationID(selector) || validSnapshotName(selector)) ||
		expect != "" && !validGenerationID("g:"+expect) {
		return BuiltinDocument{}, ErrInvalidSelector
	}
	store, err := openStoreKey(root, builtinStoreKey)
	if err != nil {
		return BuiltinDocument{}, err
	}
	defer store.Close()

	document, catalogue, err := selectBuiltin(store, selector, generation)
	if err != nil {
		return BuiltinDocument{}, err
	}
	if expect != "" && document.entry.Digest != expect {
		return BuiltinDocument{}, ErrSnapshotChanged
	}
	if selector != "" {
		document.entry.Name = &selector
	}
	if selector == "" {
		if owed, _, _ := loadOwed(store, catalogue, builtinOwed); owed.generation != "" {
			document.snapshot, _ = document.snapshot.only(func(id string) bool { return owed.owes(id, false) })
		}
	}
	document.rebuilt = catalogue != nil && catalogue.Rebuilt
	if catalogue != nil && catalogue.Protected != nil {
		baseline, _ := catalogue.Find(*catalogue.Protected)
		if document.unreadable == nil || document.unreadable.ID != baseline.ID {
			document.baseline = &baseline
		}
	}
	return document, nil
}

func selectBuiltin(store *os.File, selector string, generation bool) (BuiltinDocument, *Catalogue, error) {
	if selector != "" && !generation {
		document, err := readBuiltinDocument(store, "saved-"+selector+".json")
		if err != nil {
			return BuiltinDocument{}, nil, err
		}
		catalogue, err := readCatalogue(store)
		return document, catalogue, err
	}
	catalogue, err := readCatalogue(store)
	if err != nil {
		return BuiltinDocument{}, nil, err
	}
	if catalogue == nil {
		if generation {
			return BuiltinDocument{}, nil, fs.ErrNotExist
		}
		document, err := readBuiltinDocument(store, "latest.json")
		return document, nil, err
	}
	read := func(entry Generation) (BuiltinDocument, error) {
		return readBuiltinSelection(store, "auto-"+entry.ID[2:]+".json", catalogue, &entry)
	}
	if generation {
		entry, found := catalogue.Find(selector)
		if !found {
			return BuiltinDocument{}, nil, fs.ErrNotExist
		}
		document, err := read(entry)
		return document, catalogue, err
	}
	document, unreadable, err := acquireDefault(*catalogue, read)
	document.unreadable = unreadable
	return document, catalogue, err
}
