package serve

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

func (w *switchSpace) switchTo(action string) *PageMove {
	w.t.Helper()
	w.stop()
	_, err := SwitchPages(w.t.Context(), w.root, w.exe, "/nonexistent", action)
	must(w.t, err)
	settings, err := readSwitch(w.root)
	must(w.t, err)
	if settings.Move == nil || !settings.Move.Check.Ready || settings.Move.On != (settings.PageStore > 0) {
		w.t.Fatal("no verified switch", settings)
	}
	return settings.Move
}

func TestWholeSpaceSwitch(t *testing.T) {
	w := newSwitchSpace(t)
	w.page(1)
	w.page(2)
	v, err := w.s.owner.Read(t.Context(), id(1))
	must(t, err)
	chat := w.s.local.ID
	thread := object{"version": 1, "kind": "thread", "spaceId": w.s.Space(), "pageId": id(1), "epoch": "1",
		"senderDevice": chat, "revision": "1", "deleted": false, "deviceName": "Owner", "at": "1", "threadId": chat, "anchor": nil, "resolved": false}
	pub, err := w.s.owner.PrepareOwn(t.Context(), v, w.s.local, colabmodel.NewGeneratedID(), []page.Record{{Root: "threads", Key: chat + ":1", Value: thread}})
	must(t, err)
	_, _, err = w.s.owner.Commit(t.Context(), pub)
	must(t, err)
	must(t, w.s.owner.Create(t.Context(), id(3), w.s.local, object{"html": "legacy", "meta": object{"title": "Old"}}))
	if _, err := SwitchPages(t.Context(), w.root, w.exe, "", "on"); !errors.Is(err, colabstore.ErrAlreadyServing) {
		t.Fatal("switched under another owner", err)
	}
	first := w.switchTo("on")
	if !first.On || first.Check.Pages != 3 || first.Check.Threads != 1 || first.Check.Kinds["blocks"].Active != 2 || first.Check.Kinds["html"].Active != 1 {
		t.Fatal(first.Check)
	}
	folder, expiry := first.Backup(w.root)
	if folder == "" || expiry.UnixMilli() != int64(first.AtMS)+keptAfterOff.Milliseconds() {
		t.Fatal("missing backup or short retention", expiry)
	}
	saved, err := CheckPages(t.Context(), folder, w.exe)
	must(t, err)
	if saved.ContentHash != first.Check.ContentHash {
		t.Fatal("backup and live pages differ")
	}
	w.restart()
	w.holds(1, 2)
	w.page(4)
	must(t, expireMoveBackups(w.root, expiry.Add(-time.Millisecond)))
	if path, _ := first.Backup(w.root); path == "" {
		t.Fatal("backup removed early")
	}
	must(t, expireMoveBackups(w.root, expiry))
	if path, _ := first.Backup(w.root); path != "" {
		t.Fatal("backup survived the deadline")
	}
	off := w.switchTo("off")
	if off.On || off.Check.Pages != 4 || off.Check.Threads != 1 {
		t.Fatal(off)
	}
	w.restart()
	if w.s.owner.Pages != nil {
		t.Fatal("still on")
	}
	w.read(4)
	w.page(5)
	again := w.switchTo("on")
	if !again.On || again.Check.Pages != 5 {
		t.Fatal(again.Check)
	}
	w.switchTo("remove-backup")
	if path, _ := again.Backup(w.root); path != "" {
		t.Fatal("explicit removal did nothing")
	}
	w.restart()
	w.holds(1, 2, 4, 5)
	if v, err := w.s.owner.Read(t.Context(), id(3)); err != nil || v.Content["html"] != "legacy" {
		t.Fatal("lost HTML page", err)
	}
}

