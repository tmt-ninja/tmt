package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

var ErrSnapshotChanged = errors.New("The workspace snapshot changed; preview it again before restoring.")
var ErrInvalidSelector = errors.New("Invalid workspace snapshot selection.")

// Document pins the exact bytes used to decode and choose this recovery input.
type Document struct {
	Snapshot             Snapshot
	Bytes                []byte
	Digest               string
	Generation           *Generation
	Baseline             *Generation
	Protected            bool
	RequiresConfirmation bool
	// Unreadable is the preferred generation, when this one stands in for it.
	Unreadable *Generation
	// IndexRebuilt says that the index is damaged, so the saved files alone
	// led to this one.
	IndexRebuilt bool
	// Rest says that this holds only windows of members that the opened
	// generation lacks. They join the session of their name.
	Rest bool
	// PlainOf is the generation of a rest without members: windows that only
	// that newest one holds. Each is opened once.
	PlainOf string
}

// Acquire reads the index and selected document under one directory descriptor.
// An empty selector chooses the native default used for preview, which can
// include a layout-only snapshot. Restore must admit layout and host separately.
// The bytes, their digest and the consent are those of the file; the members of
// panes saved without a name come from the store.
func Acquire(root home.Root, socket, selector, expect string) (Document, error) {
	document, err := acquire(root, socket, selector, expect)
	if err == nil {
		// Without the store the file is all there is; restore reads the store
		// again and reports it.
		_, _ = document.Snapshot.nameRecordedPanes(root)
		if selector == "" {
			document.leaveOutTakenMembers(root, socket)
		}
	}
	return document, err
}

func acquire(root home.Root, socket, selector, expect string) (Document, error) {
	generation := strings.HasPrefix(selector, "g:")
	if selector != "" && !(generation && validGenerationID(selector) || validSnapshotName(selector)) ||
		expect != "" && !validGenerationID("g:"+expect) {
		return Document{}, ErrInvalidSelector
	}
	store, err := openSocketStore(root, socket)
	if err != nil {
		return Document{}, err
	}
	defer store.Close()

	if selector != "" && !generation {
		document, err := acquireSnapshot(store, socket, "saved-"+selector+".json")
		if err != nil {
			return Document{}, err
		}
		if expect != "" && document.Digest != expect {
			return Document{}, ErrSnapshotChanged
		}
		catalogue, err := readCatalogue(store)
		if err != nil {
			return Document{}, err
		}
		setBaseline(&document, catalogue, expect != "")
		return document, nil
	}

	catalogue, err := readCatalogue(store)
	if err != nil {
		return Document{}, err
	}
	var document Document
	if catalogue != nil {
		read := func(entry Generation) (Document, error) { return acquireGeneration(store, socket, catalogue, entry) }
		if selector != "" {
			selected, found := catalogue.Find(selector)
			if !found {
				return Document{}, fs.ErrNotExist
			}
			document, err = read(selected)
		} else {
			var unreadable *Generation
			document, unreadable, err = acquireDefault(*catalogue, read)
			document.Unreadable = unreadable
			if newest, found := catalogue.newestWithAgents(); err == nil && unreadable == nil && found && document.Generation.ID != newest.ID {
				// The protected workspace is the better start only for a server that
				// is gone. On the same one the person has changed it since.
				if later, readErr := read(newest); readErr == nil && sameSnapshotServer(later.Snapshot.Server, document.Snapshot.Server) {
					document = later
				}
			}
		}
	} else if selector != "" {
		return Document{}, fs.ErrNotExist
	} else {
		document, err = acquireSnapshot(store, socket, "latest.json")
	}
	if err != nil {
		return Document{}, err
	}
	if expect != "" && document.Digest != expect {
		return Document{}, ErrSnapshotChanged
	}
	// Without a selector nobody is left out: the list of owed members adds
	// whoever this generation lacks.
	setBaseline(&document, catalogue, selector == "" || expect != "")
	return document, nil
}

