//go:build powercut && linux

package page

import (
	"bytes"
	"context"
	"database/sql"
	little "encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// A power cut takes everything that the disk was not told to keep. Linux's
// log-writes device keeps every write and flush of a file system in order.
// go/scripts/power-cut.sh runs TestPowerCutWrites on such a device, and then
// TestPowerCutReplay, which makes the disk as it was at every single flush,
// mounts it and opens both stores. No point is chosen at random or left out.

const powerCutSteps = 160

func powerCutPath(t *testing.T, name string) string {
	t.Helper()
	path := os.Getenv("TMT_POWER_CUT_" + name)
	if path == "" {
		t.Fatal("go/scripts/power-cut.sh runs this test; TMT_POWER_CUT_" + name + " is not set")
	}
	return path
}

// TestPowerCutWrites types, writes back, edits from commands and removes old
// trash. After each step it marks the device's log: from there on the step may
// not be lost, whichever of the two stores has it.
func TestPowerCutWrites(t *testing.T) {
	root := filepath.Join(powerCutPath(t, "MOUNT"), "data")
	check(t, os.Mkdir(root, 0o700))
	pagestore.FastForTests = false
	space := openSpace(t, root)
	enc, err := colabmodel.EncryptionPublicKey([32]byte{9})
	check(t, err)
	for _, w := range []Writer{space.local, space.other} {
		check(t, space.Store.RegisterOwnerDevice(t.Context(), space.Key, w.ID, colabmodel.SigningPublicKey(w.Seed), enc, colabmodel.MaxTimestamp))
	}
	f := typistOn(t, space)
	texts, home := []string{f.text}, t.TempDir()
	confirm := func() {
		check(t, tool(home, "dmsetup", "message", powerCutPath(t, "DEVICE"), "0", "mark", strconv.Itoa(len(texts)-1)))
	}
	confirm()
	tidy := time.Now()
	for n := range powerCutSteps {
		switch {
		case n%10 == 4:
			check(t, f.WriteBack(t.Context(), id(typedPage)))
			if got := f.stored(); got != f.text {
				t.Fatalf("without any cut the page reads %.200q, and not %.200q", got, f.text)
			}
		case n%20 == 9: // a command, which reads the page first
			v, err := f.Read(t.Context(), id(typedPage))
			check(t, err)
			f.text = fmt.Sprintf("Command %d. %s", n, f.text)
			_, err = f.edit(v, f.text)
			check(t, err)
			// The command has its answer. The tab hears of the edit only then, as
			// that writes to the disk too and would hide what is not there yet.
			texts = append(texts, f.text)
			confirm()
			_, err = f.Read(t.Context(), id(typedPage))
			check(t, err)
			continue
		case n%20 == 15: // a block comes and goes, and its trash is removed later
			v, err := f.Read(t.Context(), id(typedPage))
			check(t, err)
			_, err = f.batch(v, Object{"op": "insert", "id": id(100 + n), "type": "paragraph", "text": strings.Repeat("Removed. ", 500)})
			check(t, err)
			v, err = f.Read(t.Context(), id(typedPage))
			check(t, err)
			_, err = f.batch(v, Object{"op": "delete", "id": id(100 + n)})
			check(t, err)
			_, err = f.Read(t.Context(), id(typedPage))
			check(t, err)
		case n%20 == 17:
			tidy = tidy.Add(8 * 24 * time.Hour)
			f.Pages.Tend(t.Context(), tidy, func() ([]string, error) { return []string{id(typedPage)}, nil })
			f.join() // a writer is forgotten after thirty days
		default:
			f.typed(fmt.Sprintf("%d ", n))
		}
		texts = append(texts, f.text)
		confirm()
	}
	raw, err := json.Marshal(texts)
	check(t, err)
	check(t, os.WriteFile(powerCutPath(t, "TEXTS"), raw, 0o600))
}

// TestPowerCutReplay opens the disk of every cut. What was confirmed before it
// is there, what was not is there whole or not at all, and both stores say the
// same.
func TestPowerCutReplay(t *testing.T) {
	pagestore.FastForTests = true // what is written to a copy of the disk is not looked at again
	raw, err := os.ReadFile(powerCutPath(t, "TEXTS"))
	check(t, err)
	var texts []string
	check(t, json.Unmarshal(raw, &texts))
	disk, err := os.OpenFile(powerCutPath(t, "DISK"), os.O_RDWR, 0)
	check(t, err)
	defer disk.Close()
	log, err := os.Open(powerCutPath(t, "LOG"))
	check(t, err)
	defer log.Close()

	confirmed, cuts, changed, failed, ended := -1, 0, true, 0, false
	cut := func(entry int) {
		if confirmed < 0 || !changed {
			return // the space is not made yet, or the disk is as at the last cut
		}
		changed = false
		cuts++
		if !t.Run(fmt.Sprintf("entry %d after step %d", entry, confirmed), func(t *testing.T) {
			got := afterPowerCut(t, disk)
			if !slices.Contains(texts[confirmed:min(confirmed+2, len(texts))], got) {
				t.Errorf("the page reads %.200q, confirmed was %.200q", got, texts[confirmed])
			}
		}) {
			if failed++; failed == 5 {
				t.Fatal("five cuts lost something; the rest is not looked at")
			}
		}
	}
	check(t, replayWrites(log, func(entry int, w loggedWrite) error {
		if w.mark == "dm-log-writes-end" { // the device is gone, after the unmount
			ended = true
			cut(entry)
			return nil
		}
		if w.mark != "" {
			step, err := strconv.Atoi(w.mark)
			// What is in the log by now is on the disk, so the step has to be.
			confirmed, changed = step, true
			cut(entry)
			return err
		}
		// A flush keeps what came before it, not yet its own data.
		if w.flush {
			cut(entry)
		}
		if len(w.data) > 0 {
			changed = true
			if _, err := disk.WriteAt(w.data, w.at); err != nil {
				return err
			}
		}
		if w.fua {
			cut(entry)
		}
		return nil
	}))
	if !ended || confirmed != len(texts)-1 || cuts < len(texts) {
		t.Fatalf("%d cuts up to step %d of %d: the log is not complete", cuts, confirmed, len(texts)-1)
	}
	t.Logf("%d power cuts over %d steps", cuts, len(texts)-1)
}

// afterPowerCut starts Colab on a copy of the disk and reads the page.
func afterPowerCut(t *testing.T, disk *os.File) string {
	t.Helper()
	dir := t.TempDir()
	image, mount := filepath.Join(dir, "cut.img"), filepath.Join(dir, "mount")
	copied, err := os.Create(image)
	check(t, err)
	_, err = disk.Seek(0, io.SeekStart)
	check(t, err)
	_, err = io.Copy(copied, disk)
	check(t, errors.Join(err, copied.Close(), os.Mkdir(mount, 0o700)))
	check(t, tool(dir, "mount", "-o", "loop", image, mount))
	t.Cleanup(func() {
		// Cleanups run last first: the stores are closed by now.
		if err := tool(dir, "umount", mount); err != nil {
			t.Error(err)
		}
	})
	root := filepath.Join(mount, "data")
	for _, name := range []string{"space.db", pagestore.DatabaseName} {
		readsWhole(t, filepath.Join(root, "colab", name))
	}
	f := openSpace(t, root)
	f.startPages(t) // writes back what was typed, as a new serve does
	v, err := f.Read(t.Context(), id(typedPage))
	check(t, err)
	stored, err := f.readStored(t.Context(), id(typedPage))
	check(t, err)
	text := blockText(t, v)
	if blockText(t, stored) != text || f.format(t) != colabstore.SchemaVersion {
		t.Errorf("after the start space.db reads %.200q at version %d, and the page store %.200q", blockText(t, stored), f.format(t), text)
	}
	return text
}

// tool runs a program of the system.
func tool(home, name string, args ...string) error {
	command := exec.Command(name, args...)
	command.Env = append(tmuxtest.GuardEnv(), "HOME="+home, "TMT_HOME="+filepath.Join(home, "tmt"), "PATH="+clitest.ToolPath)
	out, err := clitest.CombinedOutput(command)
	if err != nil {
		return fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, out)
	}
	return nil
}