func TestSwitchBackOnRefreshesAPageEditedWhileOff(t *testing.T) {
	w := newSwitchSpace(t)
	space := w.s.Space()
	pageID := w.page(1)
	block := id(501)
	w.switchTo("on")
	off := w.switchTo("off")
	(&fixture{root: w.root}).command(t, object{"op": "text", "id": block, "base": "Words 1", "set": "Edited while off"})
	current, err := CheckPages(t.Context(), w.root, w.exe)
	must(t, err)
	if !current.Ready || current.ContentHash == off.Check.ContentHash {
		t.Fatal("the edit did not change the signed source")
	}
	// Read pages.db directly. A normal serve read can refresh it and hide
	// a switch that left the stale copy in place.
	stored := func(want string) {
		t.Helper()
		store, _, err := openPages(t.Context(), w.root, space)
		must(t, err)
		p, err := store.Load(t.Context(), pageID)
		must(t, errors.Join(err, store.Close()))
		var saved object
		must(t, strict(p.Parts[block], &saved))
		if got := saved["text"].(object)["s"]; got != want {
			t.Fatalf("stored text %v, want %q", got, want)
		}
	}
	stored("Words 1")
	again := w.switchTo("on")
	if again.Check.ContentHash != current.ContentHash || again.Check.Versions != 1 {
		t.Fatal(again.Check)
	}
	stored("Edited while off")
	w.restart()
	if !strings.Contains(words(t, w.s.owner, pageID), "Edited while off") {
		t.Fatal("lost the edit after restart")
	}
}

func TestOffWithCompleteSpaceDoesNotNeedThePageStore(t *testing.T) {
	for _, damage := range []string{"missing", "key", "database", "row"} {
		t.Run(damage, func(t *testing.T) {
			w := newSwitchSpace(t)
			w.page(1)
			on := w.switchTo("on")
			file := filepath.Join(w.root, "colab", "pages.db")
			switch damage {
			case "missing":
				must(t, os.Rename(file, file+".away"))
			case "key":
				key, err := PageStoreKey(w.root)
				must(t, err)
				must(t, os.Rename(key.Path, key.Path+".away"))
			case "database":
				must(t, os.WriteFile(file, []byte("broken database"), 0600))
			case "row":
				db, err := sql.Open("sqlite", file+"?mode=rw")
				must(t, err)
				_, err = db.ExecContext(t.Context(), "UPDATE parts SET value=zeroblob(32) WHERE page=?", id(1))
				must(t, errors.Join(err, db.Close()))
			}
			w.restart()
			w.read(1)
			if !w.s.pageStoreStopped() {
				t.Fatal("no warning for damaged store")
			}
			if damage == "missing" && (w.file("pages.db") || w.s.owner.Pages != nil || ReadPageStoreState(w.root).Problem == "") {
				t.Fatal("missing store was replaced or not reported as closed")
			}
			off := w.switchTo("off")
			if off.On || off.Check.ContentHash != on.Check.ContentHash {
				t.Fatal(off)
			}
			w.restart()
			w.read(1)
			if w.s.owner.Pages != nil || damage == "missing" && w.file("pages.db") {
				t.Fatal("rollback reopened or replaced pages.db")
			}
			if damage == "row" || damage == "database" {
				w.stop()
				_, err := SwitchPages(t.Context(), w.root, w.exe, "", "on")
				if err == nil || !strings.Contains(err.Error(), "private folder") {
					t.Fatal("missing recovery instructions for a damaged retained copy", err)
				}
			}
		})
	}
}

func TestDamagedSettingsDoNotAuthorizeExpiry(t *testing.T) {
	w := newSwitchSpace(t)
	w.page(1)
	w.switchTo("on")
	must(t, os.WriteFile(filepath.Join(w.root, "colab", "settings.json"), []byte("{"), 0600))
	w.restart()
	w.read(1)
	for _, at := range []time.Time{time.Now(), time.Now().Add(2 * keptAfterOff)} {
		w.s.tendPages(t.Context(), at)
	}
	if w.s.owner.Pages != nil || !w.file("pages.db") {
		t.Fatal("damaged settings activated or discarded pages.db")
	}
}

