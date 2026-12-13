package run

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ops"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func TestUIDrawsTheBoardOnItsTerminalAndQuitsOnQ(t *testing.T) {
	root := t.TempDir()
	script := "#!/bin/sh\ncase \"$1\" in\n" +
		"config) printf '%s\\n' '{\"paths\":{\"global\":\"" + filepath.Join(root, "config.toml") + "\"}}' ;;\n" +
		"room) printf '%s\\n' '{\"rooms\":[]}' ;;\n" +
		"ls) printf '%s\\n' '{\"identities\":[]}' ;;\n" +
		"api) cat >/dev/null; printf '%s\\n' '{\"identityId\":\"33333333-3333-4333-8333-333333333333\",\"name\":\"Owner\"}' ;;\n" +
		"*) exit 9 ;;\nesac\n"
	// Hosted keys already configured: no first-run guide over the board.
	if err := os.WriteFile(filepath.Join(root, "ops.toml"), []byte("[hosted]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(root, "tmt")
	if err := os.WriteFile(executable, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMT_EXECUTABLE", executable)
	// The view hint goes to a private cache, never the person's.
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	master, slave, err := sys.OpenPTY(100, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	defer slave.Close()
	status := make(chan int, 1)
	go func() {
		status <- Main([]string{"tmt-ops", "ui"}, ops.Streams{Stdin: slave, Stdout: slave, Stderr: slave})
	}()
	output := make(chan []byte, 64)
	go func() {
		buffer := make([]byte, 8192)
		for {
			n, err := master.Read(buffer)
			if n > 0 {
				output <- append([]byte(nil), buffer[:n]...)
			}
			if err != nil {
				close(output)
				return
			}
		}
	}()
	var seen []byte
	until := func(want string) {
		t.Helper()
		deadline := time.After(10 * time.Second)
		for !bytes.Contains(seen, []byte(want)) {
			select {
			case chunk, ok := <-output:
				if !ok {
					t.Fatalf("terminal closed before %q: %q", want, seen)
				}
				seen = append(seen, chunk...)
			case <-deadline:
				t.Fatalf("no %q within 10s: %q", want, seen)
			}
		}
	}
	until("\x1b[?1049h")
	// The first read landed and was drawn: the board may move the cursor
	// between words, so read the decoded screen, not the raw bytes.
	drawn := func() bool {
		frame := tui.TerminalScreenFromSnapshot(100, 24, seen).Frame()
		for row := range frame.Rows {
			var line strings.Builder
			for column := range frame.Cols {
				cell, _ := frame.Cell(column, row)
				if cell.Text == "" && !cell.Continuation {
					line.WriteByte(' ')
				}
				line.WriteString(cell.Text)
			}
			if strings.Contains(line.String(), "Common pool") {
				return true
			}
		}
		return false
	}
	deadline := time.After(10 * time.Second)
	for !drawn() {
		select {
		case chunk, ok := <-output:
			if !ok {
				t.Fatalf("terminal closed before Common pool was drawn: %q", seen)
			}
			seen = append(seen, chunk...)
		case <-deadline:
			t.Fatalf("Common pool not drawn within 10s: %q", seen)
		}
	}
	if _, err := master.Write([]byte("q")); err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-status:
		if code != 0 {
			t.Fatalf("status %d", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("q did not leave the board within 10s")
	}
	until("\x1b[?1049l") // the terminal was given back
	if _, err := os.Stat(filepath.Join(cache, "tmt-ops", "board", "view.json")); err != nil {
		t.Fatalf("the last view was written on exit: %v", err)
	}
}