func readsWhole(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?mode=rw")
	check(t, err)
	defer db.Close()
	var result string
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	check(t, db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&result))
	if result != "ok" {
		t.Errorf("%s: %s", filepath.Base(path), result)
	}
}

type loggedWrite struct {
	at         int64
	data       []byte
	flush, fua bool
	mark       string
}

// replayWrites reads the log of dm-log-writes: a header, then for each entry
// one sector with its fields, where a mark has its name, and its data. See
// drivers/md/dm-log-writes.c in Linux.
func replayWrites(log io.ReaderAt, each func(int, loggedWrite) error) error {
	const magic, version = 0x6a736677736872, 1
	const flush, fua, discard, mark = 1, 2, 4, 8
	header := make([]byte, 28)
	if _, err := log.ReadAt(header, 0); err != nil {
		return err
	}
	entries, sector := little.LittleEndian.Uint64(header[16:]), int64(little.LittleEndian.Uint32(header[24:]))
	if little.LittleEndian.Uint64(header) != magic || little.LittleEndian.Uint64(header[8:]) != version || sector < 512 || entries == 0 {
		return fmt.Errorf("not a log of dm-log-writes: % x", header)
	}
	at, fields := sector, make([]byte, sector)
	for n := range int(entries) {
		if _, err := log.ReadAt(fields, at); err != nil {
			return err
		}
		at += sector
		field := func(i int) int64 { return int64(little.LittleEndian.Uint64(fields[8*i:])) }
		flags := field(2)
		if flags&discard != 0 {
			return fmt.Errorf("entry %d is a discard, which this replay does not know", n)
		}
		w := loggedWrite{at: field(0) * sector, flush: flags&flush != 0, fua: flags&fua != 0}
		if flags&mark != 0 {
			w.mark = string(bytes.TrimRight(fields[32:32+field(3)], "\x00"))
		} else {
			w.data = make([]byte, field(1)*sector)
			if _, err := log.ReadAt(w.data, at); err != nil {
				return err
			}
			at += int64(len(w.data))
		}
		if err := each(n, w); err != nil {
			return fmt.Errorf("entry %d: %w", n, err)
		}
	}
	return nil
}

// TestCommandTime says what one command waits for, on the runner's own disk.
func TestCommandTime(t *testing.T) {
	f := newTypist(t)
	var took []time.Duration
	for n := range 120 {
		v, err := f.Read(t.Context(), id(typedPage))
		check(t, err)
		p, err := f.PrepareContent(t.Context(), v, f.local, colabmodel.NewGeneratedID(), colabdecoder.ContentEdit{Structured: Object{"kind": "blocks", "action": "block.batch",
			"body":        Object{"ops": []any{Object{"op": "text", "id": id(firstBlock), "set": fmt.Sprint("Edit ", n), "base": blockText(t, v)}}},
			"attribution": Object{"writerId": f.local.ID, "timeMs": json.Number("1")}}})
		check(t, err)
		start := time.Now()
		_, _, err = f.Commit(t.Context(), p)
		took = append(took, time.Since(start))
		check(t, err)
	}
	slices.Sort(took)
	t.Logf("one command's commit: median %v, p95 %v, most %v", took[60], took[114], took[119])
}
