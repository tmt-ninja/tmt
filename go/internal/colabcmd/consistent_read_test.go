package colabcmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// busySpace is a space that another process writes while this one reads it. A
// read decodes pages after it took them from the store, so the reader's decoder
// is a script that first runs the writer commands: they land between the read's
// steps every time, with no timing.
type busySpace struct {
	t            *testing.T
	dir, writer  string
	environment  string
	reader, idle *command
	out          bytes.Buffer
}

func newBusySpace(t *testing.T) *busySpace {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s := &busySpace{t: t, dir: t.TempDir()}
	// A serve socket would not fit under the test's own folder, and no serve
	// runs here: the writer is a command of its own.
	root := filepath.Join(s.dir, "data")
	core, hook := filepath.Join(s.dir, "tmt"), filepath.Join(s.dir, "decoder")
	s.writer = filepath.Join(s.dir, "tmt-colab")
	if err := os.Symlink(exe, s.writer); err != nil {
		t.Fatal(err)
	}
	if err := clitest.LinkScript(core, fmt.Sprintf("#!/bin/sh\nread -r request\nprintf '{\"dataRoot\":\"%s\"}'\n", root)); err != nil {
		t.Fatal(err)
	}
	if err := clitest.LinkScript(hook, fmt.Sprintf("#!/bin/sh\n[ ! -f '%[1]s/writes' ] || /bin/sh '%[1]s/writes' </dev/null >>'%[1]s/writer.log' 2>&1\nexec '%[2]s' \"$@\"\n", s.dir, exe)); err != nil {
		t.Fatal(err)
	}
	s.environment = fmt.Sprintf("/usr/bin/env -i PATH=/usr/bin:/bin HOME='%s' TMT_HOME='%s' TMT_EXECUTABLE='%s'", s.dir, root, core)
	run := func(decoder string) *command {
		return &command{root: root, exe: decoder, core: "/nonexistent/tmt", out: &s.out, json: true, stdin: strings.NewReader("")}
	}
	s.idle, s.reader = run(exe), run(hook)
	return s
}

func (s *busySpace) call(c *command, args ...string) (object, error) {
	s.out.Reset()
	ctx := s.t.Context()
	if c == s.reader {
		// The writer commands run inside a decode, and one decode has 2 s: on a busy
		// host the read ended with that and not with its own result (#9323).
		ctx = serve.WithDecodeTime(ctx, time.Minute)
	}
	if err := c.local(ctx, args); err != nil {
		return nil, err
	}
	var out object
	return out, json.Unmarshal(s.out.Bytes(), &out)
}

// run reads or writes with nothing else going on.
func (s *busySpace) run(args ...string) object {
	s.t.Helper()
	out, err := s.call(s.idle, args...)
	if err != nil {
		s.t.Fatal(args, err)
	}
	return out
}

func (s *busySpace) create(title string) string {
	s.t.Helper()
	return s.run("page", "create", "--title", title, "--no-open")["pageId"].(string)
}

func (s *busySpace) child(parent, title string) string {
	s.t.Helper()
	return s.run("subpage", "create", parent, "--title", title)["childPage"].(string)
}

// during reads while these commands run, before each decode or only before the
// first, and returns how often they ran.
func (s *busySpace) during(once bool, writes []string, args ...string) (object, int, error) {
	s.t.Helper()
	script, log := filepath.Join(s.dir, "writes"), filepath.Join(s.dir, "writer.log")
	lines := []string{}
	if once {
		lines = append(lines, "rm '"+script+"'")
	}
	for _, write := range writes {
		lines = append(lines, s.environment+" '"+s.writer+"' "+write+" --json >/dev/null || echo FAILED", "echo wrote")
	}
	if err := os.WriteFile(script, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		s.t.Fatal(err)
	}
	_ = os.Remove(log)
	out, err := s.call(s.reader, args...)
	_ = os.Remove(script)
	raw, _ := os.ReadFile(log)
	if strings.Contains(string(raw), "FAILED") {
		s.t.Fatalf("a writer failed: %s", raw)
	}
	return out, strings.Count(string(raw), "wrote"), err
}

func TestReadDeadlineTellsTheReaderWhatToDo(t *testing.T) {
	s := newBusySpace(t)
	args := []string{"show", s.create("Busy")}
	s.out.Reset()
	err := s.idle.local(serve.WithDecodeTime(t.Context(), time.Nanosecond), args)
	if err == nil || s.out.Len() != 0 {
		t.Fatalf("expected a failed read without partial output, got %v and %d bytes", err, s.out.Len())
	}
	code, message := s.idle.refusal(args, err)
	if code != "COLAB_ERROR" || !strings.Contains(message, "too long") || !strings.Contains(message, "Try again") || strings.Contains(message, "Invocation failed") {
		t.Fatal(code, message)
	}
}