func TestOffDrainsAcknowledgedTypingWithoutABackup(t *testing.T) {
	f := typedFixture(t)
	tab := f.openTab(t, f.dial(t, 4), id(4))
	tab.join(colabmodel.NewGeneratedID(), true)
	tab.send(typing("Keep this. "))
	tab.changed()
	root := f.crashed(t)
	if formatOf(t, root) != colabstore.SchemaVersion+1 {
		t.Fatal("no pending edit")
	}
	was := pageowner.ForTests
	pageowner.ForTests = nil
	defer func() { pageowner.ForTests = was }()
	exe, err := os.Executable()
	must(t, err)
	must(t, os.WriteFile(filepath.Join(root, "colab", "settings.json"), []byte(`{"pageStore":1}`), 0600))
	report, err := CheckPages(t.Context(), root, exe)
	must(t, err)
	if report.Ready || report.Failures["pending-write-back"].Active != 1 || formatOf(t, root) != colabstore.SchemaVersion+1 {
		t.Fatal(report)
	}
	key, err := PageStoreKey(root)
	must(t, err)
	for _, file := range []string{filepath.Join(root, "colab", "pages.db"), key.Path} {
		must(t, os.Rename(file, file+".away"))
		if _, err := SwitchPages(t.Context(), root, exe, "", "off"); err == nil {
			t.Fatal("rolled back without the only copy of acknowledged typing")
		}
		if s, err := openOwner(t.Context(), root, exe, false); err == nil {
			s.release()
			t.Fatal("started without the only copy of acknowledged typing")
		}
		settings, err := readSwitch(root)
		must(t, err)
		if settings.PageStore != 1 || formatOf(t, root) != colabstore.SchemaVersion+1 {
			t.Fatal("lost the switch or the pending mark")
		}
		must(t, os.Rename(file+".away", file))
	}
	_, err = SwitchPages(t.Context(), root, exe, "", "off")
	must(t, err)
	if formatOf(t, root) != colabstore.SchemaVersion || f.reads(t, root) != "Keep this. Start." {
		t.Fatal("lost acknowledged text")
	}
}

func TestOffReportsUnreadablePagesOutsideTheStore(t *testing.T) {
	for _, scenario := range []string{"HTML", "missing database"} {
		t.Run(scenario, func(t *testing.T) {
			w := newSwitchSpace(t)
			w.page(1)
			if scenario == "HTML" {
				must(t, w.s.owner.Create(t.Context(), id(2), w.s.local, object{"html": "legacy", "meta": object{"title": "Old"}}))
			} else {
				w.page(2)
			}
			w.switchTo("on")
			if scenario == "missing database" {
				file := filepath.Join(w.root, "colab", "pages.db")
				must(t, os.Rename(file, file+".away"))
			}
			db, err := sql.Open("sqlite", filepath.Join(w.root, "colab", "space.db")+"?mode=rw")
			must(t, err)
			_, err = db.ExecContext(t.Context(), "UPDATE receipts SET payload=zeroblob(length(payload)) WHERE page=? AND payload IS NOT NULL", id(2))
			must(t, errors.Join(err, db.Close()))

			report, err := SwitchPages(t.Context(), w.root, w.exe, "", "off")
			must(t, err)
			if report == nil || len(report.RecoveryPages) != 0 || !slices.Equal(report.UnreadablePages, []string{id(2)}) {
				t.Fatal("wrong local report", report)
			}
			state, err := readSwitch(w.root)
			must(t, err)
			if state.PageStore != 0 || !state.needsRecoveryCopy() || state.Move.Check.Ready || state.Move.Check.ContentHash != "" || strings.Contains(string(wire(t, state.Move)), id(2)) {
				t.Fatal("incorrect rollback receipt", state.Move)
			}
			w.restart()
			w.read(1)
			if _, err = w.s.owner.Read(t.Context(), id(2)); !errors.Is(err, colabstore.ErrInvalid) {
				t.Fatal("rollback changed an unreadable page", err)
			}
			if w.s.owner.Pages != nil || w.file("pages.db") != (scenario == "HTML") {
				t.Fatal("rollback reopened, removed or created the store")
			}
		})
	}
}

