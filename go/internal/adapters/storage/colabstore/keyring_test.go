package colabstore

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

func TestColabOwnerKeyMatchesCommittedManagementVector(t *testing.T) {
	var vector struct {
		OwnerSeed, Space, MemberID, SigningPublic, EncryptionPublic string
	}
	raw, err := os.ReadFile("../../../../../extensions/tmt-colab/contracts/vectors/management-key-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &vector); err != nil {
		t.Fatal(err)
	}
	seed, err := hex.DecodeString(vector.OwnerSeed)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	dir := filepath.Join(root, "colab")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(dir, ownerKeyName)
	if err := os.WriteFile(name, seed, 0600); err != nil {
		t.Fatal(err)
	}
	key, err := ReadKeyring(root)
	if err != nil {
		t.Fatal(err)
	}
	defer key.Close()
	member, err := key.ManagementMember()
	if err != nil || key.SpaceID() != vector.Space || member.ID != vector.MemberID ||
		hex.EncodeToString(member.SigningKey[:]) != vector.SigningPublic ||
		hex.EncodeToString(member.EncryptionKey[:]) != vector.EncryptionPublic {
		t.Fatalf("management identity differs from the committed oracle: %v", err)
	}
	tooLong := append(seed, 0)
	if err := os.WriteFile(name, tooLong, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadKeyring(root); !errors.Is(err, ErrInvalidOwnerKey) {
		t.Fatalf("invalid key was admitted: %v", err)
	}
	if got := storeBytes(t, name); string(got) != string(tooLong) {
		t.Fatal("read replaced the invalid key")
	}
}

func TestColabServeFlockRefusesAnotherOwner(t *testing.T) {
	root := t.TempDir()
	first, err := AcquireServeLock(root)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := AcquireServeLock(root)
	if second != nil {
		second.Close()
	}
	if !errors.Is(err, ErrAlreadyServing) {
		t.Fatalf("second serve lock: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := AcquireServeLock(root)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
}

func TestColabKeyPublicationCleansOnlyReservedStagingAndKeepsOwner(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "colab")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(dir, ".owner-0123456789abcdef0123456789abcdef")
	// A case-insensitive filesystem (macOS APFS) cannot hold a case variant
	// beside the staging name; TestColabKeyPublicationKeepsACaseVariantOfTheStagingName
	// covers it there.
	other := filepath.Join(dir, ".owner-note")
	if caseSensitive(t, dir) {
		other = filepath.Join(dir, ".owner-0123456789abcdeF0123456789abcdef")
	}
	for _, path := range []string{stage, other} {
		if err := os.WriteFile(path, []byte{1}, 0600); err != nil {
			t.Fatal(err)
		}
	}
	key, err := OpenKeyring(root)
	if err != nil {
		t.Fatal(err)
	}
	defer key.Close()
	if _, err := os.Lstat(stage); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("reserved staging entry remained: %v", err)
	}
	if _, err := os.Lstat(other); err != nil {
		t.Fatalf("non-reserved entry changed: %v", err)
	}
	owner := filepath.Join(dir, ownerKeyName)
	info, err := os.Lstat(owner)
	if err != nil || info.Size() != 32 || info.Mode().Perm() != 0600 {
		t.Fatalf("created key is not a private seed: %v, %v", info, err)
	}
	again, err := OpenKeyring(root)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if key.OwnerPublic() != again.OwnerPublic() || key.SpaceID() != again.SpaceID() {
		t.Fatal("reopen replaced the owner key")
	}
}

// TestColabKeyPublicationKeepsACaseVariantOfTheStagingName runs on every
// filesystem: cleanup matches the name the directory lists byte for byte and
// unlinks that exact entry in the open directory, so a file whose name only
// case-folds to a reserved staging name is never removed, even where the
// filesystem would resolve the lowercase spelling to it.
func TestColabKeyPublicationKeepsACaseVariantOfTheStagingName(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "colab")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	variant := filepath.Join(dir, ".owner-0123456789ABCDEF0123456789abcdef")
	if err := os.WriteFile(variant, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	key, err := OpenKeyring(root)
	if err != nil {
		t.Fatal(err)
	}
	defer key.Close()
	if text, err := os.ReadFile(variant); err != nil || string(text) != "keep" {
		t.Fatalf("case-variant sibling changed: %q, %v", text, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, entry := range entries {
		found = found || entry.Name() == filepath.Base(variant)
	}
	if !found {
		t.Fatalf("the listing lost the case-variant name: %v", entries)
	}
}

// caseSensitive reports whether dir tells two names apart by case alone.
func caseSensitive(t *testing.T, dir string) bool {
	t.Helper()
	probe := filepath.Join(dir, "case-probe")
	if err := os.WriteFile(probe, nil, 0600); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(probe)
	_, err := os.Lstat(filepath.Join(dir, "CASE-PROBE"))
	return errors.Is(err, os.ErrNotExist)
}

func TestVerifiedMembershipStillChecksEveryRowAndPinnedHead(t *testing.T) {
	s, _ := fixtureStore(t)
	ctx := t.Context()
	key := &Keyring{}
	key.owner = colabmodel.SigningPublicKey(key.seed)
	var err error
	key.space, err = colabmodel.SpaceID(key.owner)
	if err != nil {
		t.Fatal(err)
	}
	defer key.Close()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	a, err := bootstrap(ctx, tx, key, colabmodel.SpaceScopePage)
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		"UPDATE membership_log SET envelope=x'00'",
		"UPDATE membership_log SET hash=zeroblob(32)",
		"UPDATE membership_log SET revision='00000000000000000002'",
		"UPDATE owner_state SET hash=zeroblob(32)",
		"DELETE FROM membership_log",
	} {
		if _, err = tx.ExecContext(ctx, "SAVEPOINT original"); err != nil {
			t.Fatal(err)
		}
		if _, err = tx.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
		if _, err = readLog(ctx, tx, key, colabmodel.SpaceScopePage); err == nil {
			t.Fatal("accepted", query)
		}
		if _, err = tx.ExecContext(ctx, "ROLLBACK TO original; RELEASE original"); err != nil {
			t.Fatal(err)
		}
		restored, err := readLog(ctx, tx, key, colabmodel.SpaceScopePage)
		if err != nil || restored.Head != a.Head {
			t.Fatal(query, err)
		}
	}
}

func TestDeletionAuditRequiresMatchingSignedRevision(t *testing.T) {
	s, _ := fixtureStore(t)
	ctx := t.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "INSERT INTO page_deletions(page,revision,at_ms,actor_kind,actor) VALUES('page',9,1234,'cli','editor')"); err != nil {
		t.Fatal(err)
	}
	if got, err := readDeletions(ctx, tx, nil); err != nil || got == nil || len(got) != 0 {
		t.Fatal("unsigned deletion", got, err)
	}
	for _, d := range []colabmodel.Deletion{{PageID: "legacy", Revision: "2"}, {PageID: "page", Revision: "8"}} {
		got, err := readDeletions(ctx, tx, []colabmodel.Deletion{d})
		if err != nil || len(got) != 1 || got[0].Deletion != d || got[0].At != nil || got[0].By != nil {
			t.Fatal("unrelated audit", got, err)
		}
	}
}
