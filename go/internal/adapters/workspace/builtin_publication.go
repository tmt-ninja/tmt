package workspace

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/config"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// publishBuiltinEvent serializes acquisition and capture before committing any
// generation. An existing launcher root supplies the authority for the store.
func publishBuiltinEvent(ctx context.Context, root home.Root, capture func(context.Context) (BuiltinSnapshot, error)) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, CaptureBudget)
	defer cancel()
	enabled, err := config.WorkspaceCaptureEnabled(root)
	if err != nil || !enabled {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := ensureBuiltinStore(root); err != nil {
		return false, err
	}
	store, err := openPublicationKey(root, builtinStoreKey)
	if errors.Is(err, ErrSnapshotBusy) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer store.close()
	latest, baseline, catalogue, err := store.builtinPrevious()
	if err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	snapshot, err := capture(ctx)
	if err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return store.commitBuiltin(snapshot, latest, baseline, catalogue)
}

func ensureBuiltinStore(root home.Root) error {
	base, err := os.OpenRoot(root.Dir)
	if err != nil {
		return err
	}
	defer base.Close()
	if err := base.Mkdir("workspace", 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	parent, err := base.Open(".")
	if err != nil {
		return err
	}
	defer parent.Close()
	pinned, err := openPrivateDirectory(parent, "workspace")
	if err != nil {
		return err
	}
	defer pinned.Close()
	workspace, err := base.OpenRoot("workspace")
	if err != nil {
		return err
	}
	defer workspace.Close()
	original, err := pinned.Stat()
	if err != nil {
		return err
	}
	current, err := workspace.Stat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(original, current) {
		return errPrivateDirectory
	}
	if err := workspace.Mkdir(builtinStoreKey, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return nil
}

func (s *publicationStore) builtinPrevious() (latest, baseline *BuiltinDocument, catalogue *Catalogue, err error) {
	legacy, err := readBuiltinDocument(s.directory, "latest.json")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil, err
	}
	if err == nil {
		latest = &legacy
	}
	catalogue, err = readCatalogue(s.directory)
	if err != nil || catalogue == nil {
		return latest, latest, catalogue, err
	}
	if err := s.verifyRetainedFiles(catalogue); err != nil {
		return nil, nil, nil, err
	}
	last := catalogue.Entries[len(catalogue.Entries)-1]
	document, err := readBuiltinSelection(s.directory, "auto-"+last.ID[2:]+".json", catalogue, &last)
	if err != nil {
		return nil, nil, nil, err
	}
	baseline = &document
	if catalogue.Protected != nil && *catalogue.Protected != last.ID {
		entry, _ := catalogue.Find(*catalogue.Protected)
		document, err := readBuiltinSelection(s.directory, "auto-"+entry.ID[2:]+".json", catalogue, &entry)
		if err != nil {
			return nil, nil, nil, err
		}
		baseline = &document
	}
	return &document, baseline, catalogue, nil
}

func (s *publicationStore) commitBuiltin(snapshot BuiltinSnapshot, previous, protected *BuiltinDocument, catalogue *Catalogue) (bool, error) {
	body, err := EncodeBuiltin(snapshot)
	if err != nil {
		return false, err
	}
	if previous != nil {
		sameTime := previous.snapshot
		sameTime.CapturedAtMs = snapshot.CapturedAtMs
		old, err := EncodeBuiltin(sameTime)
		if err != nil || bytes.Equal(body, old) {
			return false, err
		}
	}
	if catalogue == nil {
		catalogue = &Catalogue{}
		if previous != nil {
			entry, err := s.retain(previous.bytes, previous.entry.CapturedAtMs, previous.entry.Panes, previous.entry.Agents)
			if err != nil {
				return false, err
			}
			catalogue.appendJudged(entry, false)
		}
	}
	shrink := false
	if protected != nil {
		snapshot, shrink = snapshot.against(protected.snapshot)
		body, err = EncodeBuiltin(snapshot)
		if err != nil {
			return false, err
		}
	}
	entry, err := s.retain(body, snapshot.CapturedAtMs, len(snapshot.Members), snapshot.agents())
	if err != nil {
		return false, err
	}
	catalogue.appendJudged(entry, shrink)
	return s.commitGeneration(catalogue, body, func(name string) (string, error) {
		document, err := readBuiltinDocument(s.directory, name)
		return document.entry.Digest, err
	})
}

// against preserves the protected set across an unexplained exit. If a new
// member joined after a loss, the protected set grows to include that member.
func (s BuiltinSnapshot) against(baseline BuiltinSnapshot) (BuiltinSnapshot, bool) {
	current := builtinIdentitySet(s.Members)
	missing := slices.ContainsFunc(baseline.Members, func(member BuiltinMember) bool {
		_, found := current[member.Identity.ID]
		return !found
	})
	if !missing {
		return s, false
	}
	held := builtinIdentitySet(baseline.Members)
	members := slices.Clone(baseline.Members)
	for _, member := range s.Members {
		if _, found := held[member.Identity.ID]; !found {
			members = append(members, member)
		}
	}
	if len(members) == len(baseline.Members) {
		return s, true
	}
	slices.SortFunc(members, compareBuiltinMembers)
	s.Members = members
	return s, false
}

func compareBuiltinMembers(a, b BuiltinMember) int {
	if order := strings.Compare(a.Identity.ID, b.Identity.ID); order != 0 {
		return order
	}
	return strings.Compare(a.Identity.Binding, b.Identity.Binding)
}

func builtinIdentitySet(members []BuiltinMember) map[string]struct{} {
	identities := make(map[string]struct{}, len(members))
	for _, member := range members {
		identities[member.Identity.ID] = struct{}{}
	}
	return identities
}
