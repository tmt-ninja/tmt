package colabstore

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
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
	other := filepath.Join(dir, ".owner-0123456789abcdeF0123456789abcdef")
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
