package pagecmd

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/serve"
)

// Without a serve the list says what the content and the kept times say, and
// keeps nothing. With one it says what the serve's list says, which stamps.
func TestListWithWorkSaysTheStatusAndTheTimes(t *testing.T) {
	c, run := testLocalCommand(t)
	create := func(title string) string { return run("create", "--title", title, "--no-open")["pageId"].(string) }
	todo := func(page string, checked bool) string {
		block := run("block", "insert", page, "--type", "todo", "--text", "Pack")["blockIds"].([]any)[0].(string)
		run("block", "props", page, block, "--set", fmt.Sprintf("checked=%v", checked))
		return block
	}
	done, open, blocked, asks := create("Done"), create("Open"), create("Blocked"), create("Asks")
	packed := todo(done, true)
	todo(open, false)
	run("set", blocked, "--blocked", "No key")
	run("block", "insert", asks, "--type", "question", "--text", "Which day?", "--props", `{"kind":"short","description":"For the review."}`)

	db, err := sql.Open("sqlite", filepath.Join(c.root, "colab", "space.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sets := func(statement string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), statement, args...); err != nil {
			t.Fatal(err)
		}
	}
	times := func() (n int) {
		t.Helper()
		if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM work_observed").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	sets("UPDATE pages SET last_update_at_ms=5000")
	read := func() map[string]object {
		t.Helper()
		out := map[string]object{}
		for _, row := range run("ls", "--work")["pages"].([]any) {
			out[row.(object)["pageId"].(string)], _ = row.(object)["summary"].(object)
		}
		return out
	}
	check := func(when string, rows map[string]object, asked string, doneAt, packedAt, blockedAt any) {
		t.Helper()
		for page, want := range map[string]string{done: "done", open: "discussing", blocked: "blocked", asks: asked} {
			if rows[page]["status"] != want {
				t.Errorf("%s: %v, want %s", when, rows[page], want)
			}
		}
		first := rows[done]["todos"].([]any)[0].(object)
		if first["id"] != packed || first["doneAtMs"] != packedAt || rows[done]["doneAtMs"] != doneAt || rows[blocked]["blockedSinceMs"] != blockedAt {
			t.Errorf("%s: %v %v", when, rows[done], rows[blocked])
		}
		if rows[open]["doneAtMs"] != nil || rows[open]["todos"].([]any)[0].(object)["doneAtMs"] != nil {
			t.Errorf("%s: open work has a time: %v", when, rows[open])
		}
	}
	// Nobody has checked here whether the question is answered.
	check("a space without times", read(), "unchecked", nil, nil, nil)
	if n := times(); n != 0 {
		t.Fatalf("a list without a serve kept %d times", n)
	}
	sets("INSERT INTO work_observed VALUES(?,'done',7),(?,'done',8),(?,'blocked',9),(?,'done',10)", done, done+":"+packed, blocked, open)
	check("kept times", read(), "unchecked", 7.0, 8.0, 9.0)
	if n := times(); n != 4 {
		t.Fatalf("a list without a serve left %d times", n)
	}
	sets("DELETE FROM work_observed")

	app, err := serve.ReadApp(fstest.MapFS{
		"index.html":    {Data: []byte(`<head></head><script src="./assets/owner.js"></script>`)},
		"renderer.html": {Data: []byte("opaque")}, "mockup-renderer.html": {Data: []byte("opaque")}, "reader.html": {Data: []byte("<head></head>")},
		"assets/owner.js": {Data: []byte("owner")}, "assets/recovery.js": {Data: []byte("reconnect")}, "assets/app.css": {Data: []byte("body{}")},
	})
	if err != nil {
		t.Fatal(err)
	}
	s, err := serve.Bind(t.Context(), c.root, c.exe, app)
	if err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- s.Run(context.Background(), "attached") }()
	t.Cleanup(func() {
		s.Stop()
		if err := <-ended; err != nil {
			t.Error(err)
		}
	})
	// A list begins no page after half a second, so on a slow computer it takes one for each page.
	whole := func(rows map[string]object) bool {
		return rows[asks]["status"] == "needs-you" && rows[done]["doneAtMs"] != nil && rows[blocked]["blockedSinceMs"] != nil
	}
	deadline := time.Now().Add(30 * time.Second)
	rows := read()
	for ; !whole(rows) && time.Now().Before(deadline); rows = read() {
		time.Sleep(20 * time.Millisecond)
	}
	check("beside a serve", rows, "needs-you", 5000.0, 5000.0, 5000.0)
	if n := times(); n != 3 {
		t.Fatalf("the serve kept %d times", n)
	}
}
