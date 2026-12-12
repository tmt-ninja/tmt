package ops

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// A pasted path of an existing PNG becomes a chip that the head read
// relabels with the image's size; any other paste stays text.
func TestDroppedFilePasteBecomesAChipWithItsHeaderSize(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "shot one.png")
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	png = binary.BigEndian.AppendUint32(png, 640)
	png = binary.BigEndian.AppendUint32(png, 480)
	if err := os.WriteFile(path, png, 0o600); err != nil {
		t.Fatal(err)
	}
	app := sceneBoard(t, boardLooks()[0].look)
	pressKey(app, tui.KeyEnter, 0)
	app.paste("'" + path + "'")
	folds := app.input.text.Folds()
	if len(folds) != 1 || !strings.HasPrefix(folds[0].Label, "shot one.png · ") || app.input.text.String() != fileSendText(path)+" " {
		t.Fatalf("one file chip over the quoted path: %q %+v", app.input.text.String(), folds)
	}
	jobs := app.jobs
	app.jobs = nil
	if len(jobs) != 1 {
		t.Fatalf("one head read: %d", len(jobs))
	}
	jobs[0].work(nil)(app)
	if label := app.input.text.Folds()[0].Label; label != "shot one.png · 640×480 · 24 B ×" {
		t.Fatalf("relabelled chip: %q", label)
	}
	app.paste(" /no/such/file")
	if len(app.input.text.Folds()) != 1 || !strings.HasSuffix(app.input.text.String(), " /no/such/file") {
		t.Fatalf("a missing path stays text: %q", app.input.text.String())
	}
}
