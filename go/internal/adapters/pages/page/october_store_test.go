package page

import (
	"compress/gzip"
	"database/sql"
	json "encoding/json/v2"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

// A space from before the binary object form, whose pages nobody could read
// any more (#8424): as the last Rust release upgraded it, and as Go upgrades it
// itself. Provenance is in testdata/october-store/README.md.
func TestAStoreFromBeforeTheBinaryFormReads(t *testing.T) {
	const combined, plain = "36d3cbb2-38af-4081-8bd6-34ceda57300b", "c832a290-0294-4808-a358-560ad411d6dd"
	for _, recorded := range []string{"space-30", "space-21"} {
		t.Run(recorded, func(t *testing.T) {
			root := t.TempDir()
			check(t, os.Mkdir(filepath.Join(root, "colab"), 0700))
			file, err := os.Open("testdata/october-store/" + recorded + ".db.gz")
			check(t, err)
			defer file.Close()
			reader, err := gzip.NewReader(file)
			check(t, err)
			data, err := io.ReadAll(reader)
			check(t, err)
			check(t, os.WriteFile(filepath.Join(root, "colab", "space.db"), data, 0600))
			secret, err := os.ReadFile("testdata/october-store/owner.test-key")
			check(t, err)
			check(t, os.WriteFile(filepath.Join(root, "colab", "owner.key"), secret, 0600))

			f := openSpace(t, root)
			v, err := f.Read(t.Context(), combined)
			check(t, err)
			content, err := json.Marshal(v.Content)
			check(t, err)
			for _, want := range []string{"Combined October page", "Written in October", "Added after that?"} {
				if !strings.Contains(string(content), want) {
					t.Errorf("%q is not in the page", want)
				}
			}
			// A browser gets the stored objects one by one.
			objects := 0
			for stream := range v.streams {
				scope := colabstore.Stream{Page: combined, ID: stream, Epoch: 1}
				for at := (colabstore.Cursor{}); ; objects++ {
					next, err := f.Store.NamespaceNext(t.Context(), scope, colabstore.Content, at)
					check(t, err)
					if next == nil {
						break
					}
					at = next.Cursor
				}
			}
			if objects != 2 {
				t.Errorf("a browser gets %d objects, want the checkpoint and the edit after it", objects)
			}

			db, err := sql.Open("sqlite", "file:"+filepath.Join(root, "colab", "space.db")+"?mode=rw&_pragma=busy_timeout(5000)")
			check(t, err)
			defer db.Close()
			// What is not the object of its signed hash is still refused.
			_, err = f.Read(t.Context(), plain)
			check(t, err)
			changed, err := db.Exec("UPDATE receipts SET payload=substr(payload,1,length(payload)-1)||X'00' WHERE page=? AND payload IS NOT NULL", plain)
			check(t, err)
			if n, _ := changed.RowsAffected(); n != 1 {
				t.Fatal("no object was damaged", n)
			}
			if _, err = f.Read(t.Context(), plain); !errors.Is(err, colabstore.ErrInvalid) {
				t.Error("a damaged object was read", err)
			}
		})
	}
}
