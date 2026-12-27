package page

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
)

// Only content that one writer wrote and signed is decoded in the process that
// holds that writer's key. Any other byte sends the whole page to a child.
func TestOnlyAWritersOwnContentIsEditedWithoutAChild(t *testing.T) {
	f := setup(t)
	dir := t.TempDir()
	program, ran := filepath.Join(dir, "colab"), filepath.Join(dir, "ran")
	exe, err := os.Executable()
	check(t, err)
	check(t, os.WriteFile(program, []byte(fmt.Sprintf("#!/bin/sh\n: > '%s'\nexec '%s' \"$@\"\n", ran, exe)), 0o700))
	f.Decoder, err = colabdecoder.NewOwner(program)
	check(t, err)
	mine := id(5)
	check(t, f.Create(t.Context(), mine, f.local, Object{"html": "first", "meta": Object{"title": "Mine"}}))
	op := 20
	// prepared reports whether this writer's next edit was made here.
	prepared := func(page string, w Writer, source string) (here bool) {
		t.Helper()
		v, err := f.Read(t.Context(), page)
		check(t, err)
		op++
		if err := os.Remove(ran); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		p, err := f.PrepareContent(t.Context(), v, w, id(op), colabdecoder.ContentEdit{Source: source})
		check(t, err)
		_, err = os.Stat(ran)
		here = os.IsNotExist(err)
		_, _, err = f.Commit(t.Context(), p)
		check(t, err)
		v, err = f.restarted(t).Read(t.Context(), page)
		check(t, err)
		if v.Content["html"] != source {
			t.Fatalf("the page shows %v", v.Content["html"])
		}
		return here
	}
	if !prepared(mine, f.local, "second") || !prepared(mine, f.local, "third") {
		t.Fatal("the writer's own page needs a child")
	}
	v, err := f.Read(t.Context(), mine)
	check(t, err)
	_, err = f.AdvanceEpoch(t.Context(), v, id(60), rotatedAt)
	check(t, err)
	if !prepared(mine, f.local, "in a new epoch") {
		t.Fatal("an own baseline needs a child")
	}
	if prepared(mine, f.other, "by another device") {
		t.Fatal("another writer's page was decoded here")
	}
	if prepared(mine, f.local, "after another device") {
		t.Fatal("a page with one foreign update was decoded here")
	}
}

// A stored update that is not what this writer signed never reaches a decoder.
func TestATamperedOwnUpdateIsRefused(t *testing.T) {
	f := setup(t)
	mine := id(5)
	check(t, f.Create(t.Context(), mine, f.local, Object{"html": "first", "meta": Object{"title": "Mine"}}))
	db := f.database(t)
	var payload []byte
	check(t, db.QueryRowContext(t.Context(), "SELECT payload FROM receipts WHERE page=? AND namespace='content' ORDER BY rowid DESC LIMIT 1", mine).Scan(&payload))
	payload[len(payload)-1] ^= 1
	_, err := db.ExecContext(t.Context(), "UPDATE receipts SET payload=? WHERE page=? AND namespace='content'", payload, mine)
	check(t, err)
	if v, err := f.restarted(t).Read(t.Context(), mine); err == nil {
		t.Fatal("the page was read", v.Content["html"])
	}
}
