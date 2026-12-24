package workspace

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/config"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// publishBuiltinEvent serializes acquisition and capture before committing any
// generation. An existing launcher root supplies the authority for the store.
func publishBuiltinEvent(ctx context.Context, root home.Root, capture func(context.Context) (BuiltinSnapshot, error)) (bool, error) {
	return publishBuiltinGated(ctx, root, nil, capture)
}

// publishBuiltinGated is native publish_gated for the built-in store: admit,
// when given, runs under the publication lock before the previous read.
func publishBuiltinGated(ctx context.Context, root home.Root, admit func(store *publicationStore, due bool) (bool, error),
	capture func(context.Context) (BuiltinSnapshot, error),
) (bool, error) {
	enabled, err := config.WorkspaceCaptureEnabled(root)
	if err != nil || !enabled {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := ensureWorkspaceStore(root, builtinStoreKey); err != nil {
		return false, err
	}
	return captureRounds(ctx, root, builtinStoreKey, admit == nil, func(ctx context.Context, store *publicationStore, due bool) (bool, error) {
		if admit != nil {
			if admitted, err := admit(store, due); err != nil || !admitted {
				return false, err
			}
		}
		latest, catalogue, err := store.builtinPrevious()
		if err != nil {
			return false, err
		}
		if err := ctx.Err(); err != nil {
			return false, err
		}
		ctx, cancel := context.WithTimeout(ctx, CaptureBudget)
		defer cancel()
		snapshot, err := capture(ctx)
		if err != nil {
			return false, err
		}
		if err := ctx.Err(); err != nil {
			return false, err
		}
		return store.commitBuiltin(snapshot, latest, catalogue)
	})
}

// ForgetBuiltinMember advances the existing protected baseline after an
// intentional stop. It never initializes a workspace capture store.
func ForgetBuiltinMember(ctx context.Context, root home.Root, id core.IdentityID, nowMs uint64) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	store, err := waitPublicationKey(ctx, root, builtinStoreKey)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer store.close()
	return store.forgetBuiltinMember(id, nowMs)
}

func (s *publicationStore) forgetBuiltinMember(id core.IdentityID, nowMs uint64) (bool, error) {
	// An explicit stop needs the baseline at once: the reads and refusals
	// of a publication, before anything else. Native reads only the index
	// and the protected generation here (workspace.rs :215-223).
	latest, catalogue, err := s.builtinPrevious()
	if err != nil {
		return false, err
	}
	baseline, err := s.builtinBaseline(latest, catalogue)
	if err != nil || catalogue == nil || catalogue.Protected == nil || baseline == nil {
		return false, err
	}
	snapshot := baseline.snapshot
	members := slices.DeleteFunc(slices.Clone(snapshot.Members), func(member BuiltinMember) bool {
		return member.Identity.ID == string(id)
	})
	if len(members) == len(snapshot.Members) {
		return false, nil
	}
	snapshot.Members, snapshot.CapturedAtMs, snapshot.Listed = members, nowMs, true
	body, err := EncodeBuiltin(snapshot)
	if err != nil {
		return false, err
	}
	entry, err := s.retain(body, snapshot.CapturedAtMs, len(snapshot.Members), snapshot.agents())
	if err != nil {
		return false, err
	}
	owed, _, _ := loadOwed(s.directory, catalogue, builtinOwed)
	catalogue.appendJudged(entry, false)
	published, err := s.commitGeneration(catalogue, body, func(name string) (string, error) {
		document, err := readBuiltinDocument(s.directory, name)
		return document.entry.Digest, err
	})
	if published {
		owed.drop(func(member string) bool { return member == string(id) })
		owed.generation = entry.ID
		err = s.writeOwed(owed.wire(builtinOwed))
	}
	return published, err
}

func (s *publicationStore) builtinPrevious() (latest *BuiltinDocument, catalogue *Catalogue, err error) {
	legacy, err := readBuiltinDocument(s.directory, "latest.json")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, err
	}
	if err == nil {
		latest = &legacy
	}
	catalogue, err = readCatalogue(s.directory)
	if err != nil || catalogue == nil {
		return latest, catalogue, err
	}
	last := catalogue.Entries[len(catalogue.Entries)-1]
	document, err := readBuiltinSelection(s.directory, "auto-"+last.ID[2:]+".json", catalogue, &last)
	if err != nil {
		return nil, nil, err
	}
	return &document, catalogue, nil
}

// builtinBaseline is what native publish_with checks for a publication
// (generations.rs :203-213): every retained file is a private regular file,
// and the protected generation reads back as its index entry. The baseline
// is the protected generation, else the latest; without an index it is the
// legacy document.
func (s *publicationStore) builtinBaseline(latest *BuiltinDocument, catalogue *Catalogue) (*BuiltinDocument, error) {
	if catalogue == nil {
		return latest, nil
	}
	if err := s.verifyRetainedFiles(catalogue); err != nil {
		return nil, err
	}
	last := catalogue.Entries[len(catalogue.Entries)-1]
	if catalogue.Protected != nil && *catalogue.Protected != last.ID {
		entry, _ := catalogue.Find(*catalogue.Protected)
		document, err := readBuiltinSelection(s.directory, "auto-"+entry.ID[2:]+".json", catalogue, &entry)
		if err != nil {
			return nil, err
		}
		return &document, nil
	}
	return latest, nil
}

func (s *publicationStore) commitBuiltin(snapshot BuiltinSnapshot, previous *BuiltinDocument, catalogue *Catalogue) (bool, error) {
	snapshot.Listed = true
	body, err := EncodeBuiltin(snapshot)
	if err != nil {
		return false, err
	}
	if previous != nil {
		sameTime := previous.snapshot
		sameTime.CapturedAtMs, sameTime.Listed = snapshot.CapturedAtMs, true
		old, err := EncodeBuiltin(sameTime)
		if err != nil {
			return false, err
		}
		if bytes.Equal(body, old) {
			repairOwed(s, catalogue, builtinOwed)
			return false, nil
		}
	}
	// Only a changed snapshot's publication checks the retained
	// generations and reads the baseline (native publish_with), so an
	// unchanged capture spends none of its budget on them.
	protected, err := s.builtinBaseline(previous, catalogue)
	if err != nil {
		return false, err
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
	seen := snapshot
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
	owed, _, _ := loadOwed(s.directory, catalogue, builtinOwed)
	catalogue.appendJudged(entry, shrink)
	published, err := s.commitGeneration(catalogue, body, func(name string) (string, error) {
		document, err := readBuiltinDocument(s.directory, name)
		return document.entry.Digest, err
	})
	if published {
		// Only who runs is new; the others keep the time they were last seen.
		owed.take(seen, entry.ID)
		_ = s.writeOwed(owed.wire(builtinOwed))
	}
	return published, err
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