func TestOffKeepsTheReadableCopyOfEachFailedPage(t *testing.T) {
	for _, both := range []bool{false, true} {
		t.Run(fmt.Sprintf("bothDamaged=%t", both), func(t *testing.T) {
			w := newSwitchSpace(t)
			space := w.s.Space()
			w.page(1)
			w.page(2)
			w.page(3)
			on := w.switchTo("on")
			damage := func(file, query string, n int) {
				t.Helper()
				db, err := sql.Open("sqlite", filepath.Join(w.root, "colab", file)+"?mode=rw")
				must(t, err)
				_, err = db.ExecContext(t.Context(), query, id(n))
				must(t, errors.Join(err, db.Close()))
			}
			for _, n := range []int{2, 3} {
				damage("space.db", "UPDATE receipts SET payload=zeroblob(length(payload)) WHERE page=? AND payload IS NOT NULL", n)
			}
			if both {
				damage("pages.db", "UPDATE parts SET value=zeroblob(32) WHERE page=?", 3)
			}
			report, moveErr := SwitchPages(t.Context(), w.root, w.exe, "", "off")
			state, err := readSwitch(w.root)
			must(t, err)
			if both {
				if moveErr == nil || !strings.Contains(moveErr.Error(), id(3)) || state.PageStore != on.AtMS {
					t.Fatal("missing copy did not block rollback at the right page", state, moveErr)
				}
				return
			}
			must(t, moveErr)
			if report == nil || len(report.UnreadablePages) != 0 || !slices.Equal(report.RecoveryPages, []string{id(2), id(3)}) {
				t.Fatal("wrong recovery IDs", report)
			}
			if state.PageStore != 0 || state.Move.Check.Ready || state.Move.Check.ContentHash != "" {
				t.Fatal("false verification", state.Move.Check)
			}
			if strings.Contains(string(wire(t, state.Move)), id(2)) {
				t.Fatal("local recovery IDs leaked to settings")
			}
			w.restart()
			w.read(1)
			w.s.tendPages(t.Context(), time.Now().Add(2*keptAfterOff))
			w.restart()
			w.s.tendPages(t.Context(), time.Now().Add(4*keptAfterOff))
			w.stop()
			store, _, err := openPages(t.Context(), w.root, space)
			must(t, err)
			defer store.Close()
			for _, n := range []int{2, 3} {
				saved, err := store.Load(t.Context(), id(n))
				must(t, err)
				if !bytes.Contains(saved.Parts[id(500+n)], []byte(fmt.Sprint("Words ", n))) {
					t.Fatal("lost the only readable block copy", n)
				}
			}
		})
	}
}

func TestMoveRefusesCorruptSource(t *testing.T) {
	w := newSwitchSpace(t)
	w.page(1)
	w.page(2)
	w.stop()
	db, err := sql.Open("sqlite", filepath.Join(w.root, "colab", "space.db")+"?mode=rw")
	must(t, err)
	_, err = db.ExecContext(t.Context(), "UPDATE receipts SET payload=zeroblob(length(payload)) WHERE page=? AND payload IS NOT NULL", id(2))
	must(t, errors.Join(err, db.Close()))
	_, err = SwitchPages(t.Context(), w.root, w.exe, "", "on")
	var failed *PageCheckError
	if !errors.As(err, &failed) || failed.Report.Ready || !strings.Contains(err.Error(), id(2)) || w.file("pages.db") || w.file("settings.json") {
		t.Fatal("a failed backup must name the page and leave the switch off", err)
	}
	w.restart()
	w.read(1)
}

// Only a test process has this command. Stop at the chosen durable page
// boundary or immediately on either side of the settings rename.
func moveUntilKilled(root, action, point string) int {
	exe, err := os.Executable()
	if err == nil {
		_, err = switchPages(context.Background(), root, exe, "", action, func(n int) {
			if strconv.Itoa(n) == point {
				fmt.Print("!")
				var b [1]byte
				_, _ = os.Stdin.Read(b[:])
			}
		})
	}
	fmt.Fprintln(os.Stderr, "unexpected end of move", err)
	return 1
}

func (w *switchSpace) killMove(action string, point int) {
	t := w.t
	t.Helper()
	w.stop()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, w.exe, "__move", w.root, action, strconv.Itoa(point))
	cmd.Env = releasedEnvironment(t, w.root)
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	must(t, err)
	defer in.Close()
	out, err := cmd.StdoutPipe()
	must(t, err)
	must(t, clitest.Start(cmd))
	var signal [1]byte
	n, readErr := out.Read(signal[:])
	killed := cmd.Process.Kill()
	waited := cmd.Wait()
	if n != 1 || signal[0] != '!' || readErr != nil || killed != nil || waited == nil || ctx.Err() != nil {
		t.Fatalf("move %s at %d: %v %v %v", action, point, readErr, killed, waited)
	}
}

