package page

import (
	"compress/gzip"
	json "encoding/json/v2"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

// People who used a Rust release hold a space.db it wrote. Go opens it with
// that space's owner key and reads the page. Provenance is in
// testdata/rust-store/README.md.
func TestRustWrittenStoreReads(t *testing.T) {
	const page = "b1c8fa4f-83ba-41a4-9163-e2aa65c174a6"
	file, err := os.Open("testdata/rust-store/space.db.gz")
	check(t, err)
	defer file.Close()
	reader, err := gzip.NewReader(file)
	check(t, err)
	data, err := io.ReadAll(reader)
	check(t, err)
	secret, err := os.ReadFile("testdata/rust-store/owner.test-key")
	check(t, err)
	root := t.TempDir()
	check(t, os.Mkdir(filepath.Join(root, "colab"), 0700))
	check(t, os.WriteFile(filepath.Join(root, "colab", "space.db"), data, 0600))
	check(t, os.WriteFile(filepath.Join(root, "colab", "owner.key"), secret, 0600))
	exe, err := os.Executable()
	check(t, err)
	decoder, err := colabdecoder.NewOwner(exe)
	check(t, err)

	// The second pass reads what the first Go open left on disk.
	for range 2 {
		key, err := colabstore.ReadKeyring(root)
		check(t, err)
		store, err := colabstore.Open(t.Context(), root, nil)
		check(t, err)
		check(t, store.RequireCurrentSchema(t.Context()))
		catalog, err := store.Catalog(t.Context(), key)
		check(t, err)
		if catalog.Space != "4rj27jth7xmjxjkbicbr5abfd65ab5rm" || len(catalog.Pages) != 1 || catalog.Pages[0].ID != page ||
			len(catalog.Pages[0].Projects) != 1 || catalog.Pages[0].Projects[0] != "Fixture" {
			t.Fatalf("catalog = %+v", catalog)
		}
		view, err := (&Owner{Store: store, Key: key, Decoder: decoder}).Read(t.Context(), page)
		check(t, err)
		if title := object(view.Content["meta"])["title"]; title != "Renamed recorded page" {
			t.Fatalf("title = %v", title)
		}
		content, err := json.Marshal(view.Content)
		check(t, err)
		if !strings.Contains(string(content), "10000000-0000-4000-8000-000000000001") ||
			!strings.Contains(string(content), "Written by the last Rust release.") {
			t.Fatalf("content = %s", content)
		}
		check(t, store.Close())
		key.Close()
	}
}
