package colabcmd

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// writingProcess keeps changing the space's pages, one tmt-colab process per
// write, until stop. It reports each write on the returned channel and stops
// at the first one that fails.
func writingProcess(t *testing.T, root string, pages ...string) (wrote <-chan error, stop func()) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	program, core := filepath.Join(dir, "tmt-colab"), filepath.Join(dir, "tmt")
	if err := os.Symlink(exe, program); err != nil {
		t.Fatal(err)
	}
	if err := clitest.LinkScript(core, fmt.Sprintf("#!/bin/sh\nread -r request\nprintf '{\"dataRoot\":\"%s\"}'\n", root)); err != nil {
		t.Fatal(err)
	}
	writes, quit, done := make(chan error, 1000), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		defer close(writes)
		for i := 0; i < cap(writes); i++ {
			select {
			case <-quit:
				return
			default:
			}
			command := exec.Command(program, "block", "insert", pages[i%len(pages)], "--type", "paragraph", "--text", "x", "--json")
			command.Env = []string{"HOME=" + filepath.Join(dir, "home"), "TMT_HOME=" + filepath.Join(dir, "tmt-home"), "PATH=/usr/bin:/bin", "TMT_EXECUTABLE=" + core}
			out, err := clitest.CombinedOutput(command)
			if err != nil {
				writes <- fmt.Errorf("%w: %s", err, out)
				return
			}
			writes <- nil
		}
	}()
	return writes, func() { close(quit); <-done }
}

func TestReadsAreOneStateWhileAnotherProcessWrites(t *testing.T) {
	c, run := testLocalCommand(t)
	create := func(title string) string {
		return run("page", "create", "--title", title, "--project", "Launch", "--no-open")["pageId"].(string)
	}
	parent, child, other := create("Parent"), create("Child"), create("Other")
	run("subpage", "attach", parent, child)
	run("page", "state", parent, "todo")
	run("work", "order", "move", "Launch", parent, "--revision", "0", "--last")

	wrote, stop := writingProcess(t, c.root, other, child, parent)
	defer stop()
	writes := 0
	written := func(err error, open bool) {
		t.Helper()
		if !open {
			t.Fatal("the writer ended early")
		}
		if err != nil {
			t.Fatalf("a write beside the reads failed: %v", err)
		}
		writes++
	}
	err, open := <-wrote
	written(err, open)

	key, err := colabstore.ReadKeyring(c.root)
	if err != nil {
		t.Fatal(err)
	}
	defer key.Close()
	store, err := colabstore.Read(t.Context(), c.root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	// Each round overlaps writes: it goes on until as many writes and rounds
	// have happened. A read of several states failed about one time in three.
	for rounds := 0; rounds < 20 || writes < 30; rounds++ {
		for _, args := range [][]string{
			{"show", parent}, {"page", "show", parent}, {"subpage", "ls", parent},
			{"ls", "--state", "todo"}, {"ls", "--work"}, {"work", "order", "show", "Launch"},
		} {
			got := run(args...)
			if args[0] == "work" && len(got["itemDetails"].([]any)) != 1 {
				t.Fatal("the ranked page is missing", got)
			}
		}
		catalog, reads, err := store.CatalogSnapshots(t.Context(), key, func(catalog *colabstore.Catalog) ([]string, error) {
			return catalog.IDs, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range catalog.Pages {
			if read := reads[row.ID]; read.Err != nil || read.Snapshot.Revision != row.Revision {
				t.Fatal("the catalog and a page are of different states", row.ID, read.Err)
			}
		}
		for more := true; more; {
			select {
			case err, open := <-wrote:
				written(err, open)
			default:
				more = false
			}
		}
	}
}

// What is wrong with the store itself is still refused, at once.
func TestInspectionStillRefusesAFrozenOrDamagedPage(t *testing.T) {
	c, run := testLocalCommand(t)
	id := run("page", "create", "--title", "Plan", "--no-open")["pageId"].(string)
	db, err := sql.Open("sqlite", filepath.Join(c.root, "colab", "space.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), query, id); err != nil {
			t.Fatal(err)
		}
	}
	exec("UPDATE streams SET frozen=1 WHERE page=?")
	for _, args := range [][]string{{"show", id}, {"ls", "--work"}} {
		if err := c.local(t.Context(), args); !errors.Is(err, colabstore.ErrConflict) {
			t.Fatal(args, err)
		}
	}
	exec("UPDATE streams SET frozen=0 WHERE page=?")
	exec("UPDATE receipts SET payload=x'00' WHERE page=?")
	if err := c.local(t.Context(), []string{"show", id}); !errors.Is(err, colabstore.ErrInvalid) {
		t.Fatal(err)
	}
}
