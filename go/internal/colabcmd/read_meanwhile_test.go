package colabcmd

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

// A read decodes each page it shows in a decoder child, after it has taken the
// page from the store. The child below is that moment made repeatable: before
// it decodes, it runs the given commands, as another process that writes while
// the read is under way (#8753).
const writingDecoderName = "writing-decoder"

type meanwhile struct {
	Root, Exe string
	Once      bool
	Writes    [][]string
}

func writingDecoder() int {
	dir := filepath.Dir(os.Args[0])
	var m meanwhile
	raw, err := os.ReadFile(filepath.Join(dir, "meanwhile.json"))
	if err == nil {
		err = json.Unmarshal(raw, &m)
	}
	done := filepath.Join(dir, "wrote")
	if _, missing := os.Stat(done); err == nil && (!m.Once || missing != nil) {
		c := command{root: m.Root, exe: m.Exe, core: "/nonexistent/tmt", out: io.Discard, json: true}
		for _, args := range m.Writes {
			if err = c.local(context.Background(), args); err != nil {
				break
			}
		}
		if err == nil {
			err = os.WriteFile(done, nil, 0o600)
		}
	}
	if err != nil {
		os.WriteFile(filepath.Join(dir, "failed"), []byte(err.Error()), 0o600)
		return 1
	}
	return Run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr, nil)
}

