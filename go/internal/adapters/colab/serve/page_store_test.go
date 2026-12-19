package serve

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
)

// withPageStore turns the page store on for one test, and collects what it
// reports.
func withPageStore(t *testing.T) *[]string {
	t.Helper()
	was := pageowner.ForTests
	var reports []string
	pageowner.ForTests = func(err error) { reports = append(reports, err.Error()) }
	t.Cleanup(func() { pageowner.ForTests = was })
	return &reports
}

func privateRoot(t *testing.T) (root, exe string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	exe, err = os.Executable()
	must(t, err)
	return filepath.Join(base, "data"), exe
}

func blockPage(t *testing.T, s *Server) string {
	t.Helper()
	blocks := object{id(50): object{"type": "paragraph", "parent": "root", "pos": "V", "props": object{}, "text": object{"s": "Words", "marks": []any{}}}}
	must(t, s.owner.Create(t.Context(), id(40), s.local, object{"html": "", "meta": object{"title": "Page", "pageType": "blocks"}, "blocks": blocks}))
	return id(40)
}

func words(t *testing.T, o *page.Owner, id string) string {
	t.Helper()
	v, err := o.Read(t.Context(), id)
	must(t, err)
	return string(wire(t, v.Content["blocks"]))
}

// Without its key the page store stays shut, and Colab goes on with space.db.
func TestAMissingKeyLeavesColabRunning(t *testing.T) {
	reports := withPageStore(t)
	root, exe := privateRoot(t)
	s, err := openOwner(t.Context(), root, exe, false)
	must(t, err)
	page := blockPage(t, s)
	if !strings.Contains(words(t, s.owner, page), "Words") || s.owner.Pages == nil {
		t.Fatal("the page store is not on")
	}
	must(t, s.release())
	keys, err := filepath.Glob(root + ".keys/*.key")
	must(t, err)
	if len(keys) != 1 {
		t.Fatal("no key beside the data folder", keys)
	}
	must(t, os.Remove(keys[0]))
	s, err = openOwner(t.Context(), root, exe, false)
	must(t, err)
	defer s.release()
	if s.owner.Pages != nil || len(*reports) != 1 || !strings.Contains((*reports)[0], keys[0]+") is missing") {
		t.Fatal(*reports)
	}
	if !strings.Contains(words(t, s.owner, page), "Words") {
		t.Fatal("the page is lost")
	}
	if _, err = os.Stat(keys[0]); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a new key was made over existing pages")
	}
}

// Where the key is handed in, Colab does not start without it.
func TestAGivenKeyIsRequired(t *testing.T) {
	withPageStore(t)
	root, exe := privateRoot(t)
	secret := filepath.Join(t.TempDir(), "secret")
	for _, c := range []struct{ path, want string }{
		{secret, "is missing"},
		{filepath.Join(root, "key"), "lies with the data it protects"},
		{filepath.Join(filepath.Dir(root), "key"), "lies with the data it protects"},
	} {
		t.Setenv(pagestore.KeyFileEnv, c.path)
		if s, err := openOwner(t.Context(), root, exe, false); err == nil || !strings.Contains(err.Error(), c.want) {
			if err == nil {
				s.release()
			}
			t.Errorf("%s: %v", c.path, err)
		}
	}
	must(t, os.WriteFile(secret, bytes.Repeat([]byte{7}, 32), 0o600))
	t.Setenv(pagestore.KeyFileEnv, secret)
	s, err := openOwner(t.Context(), root, exe, false)
	must(t, err)
	must(t, s.release())
}

// Off, as everyone has it, there is neither a store nor a key.
func TestThePageStoreIsOff(t *testing.T) {
	was := pageowner.ForTests
	pageowner.ForTests = nil
	t.Cleanup(func() { pageowner.ForTests = was })
	root, exe := privateRoot(t)
	s, err := openOwner(t.Context(), root, exe, false)
	must(t, err)
	words(t, s.owner, blockPage(t, s))
	must(t, s.release())
	for _, path := range []string{root + ".keys", filepath.Join(root, "colab", "pages.db")} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is there: %v", path, err)
		}
	}
}