// Every command here takes several parts of the space. Each failed with
// "conflicting Colab stream receipt" or a page it could not decode when another
// command wrote between two of them (#8753).
func TestReadsAreOneStateWhileAnotherProcessWrites(t *testing.T) {
	for _, test := range []struct {
		name string
		read []string
		// writes change the space between the read's steps. $$ is another
		// number each time they run.
		writes []string
		// same names the fields that are the space's state; all where empty.
		same []string
		// gone marks a write that cannot run twice, and unseen one that this
		// read does not print.
		gone, unseen bool
	}{
		{name: "show and another page", read: []string{"show", "PARENT"}, writes: []string{"page title OTHER R$$"}, unseen: true},
		{name: "show and its sub-page", read: []string{"show", "PARENT"}, writes: []string{"page title CHILD R$$"}, unseen: true},
		{name: "show and the page itself", read: []string{"show", "PARENT"}, writes: []string{"page title PARENT R$$"}},
		{name: "show and the membership log", read: []string{"show", "PARENT"}, writes: []string{"retention OTHER $$"}},
		{name: "subpage ls and a sub-page", read: []string{"subpage", "ls", "PARENT"}, writes: []string{"page title CHILD R$$"}},
		{name: "subpage ls and another page", read: []string{"subpage", "ls", "PARENT"}, writes: []string{"page title OTHER R$$"}, unseen: true},
		{name: "ls and a deleted page", read: []string{"ls"}, writes: []string{"delete LAST --yes"}, gone: true},
		{name: "ls by state", read: []string{"ls", "--state", "todo"}, writes: []string{"page title PARENT A$$", "page title CHILD B$$", "page title OTHER C$$"}},
		{name: "ls of work", read: []string{"ls", "--work"}, writes: []string{"page title PARENT A$$", "page title CHILD B$$", "page title OTHER C$$"}},
		{name: "storage", read: []string{"storage"}, writes: []string{"delete LAST --yes"}, same: []string{"pages"}, gone: true},
		{name: "storage cleanup preview", read: []string{"storage", "reclaim", "--dry-run"}, writes: []string{"delete LAST --yes"}, gone: true},
		{name: "page reclaim preview and another page", read: []string{"page", "reclaim", "PARENT", "--dry-run"}, writes: []string{"page title OTHER R$$"}, unseen: true},
		{name: "page reclaim preview and the page itself", read: []string{"page", "reclaim", "PARENT", "--dry-run"}, writes: []string{"page title PARENT R$$"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := newBusySpace(t)
			parent, other := s.create("Parent"), s.create("Other")
			child := s.child(parent, "Child")
			// Pages are read in ID order, so the last is read after the writes.
			names := strings.NewReplacer("PARENT", parent, "CHILD", child, "OTHER", other, "LAST", slices.Max([]string{parent, child, other}))
			named := func(args []string) []string {
				out := slices.Clone(args)
				for i := range out {
					out[i] = names.Replace(out[i])
				}
				return out
			}
			read, writes := named(test.read), named(test.writes)
			state := func(out object) object {
				if len(test.same) == 0 {
					return out
				}
				kept := object{}
				for _, key := range test.same {
					kept[key] = out[key]
				}
				return kept
			}
			before := state(s.run(read...))
			got, wrote, err := s.during(true, writes, read...)
			if err != nil {
				t.Fatal(err)
			}
			if wrote != len(writes) {
				t.Fatal("nothing was written while the page was read", wrote)
			}
			after := state(s.run(read...))
			if reflect.DeepEqual(before, after) && !test.unseen {
				t.Fatal("the write does not show in this read")
			}
			if got = state(got); !reflect.DeepEqual(got, before) && !reflect.DeepEqual(got, after) {
				t.Fatalf("mixed two states\nbefore %v\nduring %v\nafter  %v", before, got, after)
			}
			if test.gone {
				return
			}
			// Writing that never stops still ends in a result.
			if _, wrote, err = s.during(false, writes, read...); err != nil || wrote < len(writes) {
				t.Fatal(wrote, err)
			}
		})
	}
}

// A sub-page attached between a read's steps takes one more read. A page that
// gains one every time ends the command, with nothing changed by it.
func TestReadOfEverMoreSubpagesEnds(t *testing.T) {
	s := newBusySpace(t)
	parent := s.create("Parent")
	s.child(parent, "First")
	create := "subpage create " + parent + " --title Next"
	got, wrote, err := s.during(true, []string{create}, "subpage", "ls", parent)
	if err != nil || wrote != 1 {
		t.Fatal(wrote, err)
	}
	// The state is the one before the attach, or the one after it: never half.
	if children, rows := got["children"].([]any), got["subpages"].([]any); len(children) != len(rows) {
		t.Fatal("mixed two states", got)
	}
	_, wrote, err = s.during(false, []string{create}, "subpage", "ls", parent)
	if !errors.Is(err, errChildrenMoved) || !strings.Contains(err.Error(), "run the command again") {
		t.Fatal(wrote, err)
	}
	if wrote != childReads {
		t.Fatal("unbounded or short", wrote)
	}
	s.run("subpage", "ls", parent)
}

// A page that the store cannot list stays refused, at once and in the same
// words, whether or not anything else is writing.
func TestAFrozenPageIsStillRefused(t *testing.T) {
	s := newBusySpace(t)
	parent, other := s.create("Parent"), s.create("Other")
	child := s.child(parent, "Child")
	key, err := colabstore.ReadKeyring(s.idle.root)
	if err != nil {
		t.Fatal(err)
	}
	defer key.Close()
	store, err := colabstore.Open(t.Context(), s.idle.root, nil)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := store.Snapshot(t.Context(), key, child)
	if err != nil {
		t.Fatal(err)
	}
	// A second original at a taken position freezes its writer stream.
	for _, stream := range snapshot.Streams {
		taken := stream.Updates[0]
		taken.Bytes = append(slices.Clone(taken.Bytes), 0)
		if _, err := store.Append(t.Context(), taken, false); !errors.Is(err, colabstore.ErrConflict) {
			t.Fatal(err)
		}
		break
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"show", parent}, {"show", child}, {"subpage", "ls", parent}, {"ls", "--state", "todo"}} {
		if _, err := s.call(s.idle, args...); !errors.Is(err, colabstore.ErrConflict) {
			t.Fatal(args, err)
		}
		_, wrote, err := s.during(true, []string{"page title " + other + " Renamed"}, args...)
		if !errors.Is(err, colabstore.ErrConflict) || wrote > 1 {
			t.Fatal(args, wrote, err)
		}
	}
}
