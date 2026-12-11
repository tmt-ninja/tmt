package workspace

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

func catalogueEntry(index int, captured uint64, panes, agents int, shrink bool) map[string]any {
	return map[string]any{
		"id": fmt.Sprintf("g:%064x", index), "capturedAtMs": captured, "panes": panes, "agents": agents, "shrink": shrink,
	}
}

func catalogueBytes(t *testing.T, protected any, entries ...map[string]any) []byte {
	t.Helper()
	body, err := json.Marshal(map[string]any{"version": 1, "protected": protected, "entries": entries})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

// Matches native workspace/generations.rs v1 legacy-history admission.
func TestCatalogueV1ReadBoundAndExactByteLimit(t *testing.T) {
	var entries []map[string]any
	for i := 1; i <= 35; i++ {
		entries = append(entries, catalogueEntry(i, uint64(i), 20, 10, false))
	}
	body := catalogueBytes(t, nil, entries...)
	body = append(body, bytes.Repeat([]byte{' '}, maxDocumentBytes-len(body))...)
	if result, err := decodeCatalogue(body); err != nil || len(result.Entries) != 35 {
		t.Fatalf("v1 catalogue at native limits: %+v, %v", result, err)
	}
	if _, err := decodeCatalogue(append(body, ' ')); !errors.Is(err, errCatalogue) {
		t.Fatalf("oversized catalogue: %v", err)
	}
	entries = append(entries, catalogueEntry(36, 36, 20, 10, false))
	if _, err := decodeCatalogue(catalogueBytes(t, nil, entries...)); !errors.Is(err, errCatalogue) {
		t.Fatalf("too many v1 entries: %v", err)
	}
}

func TestCataloguePreferredUsesPublicationOrderAndProtectedShrink(t *testing.T) {
	baseline := catalogueEntry(1, 3000, 20, 10, false)
	shrink := catalogueEntry(2, 2000, 1, 1, true)
	layout := catalogueEntry(3, 1000, 1, 0, false)
	result, err := decodeCatalogue(catalogueBytes(t, baseline["id"], baseline, shrink, layout))
	if err != nil {
		t.Fatal(err)
	}
	if preferred, found := result.Preferred(); !found || preferred.ID != baseline["id"] {
		t.Fatalf("preferred after shrink and clock rollback: %+v, %v", preferred, found)
	}
	if explicit, found := result.Find(shrink["id"].(string)); !found || explicit.ID != shrink["id"] || !explicit.Shrink {
		t.Fatalf("explicit shrink was substituted: %+v, %v", explicit, found)
	}
	if _, found := result.Find(fmt.Sprintf("g:%064x", 4)); found {
		t.Fatal("missing generation fell back to a different entry")
	}
	recovered := catalogueEntry(4, 500, 22, 11, false)
	result, err = decodeCatalogue(catalogueBytes(t, baseline["id"], baseline, shrink, layout, recovered))
	if err != nil {
		t.Fatal(err)
	}
	if preferred, found := result.Preferred(); !found || preferred.ID != recovered["id"] {
		t.Fatalf("new publication lost to a later timestamp: %+v, %v", preferred, found)
	}
	result, err = decodeCatalogue(catalogueBytes(t, layout["id"], layout))
	if err != nil {
		t.Fatal(err)
	}
	if _, found := result.Preferred(); found {
		t.Fatal("layout-only history was selected as agent recovery")
	}
}

func TestCatalogueRejectsInconsistentIndex(t *testing.T) {
	entry := catalogueEntry(1, 0, 1, 1, false)
	good := catalogueBytes(t, nil, entry)
	for _, data := range [][]byte{
		catalogueBytes(t, nil),
		catalogueBytes(t, nil, entry, entry),
		catalogueBytes(t, fmt.Sprintf("g:%064x", 2), entry),
		catalogueBytes(t, nil, catalogueEntry(1, 0, 1, 2, false)),
		catalogueBytes(t, nil, catalogueEntry(1, 1<<53, 1, 1, false)),
		[]byte(strings.Replace(string(good), `"shrink":false`, `"shrink":null`, 1)),
		[]byte(strings.Replace(string(good), `"shrink":false`, `"shrink":false,"shrink":false`, 1)),
		[]byte(strings.Replace(string(good), `"version":1`, `"version":1,"extra":1`, 1)),
	} {
		if _, err := decodeCatalogue(data); !errors.Is(err, errCatalogue) {
			t.Errorf("invalid catalogue accepted: %s, %v", data, err)
		}
	}
}

func TestReadCatalogueIsPrivateReadOnlyAndRefusesLinks(t *testing.T) {
	world := t.TempDir()
	root := home.Root{Dir: filepath.Join(world, "absent")}
	socket := filepath.Join(world, "socket")
	if value, err := ReadCatalogue(root, socket); value != nil || err != nil {
		t.Fatalf("absent catalogue: %+v, %v", value, err)
	}
	if _, err := os.Stat(root.Dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("catalogue created its absent root: %v", err)
	}
	workspace := filepath.Join(root.Dir, "workspace")
	store := filepath.Join(workspace, fmt.Sprintf("%x", sha256.Sum256([]byte(socket))))
	if err := os.MkdirAll(store, 0700); err != nil {
		t.Fatal(err)
	}
	if value, err := ReadCatalogue(root, socket); value != nil || err != nil {
		t.Fatalf("legacy store should have no index: %+v, %v", value, err)
	}
	body := catalogueBytes(t, nil, catalogueEntry(1, 0, 1, 1, false))
	index := filepath.Join(store, "generations.json")
	if err := os.WriteFile(index, body, 0600); err != nil {
		t.Fatal(err)
	}
	if value, err := ReadCatalogue(root, socket); err != nil || value == nil || len(value.Entries) != 1 {
		t.Fatalf("private index: %+v, %v", value, err)
	}
	if err := os.Chmod(index, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadCatalogue(root, socket); err == nil {
		t.Fatal("accepted an index readable by other users")
	}
	target := filepath.Join(world, "target.json")
	if err := os.Rename(index, target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, index); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadCatalogue(root, socket); err == nil {
		t.Fatal("followed a symlinked index")
	}
	if err := os.Rename(store, store+"-moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(store+"-moved", store); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadCatalogue(root, socket); err == nil {
		t.Fatal("followed a symlinked socket store")
	}
	if after, err := os.ReadFile(target); err != nil || !bytes.Equal(after, body) {
		t.Fatalf("reader changed protected bytes: %s, %v", after, err)
	}
}
