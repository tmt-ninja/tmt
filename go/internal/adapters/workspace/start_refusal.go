package workspace

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// startRefusalLimit is the longest reason that a restore repeats, in bytes.
const startRefusalLimit = 600

// fileClockLag is how far the time of a file may be behind the clock: Linux
// takes it from the last tick of the kernel, of which there are 100 to 1000 a
// second.
const fileClockLag = 10 * time.Millisecond

// startRefusals is a folder that exists only while a restore runs. A resume that
// ends without a running agent leaves its reason there, because its own words go
// to a pane that the person of the restore does not see.
func startRefusals(root home.Root) string { return filepath.Join(root.Dir, "restore-starting") }

func startRefusalFile(root home.Root, name string) string {
	sum := sha256.Sum256([]byte(core.NormalizeName(name)))
	return filepath.Join(startRefusals(root), hex.EncodeToString(sum[:16]))
}

// openStartRefusals begins an empty folder. Without it a restore only says less.
func openStartRefusals(root home.Root) (done func()) {
	remove := func() { _ = os.RemoveAll(startRefusals(root)) }
	remove()
	_ = os.Mkdir(startRefusals(root), 0o700)
	return remove
}

// TellStartRefusal keeps why a start of this member ended, for the restore that
// waits for it. Without a running restore nothing is kept.
func TellStartRefusal(root home.Root, name, reason string) {
	reason = clistyle.Escape(strings.TrimRight(strings.Join(strings.Fields(reason), " "), "."))
	if len(reason) > startRefusalLimit {
		cut := startRefusalLimit
		for cut > 0 && !utf8.RuneStart(reason[cut]) {
			cut--
		}
		reason = reason[:cut] + "…"
	}
	file, err := os.CreateTemp(startRefusals(root), "new-*")
	if err != nil {
		return
	}
	_, err = file.WriteString(reason)
	if closed := file.Close(); err == nil {
		err = closed
	}
	if err == nil {
		err = os.Rename(file.Name(), startRefusalFile(root, name))
	}
	if err != nil {
		_ = os.Remove(file.Name())
	}
}

// startRefusal is the reason that a start asked for at this time left, or "".
func startRefusal(root home.Root, name string, askedAtMs uint64) string {
	path := startRefusalFile(root, name)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || stepTime(info.ModTime().Add(fileClockLag)) < askedAtMs {
		return ""
	}
	reason, err := os.ReadFile(path)
	if err != nil || len(reason) > 2*startRefusalLimit {
		return ""
	}
	return string(reason)
}
