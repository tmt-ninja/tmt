package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// A file dropped on the board (the terminal's bracketed paste of its path)
// lands in the selected conversation's composer with the list or the
// transcript focused, keeping the draft, as on the Rust board (#7781).
func TestDroppedFileReachesTheComposerFromAnyFocus(t *testing.T) {
	file := filepath.Join(t.TempDir(), "notes.md")
	if err := os.WriteFile(file, []byte("# notes\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, focus := range []int{0, 1} {
		a := sceneBoard(t, boardLooks()[0].look)
		drawSized(a, 160, 40)
		// A draft kept from earlier, then the composer closed.
		pressKey(a, tui.KeyEnter, 0)
		if a.input == nil || a.input.draftKey == nil {
			t.Fatal("Enter did not open the selected member's composer")
		}
		a.paste("draft before the drop ")
		pressKey(a, tui.KeyEsc, 0)
		if a.input != nil {
			t.Fatal("Esc did not close the composer")
		}
		a.focus = focus
		drawSized(a, 160, 40)
		a.paste(file)
		a.jobs = nil
		if a.input == nil || a.input.draftKey == nil {
			t.Fatalf("focus %d: the drop did not open the composer (notice %+v)", focus, a.notice)
		}
		text := a.input.text.String()
		if !strings.Contains(text, "draft before the drop") || !strings.Contains(text, file) {
			t.Fatalf("focus %d: composer holds %q", focus, text)
		}
	}
	// A paste that is not a dropped file stays out of a closed composer.
	a := sceneBoard(t, boardLooks()[0].look)
	drawSized(a, 160, 40)
	a.paste("just words")
	if a.input != nil {
		t.Fatal("plain text opened the composer")
	}
}
