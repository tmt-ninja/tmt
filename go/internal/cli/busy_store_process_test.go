//go:build darwin || linux

package cli

import (
	"regexp"
	"strings"
	"testing"
)

// #9751: while another process wrote, whoami failed, though it only reads, and
// a refused talk named neither the cause nor whether the message was sent.
func TestABusyStoreFailsNoReadAndSaysThatNothingWasSent(t *testing.T) {
	tmt, bin := slowStartTools(t, "claude")
	w := newRestartWorld(t, tmt, bin)
	w.start("worker", "claude")
	pane := w.terminal()
	ended := regexp.MustCompile(`ended:\d`)
	w.say(pane, w.tmt+" name asker; echo ended:$?")
	w.until("the shell has its name", func() bool { return ended.MatchString(w.screen(pane)) })
	conn, err := w.database().Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	exec := func(statement string) {
		t.Helper()
		if _, err := conn.ExecContext(t.Context(), statement); err != nil {
			t.Fatal(err)
		}
	}
	exec("BEGIN IMMEDIATE")
	w.afresh(pane, w.tmt+" whoami; echo ended:$?")
	w.until("whoami answered", func() bool { return ended.MatchString(w.screen(pane)) })
	if screen := w.screen(pane); !strings.Contains(screen, "asker (") || !strings.Contains(screen, "ended:0") {
		t.Errorf("whoami beside another writer:\n%s", screen)
	}
	w.afresh(pane, w.tmt+" talk --no-reply worker hello; echo ended:$?")
	w.until("talk answered", func() bool { return ended.MatchString(w.screen(pane)) })
	screen := w.screen(pane)
	for _, want := range []string{"Could not update identity state. Another process holds the store locked. Nothing was sent", "Run the same command again.", "ended:1"} {
		if !strings.Contains(screen, want) {
			t.Errorf("talk beside another writer does not say %q:\n%s", want, screen)
		}
	}
	exec("ROLLBACK")
	var requests int
	if err := conn.QueryRowContext(t.Context(), "SELECT count(*) FROM request_attempts").Scan(&requests); err != nil {
		t.Fatal(err)
	}
	if requests != 0 || w.prompts("hello") != 0 {
		t.Fatalf("%d requests stored, %d messages typed", requests, w.prompts("hello"))
	}
	// The same command again sends it.
	w.say(pane, w.tmt+" talk --no-reply worker hello")
	w.until("the message is stored", func() bool {
		if err := conn.QueryRowContext(t.Context(), "SELECT count(*) FROM request_attempts").Scan(&requests); err != nil {
			t.Fatal(err)
		}
		return requests == 1
	})
}
