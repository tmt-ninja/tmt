package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHerdrBoardSwap(t *testing.T) {
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	dir := t.TempDir()
	t.Setenv("HERDR_SOCKET_PATH", filepath.Join(dir, "socket"))
	t.Setenv("HERDR_PANE_ID", "board")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	core := fakeTMT(t, `case "$*" in
"focus --client --json") echo '{"client":"herdr:test"}';;
"ls --json -- `+sceneMember+`") printf '{"identity":{"id":"%s"},"presence":"active","pane":{"id":"term","location":{"host":"herdr"}}}' "$MEMBER";;
*) exit 9;;
esac`)
	writeRawExecutable(t, filepath.Join(dir, "herdr"), `case "$*" in
"pane list") echo '{"result":{"panes":[{"pane_id":"board"},{"terminal_id":"term","pane_id":"src"}]}}';;
"pane neighbor --pane board --direction left") printf '{"result":{"neighbor":{"neighbor_pane_id":"%s"}}}' "$NEIGHBOR";;
"pane swap --source-pane src --target-pane dst") echo swap >> "$LOG"; printf '{"result":{"swap":{"changed":true,"source_pane_id":"src","target_pane_id":"%s"}}}' "$RECEIPT";;
*) exit 9;;
esac`)
	for _, tc := range []struct {
		neighbor, member, receipt, notice string
		swapped                           bool
	}{
		{"dst", sceneMember, "dst", "Swapped worker", true},
		{"dst", "changed", "dst", "Could not verify", false},
		{"", sceneMember, "dst", "Could not verify", false},
		{"src", sceneMember, "dst", "already beside", false},
		{"dst", sceneMember, "other", "could not swap", true},
	} {
		t.Setenv("LOG", filepath.Join(t.TempDir(), "calls"))
		t.Setenv("MEMBER", tc.member)
		t.Setenv("NEIGHBOR", tc.neighbor)
		t.Setenv("RECEIPT", tc.receipt)
		a := sceneBoard(t, boardLooks()[0].look)
		a.perform(mustParseAction("swap left"))
		runJobs(t, a, core)
		calls, _ := os.ReadFile(os.Getenv("LOG"))
		if a.notice == nil || !strings.Contains(a.notice.text, tc.notice) || (string(calls) == "swap\n") != tc.swapped {
			t.Fatalf("%+v: %+v calls %q", tc, a.notice, calls)
		}
	}
}
