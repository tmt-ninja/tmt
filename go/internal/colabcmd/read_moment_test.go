package colabcmd

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/colabpages"
)

// A read shows the space as it was when the read began. Here another process
// commits each time that the read decodes a page, so between any two of its
// steps, as constant writing does. The writes go through a running serve.
func TestAReadShowsOneStateWhileOthersWrite(t *testing.T) {
	c, run := testLocalCommand(t)
	parent := run("page", "create", "--title", "Parent", "--no-open")["pageId"].(string)
	child := run("subpage", "create", parent, "--title", "Child")["childPage"].(string)
	c.stdin = strings.NewReader("<p>Text.</p>")
	html := run("page", "create", "--html", "--layout", "column", "--reason", "Preview", "--title", "HTML", "--file", "-", "--no-open")["pageId"].(string)
	serveLocalCommand(t, c)
	for _, test := range []struct {
		name, written string
		args          []string
	}{
		{"show", parent, []string{"show", parent}},
		{"subpage ls", child, []string{"subpage", "ls", parent}},
		{"ls", child, []string{"ls", "--work"}},
		{"storage", child, []string{"storage"}},
		{"page read", child, []string{"page", "read", child}},
		{"reclaim preview", html, []string{"page", "reclaim", html, "--dry-run"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			writer := startWriter(t, c, test.written)
			before := run(test.args...)
			var out bytes.Buffer
			reader := command{root: c.root, exe: writer.decoder, core: c.core, out: &out, json: true}
			if err := reader.local(t.Context(), test.args); err != nil {
				t.Fatal(err)
			}
			var got object
			if err := json.Unmarshal(out.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, before) {
				t.Errorf("not the state at the start\n got %v\nwant %v", got, before)
			}
			if after := run(test.args...); reflect.DeepEqual(after, before) {
				t.Error("no write during the read changed what it shows")
			}
		})
	}
}

// A page whose writer signed two versions of one change is frozen. That is no
// matter of the moment, so the read still refuses it.
func TestAReadStillRefusesAFrozenPage(t *testing.T) {
	c, run := testLocalCommand(t)
	id := run("page", "create", "--title", "Frozen", "--no-open")["pageId"].(string)
	db, err := sql.Open("sqlite", filepath.Join(c.root, "colab", "space.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(t.Context(), "UPDATE streams SET frozen=1 WHERE page=?", id); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"show", id}, {"ls", "--work"}} {
		if err := c.local(t.Context(), args); !errors.Is(err, colabstore.ErrConflict) {
			t.Errorf("%v: %v", args, err)
		}
	}
}

// pageWriter is another process that changes a page on demand. A command that
// has decoder as its executable demands it before each decode.
type pageWriter struct{ decoder string }

func startWriter(t *testing.T, c *command, page string) pageWriter {
	t.Helper()
	dir := t.TempDir()
	pipe := func(name string) *os.File {
		path := filepath.Join(dir, name)
		if out, err := exec.CommandContext(t.Context(), "/usr/bin/mkfifo", "-m", "600", path).CombinedOutput(); err != nil {
			t.Fatalf("mkfifo: %v %s", err, out)
		}
		file, err := os.OpenFile(path, os.O_RDWR, 0) // never waits for the other end
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { file.Close() })
		return file
	}
	ask, told := pipe("ask"), pipe("told")
	cmd := exec.CommandContext(t.Context(), c.exe, "__writer", c.root, page)
	cmd.Env = append([]string{"HOME=" + t.TempDir(), "TMT_HOME=" + c.root, "PATH=", "LANG=C"}, colabpages.Env()...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = ask, told, os.Stderr
	if err := clitest.Start(cmd); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	if line, err := bufio.NewReader(told).ReadString('\n'); err != nil || line != "ready\n" {
		t.Fatal(line, err)
	}
	w := pageWriter{filepath.Join(dir, "decoder")}
	script := fmt.Sprintf("#!/bin/sh\nset -e\necho write > '%s'\nread -r line < '%s'\n[ \"$line\" = written ]\nexec '%s' \"$@\"\n", ask.Name(), told.Name(), c.exe)
	if err := clitest.LinkScript(w.decoder, script); err != nil {
		t.Fatal(err)
	}
	return w
}

// renamePage is the writer's process. It answers once a change is stored.
func renamePage(root, page string) int {
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	c := command{root: root, exe: exe, core: "/nonexistent/tmt", out: io.Discard, json: true}
	fmt.Println("ready")
	for asked := bufio.NewScanner(os.Stdin); asked.Scan(); {
		if err := c.local(context.Background(), []string{"page", "title", page, "Title " + newID()}); err != nil {
			fmt.Fprintln(os.Stderr, "the writer:", err)
			return 1
		}
		fmt.Println("written")
	}
	return 0
}
