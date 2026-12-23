package colabcmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// interrupted is a command in a private space whose reads another process
// writes into. Its decoder first titles the queued pages with an installed
// tmt-colab, so each write lands in the middle of a read. The queue "once" is
// taken by one decode and "every" stays for all of them.
type interrupted struct {
	t     *testing.T
	w     *installation
	c     command
	out   bytes.Buffer
	queue string
}

func newInterrupted(t *testing.T) *interrupted {
	t.Helper()
	w := newInstallation(t)
	w.install("1.0.0")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	r := &interrupted{t: t, w: w, queue: w.home}
	decoder := filepath.Join(w.home, "decoder")
	script := fmt.Sprintf(`#!/bin/sh
write() {
	while read -r page; do
		HOME='%[1]s' TMT_HOME='%[2]s' TMT_EXECUTABLE='%[3]s/tmt' PATH= LANG=C \
			'%[3]s/tmt-colab' page title "$page" "written $$" --json </dev/null >/dev/null 2>>'%[1]s/failed'
	done <"$1"
}
if /bin/mv '%[1]s/once' '%[1]s/taken' 2>/dev/null; then write '%[1]s/taken'; fi
if [ -f '%[1]s/every' ]; then write '%[1]s/every'; fi
exec '%[4]s' "$@"
`, w.home, w.root, filepath.Join(w.prefix, "bin"), exe)
	if err := clitest.LinkScript(decoder, script); err != nil {
		t.Fatal(err)
	}
	r.c = command{root: w.root, exe: decoder, core: filepath.Join(w.prefix, "bin", "tmt"), out: &r.out, json: true, stdin: strings.NewReader("")}
	return r
}

func (r *interrupted) create(args ...string) string {
	r.t.Helper()
	out, _ := r.w.command(append(args, "--json")...)
	var created struct{ PageID, ChildPage string }
	if err := json.Unmarshal([]byte(out), &created); err != nil {
		r.t.Fatal(err, out)
	}
	if created.ChildPage != "" {
		return created.ChildPage
	}
	return created.PageID
}

func (r *interrupted) page(title string) string {
	return r.create("page", "create", "--title", title, "--no-open")
}

// writeDuringRead queues writes for the next decode, or for every one.
func (r *interrupted) writeDuringRead(queue string, pages ...string) {
	r.t.Helper()
	if err := os.WriteFile(filepath.Join(r.queue, queue), []byte(strings.Join(pages, "\n")+"\n"), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

func (r *interrupted) read(args ...string) (object, error) {
	r.t.Helper()
	r.out.Reset()
	err := r.c.local(r.t.Context(), args)
	if failed, _ := os.ReadFile(filepath.Join(r.queue, "failed")); len(failed) > 0 {
		r.t.Fatalf("the other process could not write: %s", failed)
	}
	if err != nil {
		if r.out.Len() > 0 {
			r.t.Fatal("a failed read printed", r.out.String())
		}
		return nil, err
	}
	var out object
	return out, json.Unmarshal(r.out.Bytes(), &out)
}

// wrote requires that the queued writes happened while args ran.
func (r *interrupted) wrote(args ...string) object {
	r.t.Helper()
	out, err := r.read(args...)
	if err != nil {
		r.t.Fatal(args, err)
	}
	if _, err := os.Stat(filepath.Join(r.queue, "once")); !errors.Is(err, os.ErrNotExist) {
		r.t.Fatal(args, "no write during the read", err)
	}
	return out
}

func first(rows any) object { return rows.([]any)[0].(object) }

// A read of one page does not care that another page of the space changed, and
// reads again when a page that it shows did (#8753).
func TestReadsWhileAnotherProcessWrites(t *testing.T) {
	t.Parallel()
	r := newInterrupted(t)
	parent, other := r.page("Parent"), r.page("Other")
	child := r.create("subpage", "create", parent, "--title", "Child")

	r.writeDuringRead("once", other)
	if out := r.wrote("show", parent); out["page"].(object)["title"] != "Parent" {
		t.Fatal(out)
	}

	// The child changes after the space was listed and before it is read.
	for _, args := range [][]string{{"show", parent}, {"subpage", "ls", parent}} {
		r.writeDuringRead("once", child)
		out := r.wrote(args...)
		if args[0] == "subpage" {
			title, _ := first(out["subpages"])["title"].(string)
			if !strings.HasPrefix(title, "written ") {
				t.Fatal("not the child as it is now", out)
			}
		}
	}

	// The list reads its pages in ID order: the first writes the second.
	low, high := parent, other
	if low > high {
		low, high = high, low
	}
	r.writeDuringRead("once", high)
	out := r.wrote("ls", "--work")
	for _, row := range out["pages"].([]any) {
		if row := row.(object); row["pageId"] == high && !strings.HasPrefix(row["title"].(string), "written ") {
			t.Fatal("not the list as it is now", out)
		}
	}
}

// Every decode writes both children, so that each attempt finds one changed.
func TestAReadUnderConstantWritingEnds(t *testing.T) {
	t.Parallel()
	r := newInterrupted(t)
	parent := r.page("Parent")
	first := r.create("subpage", "create", parent, "--title", "First")
	second := r.create("subpage", "create", parent, "--title", "Second")
	r.writeDuringRead("every", first, second)
	if out, err := r.read("show", parent); !errors.Is(err, errPageBusy) {
		t.Fatal(out, err)
	}
	if err := os.Remove(filepath.Join(r.queue, "every")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.read("show", parent); err != nil {
		t.Fatal("not safe to run again", err)
	}
}

// A frozen page is refused at once and with its own message, also while
// another page is written.
func TestAFrozenPageIsNotReadAgain(t *testing.T) {
	t.Parallel()
	r := newInterrupted(t)
	parent, other := r.page("Parent"), r.page("Other")
	child := r.create("subpage", "create", parent, "--title", "Child")
	freeze(t, &r.c, child)
	for _, args := range [][]string{{"show", parent}, {"show", child}, {"ls", "--work"}} {
		r.writeDuringRead("once", other)
		if out, err := r.read(args...); !errors.Is(err, colabstore.ErrConflict) {
			t.Fatal(args, out, err)
		}
	}
}

// freeze offers a second original for a sequence the local writer has used.
func freeze(t *testing.T, c *command, page string) {
	t.Helper()
	key, err := colabstore.ReadKeyring(c.root)
	if err != nil {
		t.Fatal(err)
	}
	defer key.Close()
	db, err := colabstore.Open(t.Context(), c.root, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	writer, seed, err := db.LocalWriter(t.Context(), key)
	clear(seed[:])
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Append(t.Context(), colabstore.Envelope{Stream: colabstore.Stream{Page: page, ID: writer, Epoch: 1}, Namespace: colabstore.Content, Sequence: 1, Bytes: []byte("another")}, false)
	if !errors.Is(err, colabstore.ErrConflict) {
		t.Fatal("not frozen", err)
	}
}