// readWhile runs a read command while another process runs writes at every page
// it decodes, or only at the first when once is set.
func readWhile(t *testing.T, c *command, once bool, writes [][]string, read ...string) (object, error) {
	t.Helper()
	dir := t.TempDir()
	decoder := filepath.Join(dir, writingDecoderName)
	if err := os.Symlink(c.exe, decoder); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(meanwhile{c.root, c.exe, once, writes})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "meanwhile.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	// Writers keep a sealed copy of each page decoded. Without it the read has
	// to start a decoder child.
	execute(t, c.root, "DELETE FROM page_views")
	var out bytes.Buffer
	reader := command{root: c.root, exe: decoder, core: c.core, out: &out, json: true}
	err = reader.local(t.Context(), read)
	if failed, missing := os.ReadFile(filepath.Join(dir, "failed")); missing == nil {
		t.Fatalf("the other writer failed: %s", failed)
	}
	if _, missing := os.Stat(filepath.Join(dir, "wrote")); missing != nil {
		t.Fatal("nothing was written while the command read", read, err)
	}
	var got object
	if err == nil {
		if err := json.Unmarshal(out.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
	}
	return got, err
}

func addBlock(page string) []string {
	return []string{"block", "insert", page, "--type", "paragraph", "--text", "meanwhile"}
}

// readSpace is a private space with a page to read, one that others write, and
// a parent with its sub-page.
type readSpace struct {
	t                          *testing.T
	c                          *command
	run                        func(...string) object
	page, other, parent, child string
}

func newReadSpace(t *testing.T) *readSpace {
	t.Helper()
	c, run := testLocalCommand(t)
	create := func(title string) string {
		return run("page", "create", "--title", title, "--no-open")["pageId"].(string)
	}
	s := &readSpace{t, c, run, create("Read"), create("Written"), create("Parent"), create("Child")}
	if err := c.structured(t.Context(), s.parent, "", "work", "subpage.attach", object{"pageId": s.child}, object{}); err != nil {
		t.Fatal(err)
	}
	return s
}

func (s *readSpace) revision(id string) any { return s.run("page", "read", id)["revision"] }

// read is a command that another process writes under. It has to answer.
func (s *readSpace) read(once bool, writes [][]string, args ...string) object {
	s.t.Helper()
	got, err := readWhile(s.t, s.c, once, writes, args...)
	if err != nil {
		s.t.Fatal(args, err)
	}
	return got
}

func TestReadsNeverFailBecauseOfAnotherWriter(t *testing.T) {
	// The space's list changes and this page does not.
	t.Run("show while another page is written", func(t *testing.T) {
		s := newReadSpace(t)
		before := s.revision(s.page)
		got := s.read(false, [][]string{addBlock(s.other)}, "show", s.page)
		if got["page"].(object)["revision"] != before {
			t.Fatal(got)
		}
	})
	t.Run("show while the page is written", func(t *testing.T) {
		s := newReadSpace(t)
		before := s.revision(s.page)
		got := s.read(false, [][]string{addBlock(s.page)}, "show", s.page)
		if got["page"].(object)["revision"] != before || s.revision(s.page) == before {
			t.Fatal("not the whole of the earlier state", got)
		}
	})
	// A sub-page changes while its parent decodes. Its state and the counts
	// come from one moment.
	for _, verb := range [][]string{{"show"}, {"subpage", "ls"}} {
		t.Run(strings.Join(verb, " ")+" while a sub-page is written", func(t *testing.T) {
			s := newReadSpace(t)
			got := s.read(false, [][]string{{"page", "state", s.child, "done"}}, append(verb, s.parent)...)
			var progress any
			if verb[0] == "show" {
				progress = got["page"].(object)["progress"]
			} else {
				progress = got["progress"]
				if state := got["subpages"].([]any)[0].(object)["state"]; state != "done" {
					t.Fatal(got)
				}
			}
			if counts := progress.(object); counts["done"] != float64(1) || counts["total"] != float64(1) || counts["todo"] != float64(0) {
				t.Fatal(got)
			}
		})
	}
	t.Run("ls while listed pages are written", func(t *testing.T) {
		s := newReadSpace(t)
		token := s.run("ls")["listToken"]
		got := s.read(false, [][]string{addBlock(s.page), addBlock(s.other)}, "ls", "--state", "todo")
		if got["listToken"] != token || len(got["pages"].([]any)) != 4 || len(got["stateUnavailable"].([]any)) != 0 {
			t.Fatal(got)
		}
	})
	t.Run("page reclaim dry run while another page is written", func(t *testing.T) {
		s := newReadSpace(t)
		got := s.read(false, [][]string{addBlock(s.other)}, "page", "reclaim", s.page, "--dry-run")
		if got["page"] != s.page || got["historyPreview"] == nil {
			t.Fatal(got)
		}
	})
	// The last page of each report is deleted while the first is folded.
	for _, tc := range []struct {
		name  string
		read  []string
		serve bool
	}{
		{"storage", []string{"storage"}, false},
		{"storage reclaim dry run", []string{"storage", "reclaim", "--dry-run"}, false},
		{"storage reclaim dry run beside a serve", []string{"storage", "reclaim", "--dry-run"}, true},
	} {
		t.Run(tc.name+" while a page is deleted", func(t *testing.T) {
			s := newReadSpace(t)
			if tc.serve {
				serveLocalCommand(t, s.c)
			}
			ids := []string{s.page, s.other, s.parent, s.child}
			slices.Sort(ids)
			got := s.read(true, [][]string{{"delete", ids[3], "--yes"}}, tc.read...)
			if len(got["pages"].([]any)) != 4 || len(s.run("storage")["pages"].([]any)) != 3 {
				t.Fatal(got)
			}
		})
	}
}

// Reading one moment hides no damage: it is reported at once, with its own
// message, while others write.
func TestDamageIsStillReportedByAReadUnderWrites(t *testing.T) {
	c, run := testLocalCommand(t)
	create := func(title string) string {
		return run("page", "create", "--title", title, "--no-open")["pageId"].(string)
	}
	parent, child := create("Parent"), create("Child")
	run("block", "insert", child, "--type", "paragraph", "--text", "kept")
	if err := c.structured(t.Context(), parent, "", "work", "subpage.attach", object{"pageId": child}, object{}); err != nil {
		t.Fatal(err)
	}
	if execute(t, c.root, "UPDATE receipts SET payload=x'00' WHERE page=?", child) == 0 {
		t.Fatal("nothing was damaged")
	}

	got, err := readWhile(t, c, false, [][]string{addBlock(parent)}, "show", parent)
	if err != nil {
		t.Fatal(err)
	}
	if counts := got["page"].(object)["progress"].(object); counts["unknown"] != float64(1) {
		t.Fatal(got)
	}
	var out bytes.Buffer
	reader := command{root: c.root, exe: c.exe, core: c.core, out: &out, json: true}
	if err := reader.local(t.Context(), []string{"show", child}); !errors.Is(err, colabstore.ErrInvalid) || strings.Contains(err.Error(), "conflicting") || out.Len() != 0 {
		t.Fatal(err, out.String())
	}

	// A forked writer stream is a conflict in the store, not a passing one.
	if execute(t, c.root, "UPDATE streams SET frozen=1 WHERE page=?", parent) == 0 {
		t.Fatal("nothing was frozen")
	}
	for _, args := range [][]string{{"show", parent}, {"ls", "--state", "todo"}} {
		out.Reset()
		if err := reader.local(t.Context(), args); !errors.Is(err, colabstore.ErrConflict) || out.Len() != 0 {
			t.Fatal(args, err, out.String())
		}
	}
}

// execute changes the space behind Colab's back and returns how many rows.
func execute(t *testing.T, root, statement string, args ...any) int64 {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(root, "colab", "space.db")+"?mode=rw&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	result, err := db.ExecContext(t.Context(), statement, args...)
	if err != nil {
		t.Fatal(err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		t.Fatal(err)
	}
	return n
}
