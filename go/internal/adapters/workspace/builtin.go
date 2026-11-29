package workspace

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"io/fs"
	"os"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

const builtinStoreKey = "pty"

// BuiltinSnapshot is the native v1 recovery document for built-in members.
type BuiltinSnapshot struct {
	CapturedAtMs uint64          `json:"capturedAtMs"`
	Members      []BuiltinMember `json:"members"`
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
	bindings := make(map[string]bool, len(members))
	for _, member := range members {
		binding := member.Identity.Binding
		decoder.check(!bindings[binding])
		bindings[binding] = true
	}
	if decoder.invalid {
		return BuiltinSnapshot{}, errSnapshot
	}
	return BuiltinSnapshot{CapturedAtMs: captured, Members: members}, nil
}

func (s BuiltinSnapshot) agents() int {
	ids := make(map[string]struct{}, len(s.Members))
	for _, member := range s.Members {
		ids[member.Identity.ID] = struct{}{}
	}
	return len(ids)
}

type builtinDocument struct {
	bytes []byte
	entry SnapshotEntry
}

func readBuiltinDocument(store *os.File, name string) (builtinDocument, error) {
	data, err := readPrivateDocument(store, name, errSnapshot)
	if err != nil {
		return builtinDocument{}, err
	}
	builtin, err := DecodeBuiltin(data)
	if err != nil {
		return builtinDocument{}, err
	}
	return builtinDocument{bytes: data, entry: SnapshotEntry{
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
		doc, err := readBuiltinDocument(store, name)
		if err != nil {
			return SnapshotEntry{}, err
		}
		if entry != nil {
			if doc.entry.Digest != entry.ID[2:] || doc.entry.CapturedAtMs != entry.CapturedAtMs ||
				doc.entry.Panes != int(entry.Panes) || doc.entry.Agents != int(entry.Agents) {
				return SnapshotEntry{}, errCatalogue
			}
			doc.entry.Generation = &entry.ID
			doc.entry.Shrink = entry.Shrink
			doc.entry.Protected = catalogue.Protected != nil && *catalogue.Protected == entry.ID
		}
		return doc.entry, nil
	})
}
