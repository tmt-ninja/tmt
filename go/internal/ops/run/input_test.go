package run

import (
	"os"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func pipedReader(t *testing.T) (*inputReader, *os.File) {
	t.Helper()
	in, out, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	r := &inputReader{in: in, events: make(chan []tui.Event, 64)}
	// A file closes only after the wait for it ended.
	t.Cleanup(func() { r.hold(); in.Close(); out.Close() })
	if err := r.start(); err != nil {
		t.Fatal(err)
	}
	return r, out
}

func typeInto(t *testing.T, out *os.File, text string) {
	t.Helper()
	if _, err := out.WriteString(text); err != nil {
		t.Fatal(err)
	}
}

func takeKeys(t *testing.T, r *inputReader) (typed string) {
	t.Helper()
	select {
	case batch := <-r.events:
		for _, event := range batch {
			typed += string(event.Key.Code.Char)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no input arrived")
	}
	return typed
}

func TestAHeldReaderLeavesTypingInTheTerminal(t *testing.T) {
	r, out := pipedReader(t)
	typeInto(t, out, "a")
	if got := takeKeys(t, r); got != "a" {
		t.Fatalf("read %q", got)
	}
	if kept, quiet := r.hold(); !quiet || len(kept) != 0 {
		t.Fatalf("an idle terminal holds as %v, %v", kept, quiet)
	}
	typeInto(t, out, "bc")
	raw := make([]byte, 8)
	if n, err := r.in.Read(raw); err != nil || string(raw[:n]) != "bc" {
		t.Fatalf("the next process reads %q, %v", raw[:n], err)
	}
	if err := r.start(); err != nil {
		t.Fatal(err)
	}
	typeInto(t, out, "d")
	if got := takeKeys(t, r); got != "d" {
		t.Fatalf("after a reload that did not run it read %q", got)
	}
}

func TestAHeldReaderReturnsWhatItRead(t *testing.T) {
	for raw, want := range map[string]int{"xy": 2, "\x1b[": 0} {
		r, out := pipedReader(t)
		typeInto(t, out, raw)
		var kept []tui.Event
		quiet := true
		for deadline := time.Now().Add(5 * time.Second); quiet && time.Now().Before(deadline); {
			kept, quiet = r.hold()
			if err := r.start(); err != nil {
				t.Fatal(err)
			}
		}
		if quiet || len(kept) != want {
			t.Errorf("%q held as %v, quiet %v", raw, kept, quiet)
		}
	}
}

func TestAHeldReaderOfAnEndedTerminalDoesNotStartAgain(t *testing.T) {
	r, out := pipedReader(t)
	out.Close()
	for !r.ended {
		if _, quiet := r.hold(); quiet && r.ended {
			t.Fatal("an ended terminal is quiet")
		}
		if err := r.start(); err != nil {
			t.Fatal(err)
		}
	}
	if _, open := <-r.events; open {
		t.Fatal("the loop must see the end")
	}
	if _, quiet := r.hold(); quiet {
		t.Fatal("an ended terminal is quiet")
	}
}

func TestAReaderThatCannotWaitStillReads(t *testing.T) {
	closed, out, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	out.Close()
	closed.Close()
	r := &inputReader{in: closed, events: make(chan []tui.Event, 64)}
	if err := r.start(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-r.blind:
	case <-time.After(5 * time.Second):
		t.Fatal("the reader did not notice")
	}
	if _, quiet := r.hold(); !quiet {
		t.Fatal("a reload must not wait for a reader that cannot stop")
	}
}