// nameRecordedPanes gives a pane that was saved without a name the member whose
// binding is for exactly this pane, and counts them. An older release saved the
// pane of a running member as an empty shell when the pane did not prove it.
// Taking a member out of its pane deletes the binding, so nobody is started
// against a wish.
func (s *Snapshot) nameRecordedPanes(root home.Root) (found int, _ error) {
	named := make(map[string]bool)
	unnamed := false
	for _, pane := range s.Panes {
		if pane.Identity != nil {
			named[pane.Identity.ID] = true
		} else if pane.Command == nil {
			unnamed = true
		}
	}
	if !unnamed || s.Server.Host != "" || s.Server.ID == nil || *s.Server.ID == "" {
		return 0, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), identityReadWithin)
	defer cancel()
	rows, err := storage.ReadWorkspaceSocket(ctx, root, s.Server.Socket)
	if err != nil {
		return 0, err
	}
	recorded := membersOfServer(s.Server, rows)
	for i := range s.Panes {
		members := recorded[s.Panes[i].ID]
		if len(members) != 1 || s.Panes[i].Identity != nil || s.Panes[i].Command != nil || named[string(members[0].Identity.ID)] {
			continue
		}
		identity, reason := snapshotRecordedIdentity(members[0]), paneUnnamed
		identity.Unverified = &reason
		s.Panes[i].Identity = &identity
		found++
	}
	return found, nil
}

// paneUnnamed is why a member of a saved pane was found from its record.
const paneUnnamed = "pane_unnamed"

// membersOfServer lists the members recorded in each pane of this one run of the
// server. Its ID is random and ends with the server, which also never gives a
// pane ID out twice.
func membersOfServer(server SnapshotServer, rows []storage.WorkspaceIdentity) map[string][]storage.WorkspaceIdentity {
	panes := make(map[string][]storage.WorkspaceIdentity)
	for _, row := range rows {
		if binding := row.Binding; binding != nil && binding.IdentityID == row.Identity.ID && binding.Server.Host == "tmux" &&
			binding.Server.Socket == server.Socket && binding.Server.ID == *server.ID && binding.Server.PID == server.Process.PID {
			panes[binding.PaneID] = append(panes[binding.PaneID], row)
		}
	}
	return panes
}

func acquireGeneration(store *os.File, socket string, catalogue *Catalogue, entry Generation) (Document, error) {
	document, err := acquireSnapshot(store, socket, "auto-"+entry.ID[2:]+".json")
	if err != nil {
		return Document{}, err
	}
	if entry.ID != "g:"+document.Digest || entry.CapturedAtMs != document.Snapshot.CapturedAtMs ||
		int(entry.Panes) != len(document.Snapshot.Panes) || int(entry.Agents) != document.Snapshot.agentCount() {
		return Document{}, errCatalogue
	}
	document.Generation = &entry
	document.Protected = catalogue.Protected != nil && *catalogue.Protected == entry.ID
	return document, nil
}

func acquireSnapshot(store *os.File, socket, filename string) (Document, error) {
	bytes, err := readPrivateDocument(store, filename, errSnapshot)
	if err != nil {
		return Document{}, err
	}
	snapshot, err := DecodeSnapshot(bytes)
	if err != nil {
		return Document{}, err
	}
	// Recorded-store discovery starts with an unknown socket; the caller
	// must verify the decoded socket against the selected directory key.
	if socket != "" && snapshot.Server.address() != socket {
		return Document{}, errSnapshot
	}
	return Document{Snapshot: snapshot, Bytes: bytes, Digest: digestHex(bytes)}, nil
}

func setBaseline(document *Document, catalogue *Catalogue, confirmed bool) {
	document.IndexRebuilt = catalogue != nil && catalogue.Rebuilt
	if catalogue == nil || catalogue.Protected == nil {
		return
	}
	protected, found := catalogue.Find(*catalogue.Protected)
	if found && (document.Unreadable == nil || document.Unreadable.ID != protected.ID) {
		document.Baseline = &protected
		document.RequiresConfirmation = !confirmed && (len(document.Snapshot.Panes) < int(protected.Panes) ||
			document.Snapshot.agentCount() < int(protected.Agents))
	}
}

func digestHex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Counts is native WorkspaceSnapshot panes.len() and agent_count().
func (d Document) Counts() (panes, agents int) {
	return len(d.Snapshot.Panes), d.Snapshot.agentCount()
}

// ValidSnapshotName is native SnapshotName::from_str.
func ValidSnapshotName(name string) bool { return validSnapshotName(name) }

// ValidGenerationID is native GenerationId::from_str.
func ValidGenerationID(id string) bool { return validGenerationID(id) }

func validSnapshotName(name string) bool {
	if name == "" || len(name) > 64 || name == "latest" {
		return false
	}
	for index := range len(name) {
		ch := name[index]
		if !(ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || index > 0 && (ch == '_' || ch == '-')) {
			return false
		}
	}
	return true
}
