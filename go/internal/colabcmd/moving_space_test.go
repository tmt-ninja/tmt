package colabcmd

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/colabpages"
)

// movingSpace runs a read whose decoder child first lets another process
// change the space. So the change always lands after the read has taken its
// catalog and one page, and before it takes the next.
type movingSpace struct {
	*installation
	reader  *command
	pending string
}

func newMovingSpace(t *testing.T) *movingSpace {
	w := newInstallation(t)
	w.install("1.0.0")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	m := &movingSpace{installation: w, pending: filepath.Join(w.home, "pending")}
	gate := filepath.Join(w.home, "decoder")
	script := fmt.Sprintf(`#!/bin/sh
if /bin/mv '%[1]s' '%[1]s.running' 2>/dev/null; then
  /bin/sh '%[1]s.running' </dev/null >'%[1]s.out' 2>&1 && /bin/mv '%[1]s.running' '%[1]s.done'
fi
exec '%[2]s' "$@"
`, m.pending, exe)
	if err := clitest.LinkScript(gate, script); err != nil {
		t.Fatal(err)
	}
	m.reader = &command{root: w.root, exe: gate, core: "/nonexistent/tmt", json: true}
	return m
}

func (m *movingSpace) result(args ...string) object {
	m.t.Helper()
	stdout, _ := m.command(append(args, "--json")...)
	var out object
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		m.t.Fatal(args, err, stdout)
	}
	return out
}

func (m *movingSpace) page(title string) string {
	m.t.Helper()
	return m.result("page", "create", "--title", title, "--no-open")["pageId"].(string)
}

func (m *movingSpace) read(args ...string) (object, error) {
	m.t.Helper()
	var buf bytes.Buffer
	m.reader.out = &buf
	if err := m.reader.local(m.t.Context(), args); err != nil {
		return nil, err
	}
	var out object
	if err := json.Unmarshal(buf.Bytes(), &out); err != nil {
		m.t.Fatalf("%v printed %q: %v", args, buf.String(), err)
	}
	return out, nil
}

// readDuring reads while another process runs change.
func (m *movingSpace) readDuring(change []string, args ...string) (object, error) {
	m.t.Helper()
	// Without the copies a writer keeps, the read decodes in a child.
	db, err := sql.Open("sqlite", filepath.Join(m.root, "colab", "space.db")+"?mode=rw")
	if err != nil {
		m.t.Fatal(err)
	}
	_, err = db.Exec("DELETE FROM page_views")
	if err := errors.Join(err, db.Close()); err != nil {
		m.t.Fatal(err)
	}
	bin := filepath.Join(m.prefix, "bin")
	env := append([]string{"HOME=" + m.home, "TMT_HOME=" + m.root, "TMT_EXECUTABLE=" + filepath.Join(bin, "tmt"), "LANG=C"}, colabpages.Env()...)
	line := "exec /usr/bin/env -i"
	for _, word := range append(append(env, filepath.Join(bin, "tmt-colab")), change...) {
		line += " '" + word + "'"
	}
	_ = os.Remove(m.pending + ".done")
	if err := os.WriteFile(m.pending, []byte(line+"\n"), 0o600); err != nil {
		m.t.Fatal(err)
	}
	out, err := m.read(args...)
	if _, missing := os.Stat(m.pending + ".done"); missing != nil {
		said, _ := os.ReadFile(m.pending + ".out")
		m.t.Fatalf("%v: the change %v did not land: %v %s", args, change, missing, said)
	}
	return out, err
}

// oneState checks that a read during a change answers as it does before the
// change or after it.
func (m *movingSpace) oneState(what string, change []string, args ...string) {
	m.t.Helper()
	before, err := m.read(args...)
	if err != nil {
		m.t.Fatal(args, err)
	}
	got, err := m.readDuring(change, args...)
	if err != nil {
		m.t.Errorf("%v during %s: %v", args, what, err)
		return
	}
	after, err := m.read(args...)
	if err != nil {
		m.t.Fatal(args, err)
	}
	for _, state := range []object{before, got, after} {
		delete(state, "dbFreeBytes") // the file, not the pages
		delete(state, "dbBytes")
	}
	if !reflect.DeepEqual(got, before) && !reflect.DeepEqual(got, after) {
		m.t.Errorf("%v during %s mixed two states:\n%v\nbefore %v\nafter  %v", args, what, got, before, after)
	}
}

// A read took its catalog and its pages one after the other, and failed with
// "conflicting Colab stream receipt" when any page changed in between (#8753).
func TestAReadOutlivesAChangeOfTheSpace(t *testing.T) {
	t.Parallel()
	m := newMovingSpace(t)
	parent, other := m.page("Parent"), m.page("Other")
	child := m.result("subpage", "create", parent, "--title", "Child")["childPage"].(string)
	n := 0
	insert := func(page string) []string {
		n++
		return []string{"block", "insert", page, "--type", "paragraph", "--text", fmt.Sprintf("line %d", n)}
	}
	for _, read := range [][]string{
		{"show", parent}, {"subpage", "ls", parent}, {"ls", "--work"}, {"ls", "--state", "todo"},
		{"storage"}, {"storage", "reclaim", "--dry-run"}, {"page", "reclaim", parent, "--dry-run"},
	} {
		for name, page := range map[string]string{"itself": parent, "its sub-page": child, "another page": other} {
			m.oneState("a change of "+name, insert(page), read...)
		}
	}
	// A new page moves the membership head and none of the pages read.
	m.oneState("a new page", []string{"page", "create", "--title", "New", "--no-open"}, "show", parent)

	// What the change did to the sub-page is in the answer as a whole.
	got, err := m.readDuring([]string{"page", "state", child, "done"}, "show", parent)
	if err != nil {
		t.Fatal(err)
	}
	if progress := got["page"].(object)["progress"].(object); progress["done"] != 1.0 || progress["total"] != 1.0 {
		t.Fatal("progress", progress)
	}
	if got, err = m.readDuring([]string{"delete", child, "--yes"}, "subpage", "ls", parent); err != nil {
		t.Fatal(err)
	}
	if want, err := m.read("subpage", "ls", parent); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%v, want %v, %v", got, want, err)
	}
	// A write keeps its conflict.
	stale := m.result("page", "read", parent)["revision"].(string)
	m.command(insert(parent)...)
	if _, stderr, err := m.run(filepath.Join(m.prefix, "bin", "tmt"), "page", "title", parent, "Late", "--expected-revision", stale, "--json"); err == nil || !strings.Contains(stderr, colabstore.ErrConflict.Error()) {
		t.Fatal("stale write", err, stderr)
	}
}
