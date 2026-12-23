package colabcmd

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// duringRead is a file beside a reader's executable that names a socket. The
// reader's first decoder child connects to it and goes on when the test hangs
// up, so what the test does until then falls between two reads of the store.
const duringRead = "during-read"

func pauseDuringRead() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	file := filepath.Join(filepath.Dir(exe), duringRead)
	socket, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err = errors.Join(err, os.Remove(file)); err != nil {
		return err
	}
	conn, err := net.Dial("unix", string(socket))
	if err != nil {
		return err
	}
	defer conn.Close()
	_, err = io.Copy(io.Discard, conn)
	return err
}

// readerBeside is an installation with a second program that only reads.
type readerBeside struct {
	*installation
	dir string
}

func newReaderBeside(t *testing.T) *readerBeside {
	t.Helper()
	w := newInstallation(t)
	w.install("1.0.0")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(w.prefix, "reader")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(exe, filepath.Join(dir, "tmt-colab")); err != nil {
		t.Fatal(err)
	}
	return &readerBeside{w, dir}
}

func (r *readerBeside) json(args ...string) object {
	r.t.Helper()
	out, _ := r.command(append(args, "--json")...)
	var got object
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		r.t.Fatal(args, err, out)
	}
	return got
}

// forgetCopies makes the next reader decode: stored copies are optional.
func (r *readerBeside) forgetCopies() {
	r.t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(r.root, "colab", "space.db")+"?mode=rw&_pragma=busy_timeout(5000)")
	if err != nil {
		r.t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("DELETE FROM page_views"); err != nil {
		r.t.Fatal(err)
	}
}

// read runs a command, and write in the middle of it.
func (r *readerBeside) read(args, write []string) (stdout, stderr string, err error) {
	r.t.Helper()
	r.forgetCopies()
	socket := filepath.Join(r.root, duringRead)
	listener, err := net.Listen("unix", socket)
	if err != nil {
		r.t.Fatal(err)
	}
	defer listener.Close()
	if err := os.WriteFile(filepath.Join(r.dir, duringRead), []byte(socket), 0o600); err != nil {
		r.t.Fatal(err)
	}
	cmd := exec.CommandContext(r.t.Context(), filepath.Join(r.dir, "tmt-colab"), append(slices.Clone(args), "--json")...)
	cmd.Env = []string{"HOME=" + r.home, "TMT_HOME=" + r.root, "TMT_EXECUTABLE=" + filepath.Join(r.prefix, "bin", "tmt"), "PATH=", "LANG=C"}
	var errs strings.Builder
	cmd.Stderr = &errs
	var out []byte
	var readErr error
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		defer listener.Close() // ends Accept if the reader decoded nothing
		out, readErr = clitest.Output(cmd)
	}()
	conn, err := listener.Accept()
	if err != nil {
		<-ended
		r.t.Fatalf("%v read no page: %v %v %s", args, err, readErr, errs.String())
	}
	defer conn.Close()
	r.json(write...)
	select {
	case <-ended:
		r.t.Fatalf("%v ended before %v did: %v %s", args, write, readErr, errs.String())
	default:
	}
	conn.Close()
	<-ended
	return string(out), errs.String(), readErr
}

// A read command answers although another process writes while it reads, and
// all of its answer is of one moment: here the one after the write (#8753).
func TestReadsAnswerWhileAnotherProcessWrites(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"stopped", "served"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			r := newReaderBeside(t)
			var ids []string
			create := func(title string, more ...string) string {
				id := r.json(append([]string{"page", "create", "--title", title, "--no-open"}, more...)...)["pageId"].(string)
				ids = append(ids, id)
				return id
			}
			parent, child, other := create("Parent"), create("Child"), create("Other")
			html := create("HTML", "--html", "--layout", "column", "--reason", "Preview")
			r.json("subpage", "attach", parent, child)
			if mode == "served" {
				r.start()
			}
			// A list reads its pages in this order, so this one is not read yet.
			last := slices.Max(ids)
			check := func(args []string, write ...string) {
				t.Helper()
				out, stderr, err := r.read(args, write)
				if err != nil {
					t.Errorf("%v during %v: %v %s", args, write[:2], err, stderr)
					return
				}
				var got object
				if err := json.Unmarshal([]byte(out), &got); err != nil {
					t.Fatal(err, out)
				}
				want := r.json(args...)
				for _, size := range []string{"dbBytes", "dbFreeBytes"} {
					delete(got, size)
					delete(want, size)
				}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("%v during %v mixes two moments:\n%v\n%v", args, write[:2], got, want)
				}
			}
			insert := func(page string) []string {
				return []string{"block", "insert", page, "--type", "paragraph", "--text", "x"}
			}
			for _, page := range []string{other, parent, child} {
				check([]string{"show", parent}, insert(page)...)
			}
			check([]string{"show", parent}, "page", "state", child, "done")
			check([]string{"show", parent}, "page", "create", "--title", "New", "--no-open")
			check([]string{"subpage", "ls", parent}, insert(other)...)
			check([]string{"subpage", "ls", parent}, "archive", other)
			r.json("unarchive", other)
			for _, args := range [][]string{{"ls"}, {"ls", "--work"}, {"ls", "--state", "todo"}} {
				check(args, "page", "title", last, "Renamed during "+strings.Join(args, " "))
			}
			check([]string{"page", "reclaim", html, "--dry-run"}, insert(other)...)
			check([]string{"storage"}, "page", "title", last, "Renamed during storage")
			check([]string{"storage", "reclaim", "--dry-run"}, insert(other)...)
			// Last, for each takes a page away.
			slices.Sort(ids)
			check([]string{"storage"}, "delete", ids[3], "--yes")
			check([]string{"ls", "--work"}, "delete", ids[2], "--yes")
		})
	}
}

// What is really wrong stays an answer of its own.
func TestAReadRefusesWhatIsGone(t *testing.T) {
	t.Parallel()
	r := newReaderBeside(t)
	id := r.json("page", "create", "--title", "Gone", "--no-open")["pageId"].(string)
	_, stderr, err := r.read([]string{"show", id}, []string{"delete", id, "--yes"})
	if err == nil || !strings.Contains(stderr, "COLAB_PAGE_DELETED") {
		t.Fatal(err, stderr)
	}
}
