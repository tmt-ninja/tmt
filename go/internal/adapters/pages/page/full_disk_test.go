//go:build powercut

package page

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// TestFullDisk types until a small file system has no room (#8101). Whoever
// types then hears that a change is not stored, nothing that was confirmed is
// lost, and once there is room the same changes go on without a restart.
// go/scripts/power-cut.sh runs it on a file system of its own.
func TestFullDisk(t *testing.T) {
	mount := os.Getenv("TMT_FULL_DISK_MOUNT")
	if mount == "" {
		t.Fatal("go/scripts/power-cut.sh runs this test; TMT_FULL_DISK_MOUNT is not set")
	}
	root := filepath.Join(mount, "data")
	check(t, os.Mkdir(root, 0o700))
	pagestore.FastForTests = false
	var problems []error
	was := pageowner.ForTests
	pageowner.ForTests = func(err error) { problems = append(problems, err) }
	t.Cleanup(func() { pageowner.ForTests = was })
	space := openSpace(t, root)
	check(t, space.Store.UseLog(t.Context()))
	enc, err := colabmodel.EncryptionPublicKey([32]byte{9})
	check(t, err)
	for _, w := range []Writer{space.local, space.other} {
		check(t, space.Store.RegisterOwnerDevice(t.Context(), space.Key, w.ID, colabmodel.SigningPublicKey(w.Seed), enc, colabmodel.MaxTimestamp))
	}
	f := typistOn(t, space)
	whole := func(when string) {
		t.Helper()
		v, err := f.Read(t.Context(), id(typedPage))
		check(t, err)
		if got := blockText(t, v); got != f.text {
			t.Fatalf("%s the page reads %.200q, confirmed was %.200q", when, got, f.text)
		}
	}
	for round := range 4 {
		f.typed(fmt.Sprintf("Round %d. ", round))
		if round%2 == 1 { // the page is as new to space.db as to the page store
			check(t, f.WriteBack(t.Context(), id(typedPage)))
		}
		filler := filepath.Join(mount, "filler")
		fillDisk(t, filler)

		failed := 0
		for n := 0; failed < 5; n++ {
			if n == 5000 {
				t.Fatal("the disk never was full")
			}
			if err := f.tryTyped(strings.Repeat("w", 500) + " "); err != nil {
				failed++
			}
		}
		// Open tabs have all that was confirmed.
		p, err := f.Pages.Open(t.Context(), id(typedPage), time.Now())
		check(t, err)
		state, _ := p.View()
		if got := stateText(t, state); got != f.text {
			t.Fatalf("on a full disk a tab reads %.200q, confirmed was %.200q", got, f.text)
		}
		// A command has to write that back first, and says why it cannot. It
		// never reads older text.
		if v, err := f.Read(t.Context(), id(typedPage)); err == nil {
			if got := blockText(t, v); got != f.text {
				t.Fatalf("on a full disk a command reads %.200q, confirmed was %.200q", got, f.text)
			}
		} else if !errors.Is(err, ErrNotWrittenBack) || !strings.Contains(err.Error(), "disk is full") {
			t.Fatal(err)
		}

		check(t, os.Remove(filler))
		f.typed("Room again. ")
		v, err := f.Read(t.Context(), id(typedPage))
		check(t, err)
		f.text = "A command. " + f.text
		_, err = f.edit(v, f.text)
		check(t, err)
		whole("with room again")
		check(t, f.WriteBack(t.Context(), id(typedPage)))
		if got := f.stored(); got != f.text {
			t.Fatalf("space.db reads %.200q, and not %.200q", got, f.text)
		}
		// Short again, so that no limit of a block ends the test.
		v, err = f.Read(t.Context(), id(typedPage))
		check(t, err)
		f.text = "Start."
		_, err = f.edit(v, f.text)
		check(t, err)
		whole("after a command")
	}
	if len(problems) > 0 {
		t.Fatal(errors.Join(problems...))
	}

	// Commands alone fill it. One that had its answer is there. The page store
	// may have had no room to follow; it then leaves the page to space.db until
	// the next start.
	filler := filepath.Join(mount, "filler")
	fillDisk(t, filler)
	var full error
	for n := 0; full == nil; n++ {
		if n == 500 {
			t.Fatal("the disk never was full")
		}
		v, err := f.Read(t.Context(), id(typedPage))
		check(t, err)
		next := fmt.Sprintf("Command %d. %s", n, strings.Repeat("w", 2000+n))
		if _, full = f.edit(v, next); full == nil {
			f.text = next
		}
	}
	if !strings.Contains(full.Error(), "disk is full") {
		t.Fatal(full)
	}
	whole("after commands on a full disk")
	check(t, os.Remove(filler))
	for _, problem := range problems {
		if !strings.Contains(problem.Error(), "disk is full") {
			t.Fatal(problem)
		}
	}
	whole("with room again")
	check(t, errors.Join(f.Pages.Close(), f.Store.Close()))
	f.Pages = nil
	f.Store, err = colabstore.Open(t.Context(), root, nil)
	check(t, err)
	f.startPages(t)
	whole("after a restart")
	f.join()
	f.typed("Typed again. ")
	whole("typed after a restart")
}

func stateText(t *testing.T, state colabschema.PageState) string {
	t.Helper()
	raw, err := json.Marshal(state.Blocks[id(firstBlock)])
	check(t, err)
	var block struct{ Text struct{ S string } }
	check(t, json.Unmarshal(raw, &block))
	return block.Text.S
}

// fillDisk leaves no room for one more block.
func fillDisk(t *testing.T, path string) {
	t.Helper()
	file, err := os.Create(path)
	check(t, err)
	defer file.Close()
	for size := 1 << 20; size >= 512; {
		if _, err = file.Write(make([]byte, size)); err == nil {
			err = file.Sync()
		}
		if err != nil && sys.IOErrorKind(err) == "StorageFull" {
			size /= 2
			continue
		}
		check(t, err)
	}
}
