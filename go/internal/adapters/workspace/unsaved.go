package workspace

import (
	"context"
	"errors"
	"io/fs"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// UnsavedMember is a member that TMT records in a pane, and not as ended, and
// that the snapshot a plain restore opens on its host does not hold.
type UnsavedMember struct {
	Name string `json:"name"`
	Host string `json:"host"`
	// Reason is host_not_saved, no_snapshot, not_in_snapshot or snapshot_unreadable.
	Reason string `json:"reason"`
	// Resumable says that the member has a session to resume by name.
	Resumable bool `json:"resumable"`
}

// Unsaved compares the members TMT knows with the snapshot that a plain
// restore opens on every host. It reads only, and starts and changes nothing.
func Unsaved(ctx context.Context, root home.Root) ([]UnsavedMember, error) {
	records, err := storage.ReadWorkspaceBound(ctx, root)
	if err != nil {
		return nil, err
	}
	type saved struct {
		members map[string]bool
		reason  string
	}
	stores := make(map[string]saved)
	read := func(host, socket string) saved {
		result := saved{members: make(map[string]bool), reason: "not_in_snapshot"}
		var err error
		switch host {
		default:
			var document Document
			if document, err = Acquire(root, ServerAddress(host, socket), "", ""); err == nil {
				for _, pane := range document.Snapshot.Panes {
					if pane.Identity != nil {
						result.members[pane.Identity.ID] = true
					}
				}
			}
		case builtinStoreKey:
			var document BuiltinDocument
			if document, err = AcquireBuiltin(root, ""); err == nil {
				for _, member := range document.snapshot.Members {
					result.members[member.Identity.ID] = true
				}
			}
		}
		// A restore also opens the windows of whoever that snapshot lacks.
		for id := range SavedStore(root, host, socket).Seen {
			result.members[id] = true
		}
		switch {
		case errors.Is(err, fs.ErrNotExist) && host != "tmux" && host != builtinStoreKey:
			result.reason = "host_not_saved" // Its driver may not be able to.
		case errors.Is(err, fs.ErrNotExist):
			result.reason = "no_snapshot"
		case err != nil:
			result.reason = "snapshot_unreadable"
		}
		return result
	}
	missing := []UnsavedMember{}
	for _, record := range records {
		binding := record.Binding
		// "unknown" is a live member too: a resumed agent before its first hook,
		// or a Codex client whose session is not its own.
		if binding == nil || binding.Session.RuntimeState == "ended" {
			continue
		}
		host, socket := binding.Server.Host, binding.Server.Socket
		if host == builtinStoreKey {
			socket = ""
		}
		store, found := stores[host+"\x00"+socket]
		if !found {
			store = read(host, socket)
			stores[host+"\x00"+socket] = store
		}
		if !store.members[string(record.Identity.ID)] {
			missing = append(missing, UnsavedMember{Name: string(record.Identity.Name), Host: host,
				Reason: store.reason, Resumable: record.Remembered != nil})
		}
	}
	slices.SortFunc(missing, func(a, b UnsavedMember) int { return strings.Compare(a.Name, b.Name) })
	return missing, nil
}