func TestBackupRemovalResumesAfterAnErrorWithoutBlockingStartup(t *testing.T) {
	w := newSwitchSpace(t)
	w.page(1)
	move := w.switchTo("on")
	folder, _ := move.Backup(w.root)
	if folder == "" {
		t.Fatal("no backup")
	}
	// Interrupt removal after the first entry, while owner.key still exists.
	must(t, os.WriteFile(filepath.Join(folder, "a"), nil, 0600))
	must(t, os.Chmod(filepath.Join(folder, "colab"), 0500))
	if _, err := SwitchPages(t.Context(), w.root, w.exe, "", "remove-backup"); !errors.Is(err, os.ErrPermission) {
		t.Fatal("explicit removal should report the failure", err)
	}
	if path, _ := move.Backup(w.root); path != "" {
		t.Fatal("still advertising an incomplete backup")
	}
	if _, err := SwitchPages(t.Context(), w.root, w.exe, "", "remove-backup"); !errors.Is(err, os.ErrPermission) {
		t.Fatal("retry lost the error for the partial copy", err)
	}
	folder += ".partial"
	contents := filepath.Join(folder, "colab")
	defer os.Chmod(contents, 0700)
	var warning bytes.Buffer
	func() {
		defer log.SetOutput(log.Writer())
		log.SetOutput(&warning)
		w.restart()
	}()
	w.read(1)
	if !strings.Contains(warning.String(), "could not clean up page-store backups") {
		t.Fatalf("missing cleanup warning: %s", warning.String())
	}
	if _, err := os.Stat(filepath.Join(folder, "a")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("did not exercise a partial removal", err)
	}
	for _, file := range []string{filepath.Join(folder, backupMark), filepath.Join(contents, "owner.key")} {
		_, err := os.Stat(file)
		must(t, err)
	}
	must(t, os.Chmod(contents, 0700))
	w.restart()
	if _, err := os.Stat(folder); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("did not finish removing the backup", err)
	}
	w.read(1)
}

func TestMoveRecoversAPartialBackupWithAKey(t *testing.T) {
	for _, recovery := range []string{"start", "retry"} {
		t.Run(recovery, func(t *testing.T) {
			w := newSwitchSpace(t)
			w.page(1)
			w.killMove("on", -3)
			partial, err := filepath.Glob(filepath.Join(w.root, "colab", beforeMove+"*.partial"))
			must(t, err)
			if len(partial) != 1 || w.file("settings.json") {
				t.Fatal("expected one interrupted backup before publication", partial)
			}
			info, err := os.Stat(filepath.Join(partial[0], "colab", "owner.key"))
			must(t, err)
			if info.Size() == 0 {
				t.Fatal("did not reach the key copy")
			}
			other := backupFolder(w.root, 1) + ".partial"
			must(t, os.Mkdir(other, 0755))
			link := backupFolder(w.root, 2) + ".partial"
			must(t, os.Symlink(other, link))
			if recovery == "retry" {
				w.switchTo("on")
			}
			if recovery == "start" {
				w.restart()
			}
			if _, err := os.Stat(partial[0]); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("the interrupted backup survived", err)
			}
			if _, err := os.Stat(other); err != nil {
				t.Fatal("removed an unmarked directory", err)
			}
			if _, err := os.Lstat(link); err != nil {
				t.Fatal("removed a link", err)
			}
			w.restart()
			w.read(1)
		})
	}
}

func TestMoveCrashEitherSideOfPublication(t *testing.T) {
	w := newSwitchSpace(t)
	for n := 1; n <= 4; n++ {
		w.page(n)
	}
	w.stop()
	before, err := CheckPages(t.Context(), w.root, w.exe)
	must(t, err)
	for _, action := range []string{"on", "off"} {
		for _, point := range []int{1 + rand.IntN(3), -1, -2} {
			w.killMove(action, point)
			state, err := readSwitch(w.root)
			must(t, err)
			if (state.PageStore != 0) != ((point == -2) == (action == "on")) {
				t.Fatalf("wrong marker at %s %d: %+v", action, point, state)
			}
			current, err := CheckPages(t.Context(), w.root, w.exe)
			must(t, err)
			if current.ContentHash != before.ContentHash {
				t.Fatal("source changed after kill")
			}
		}
		result := w.switchTo(action)
		if result.Check.ContentHash != before.ContentHash || result.Check.Versions != 0 {
			t.Fatal("retry changed the pages", result.Check)
		}
		w.restart()
		if action == "on" {
			w.holds(1, 2, 3, 4)
		}
		for n := 1; n <= 4; n++ {
			w.read(n)
		}
	}
}
