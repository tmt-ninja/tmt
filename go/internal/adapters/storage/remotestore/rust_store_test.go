package remotestore

import (
	"bytes"
	"compress/gzip"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// People who used a Rust release hold a remote.db it wrote. Go opens it and
// keeps the machine, the paired device and its member. Provenance is in
// testdata/rust-store/README.md.
func TestRustWrittenStoreOpens(t *testing.T) {
	file, err := os.Open("testdata/rust-store/remote.db.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	reader, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "remote"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "remote", storeLeaf), data, 0600); err != nil {
		t.Fatal(err)
	}

	const client = "abf3a1e7-af81-4e6c-9953-6437298bc441"
	// The second pass reads what the first Go open left on disk.
	for range 2 {
		store, err := OpenServing(t.Context(), root)
		if err != nil {
			t.Fatal(err)
		}
		machine, err := store.Machine(t.Context())
		if err != nil || machine != (Machine{ID: "36f49823-4b9a-470d-b715-61ea0006b634", RoutePrefix: "/r/vxl3xakje4tzbidh"}) {
			t.Fatalf("machine = %+v, %v", machine, err)
		}
		if port, found, err := store.RememberedPort(t.Context()); err != nil || !found || port != 53556 {
			t.Fatalf("port = %d %t, %v", port, found, err)
		}
		grants, err := store.Grants(t.Context())
		if err != nil || len(grants) != 1 {
			t.Fatalf("grants = %+v, %v", grants, err)
		}
		grant := grants[0]
		key, err := hex.DecodeString("9a302a59daa1f24aedee520ae5ecc961cc0060ef96ad91c6f0a8cb7b3d857883")
		if err != nil {
			t.Fatal(err)
		}
		if grant.ClientID != client || !bytes.Equal(grant.PublicKey[:], key) || grant.Kind != "browser" ||
			grant.Origin != "http://127.0.0.1:53556" || grant.Name != "Recorded device" || grant.Agents != "all" ||
			!slices.Equal(grant.Scopes, []string{"agents.read", "check.read", "results.read", "status.read"}) || grant.Mode != "direct" || grant.IssuedAtMs != 1797593125687 ||
			grant.ExpiresAtMs != nil || grant.Revision != 1 || grant.Disabled {
			t.Fatalf("grant = %+v", grant)
		}
		member, err := store.ResolveMember(t.Context(), client)
		if err != nil || member.RemoteID != machine.ID || member.MemberID != client || member.Role != "user" ||
			member.DisplayName != "Recorded device" || member.SendingEnabled || member.Revision != 1 ||
			member.CreatedAtMs != 1797593125687 || member.RevokedAtMs != nil {
			t.Fatalf("member = %+v, %v", member, err)
		}
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
