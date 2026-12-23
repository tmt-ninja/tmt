package workspace

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"strings"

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
}

// Acquire reads the index and selected document under one directory descriptor.
// An empty selector chooses the native default used for preview, which can
// include a layout-only snapshot. Restore must admit layout and host separately.
func Acquire(root home.Root, socket, selector, expect string) (Document, error) {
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
	setBaseline(&document, catalogue, selector != "" && expect != "")
	return document, nil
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
	if socket != "" && snapshot.Server.Socket != socket {
		return Document{}, errSnapshot
	}
	return Document{Snapshot: snapshot, Bytes: bytes, Digest: digestHex(bytes)}, nil
}

func setBaseline(document *Document, catalogue *Catalogue, confirmed bool) {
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
