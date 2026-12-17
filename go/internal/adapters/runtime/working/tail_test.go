//go:build darwin || linux

package working

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func appendFile(t *testing.T, path, text string) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString(text); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestReadAppendedFollowsCompleteLines(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	ctx := context.Background()
	path := filepath.Join(dir, "s", "t.jsonl")
	if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if read, err := ReadAppended(ctx, root, "s/t.jsonl", nil); read != nil || err != nil {
		t.Fatalf("missing file is no state: %v %v", read, err)
	}
	appendFile(t, path, "one\ntwo\npart")
	first, err := ReadAppended(ctx, root, "s/t.jsonl", nil)
	if err != nil || !first.Reset || len(first.Lines) != 2 || string(first.Lines[1]) != "two" {
		t.Fatalf("first read %+v %v", first, err)
	}
	appendFile(t, path, "ial\nthree\n")
	next, err := ReadAppended(ctx, root, "s/t.jsonl", &first.Next)
	if err != nil || next.Reset || len(next.Lines) != 2 || string(next.Lines[0]) != "partial" {
		t.Fatalf("catch-up %+v %v", next, err)
	}
	same, _ := ReadAppended(ctx, root, "s/t.jsonl", &next.Next)
	if len(same.Lines) != 0 || same.Next != next.Next {
		t.Fatalf("no growth %+v", same)
	}
	// Replaced file: a new inode starts over.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	appendFile(t, path, "fresh\n")
	replaced, _ := ReadAppended(ctx, root, "s/t.jsonl", &next.Next)
	if !replaced.Reset || len(replaced.Lines) != 1 || string(replaced.Lines[0]) != "fresh" {
		t.Fatalf("replaced %+v", replaced)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := ReadAppended(cancelled, root, "s/t.jsonl", nil); err == nil {
		t.Fatal("a cancelled read is an error")
	}
	if read, err := ReadAppended(ctx, root, "../escape.jsonl", nil); read != nil || err != nil {
		t.Fatal("an invalid locator is no state")
	}
}

func TestReadAppendedIsBounded(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	path := filepath.Join(dir, "t.jsonl")
	line := strings.Repeat("x", 1023) + "\n"
	appendFile(t, path, strings.Repeat(line, 600)) // 600 KiB
	first, err := ReadAppended(context.Background(), root, "t.jsonl", nil)
	if err != nil || !first.Reset {
		t.Fatal(err)
	}
	if got := len(first.Lines) * len(line); got > MaxRead {
		t.Fatalf("look-back read %d bytes", got)
	}
	if first.Next.Offset != uint64(600*len(line)) {
		t.Fatalf("look-back ends at %d", first.Next.Offset)
	}
	// One line longer than the bound is skipped, not read forever.
	appendFile(t, path, strings.Repeat("y", MaxRead+10)+"\nafter\n")
	skip, _ := ReadAppended(context.Background(), root, "t.jsonl", &first.Next)
	if len(skip.Lines) != 0 {
		t.Fatalf("over-long line returned %d lines", len(skip.Lines))
	}
	rest, _ := ReadAppended(context.Background(), root, "t.jsonl", &skip.Next)
	if len(rest.Lines) == 0 || string(rest.Lines[len(rest.Lines)-1]) != "after" {
		t.Fatalf("after the long line %q", rest.Lines)
	}
}
