package ops

import "testing"

func TestLookNamesListsEveryToken(t *testing.T) {
	want := "default or a token (text, muted, dim, accent, matrix-batch, matrix-urgent, waiting, working, review, blocked, link, selection, track, unread, keycap, keycap-selected, code, attachment, attachment-ink, conversation); red, amber, green, blue, cyan and magenta still work"
	if got := lookNames(); got != want {
		t.Fatalf("%s", got)
	}
	if !lookKnown("amber") || !lookKnown("default") || lookKnown("orange") {
		t.Fatal("known")
	}
	if !linkScheme("vscode") || !linkScheme("x+y.z-1") || linkScheme("1x") || linkScheme("") || linkScheme("A") {
		t.Fatal("scheme")
	}
}
