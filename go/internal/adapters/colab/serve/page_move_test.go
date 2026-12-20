package serve

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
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
	must(w.t, SwitchPages(w.t.Context(), w.root, w.exe, "/nonexistent", action))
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
	if err := SwitchPages(t.Context(), w.root, w.exe, "", "on"); !errors.Is(err, colabstore.ErrAlreadyServing) {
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

func TestMissingVerifiedStoreIsNotRecreated(t *testing.T) {
	w := newSwitchSpace(t)
	w.page(1)
	on := w.switchTo("on")
	file := filepath.Join(w.root, "colab", "pages.db")
	must(t, os.Rename(file, file+".away"))
	if s, err := openOwner(t.Context(), w.root, w.exe, false); err == nil {
		s.release()
		t.Fatal("started with a replacement database")
	}
	for _, action := range []string{"on", "off"} {
		if err := SwitchPages(t.Context(), w.root, w.exe, "", action); err == nil {
			t.Fatal("accepted missing database", action)
		}
	}
	state, err := readSwitch(w.root)
	must(t, err)
	if state.PageStore != on.AtMS || w.file("pages.db") {
		t.Fatal("changed marker or created empty database")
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
	must(t, SwitchPages(t.Context(), root, exe, "", "off"))
	if formatOf(t, root) != colabstore.SchemaVersion || f.reads(t, root) != "Keep this. Start." {
		t.Fatal("lost acknowledged text")
	}
}

func TestMoveRefusesCorruptionInEitherDirection(t *testing.T) {
	for _, action := range []string{"on", "off"} {
		t.Run(action, func(t *testing.T) {
			w := newSwitchSpace(t)
			w.page(1)
			w.page(2)
			w.stop()
			file, query := "space.db", "UPDATE receipts SET payload=zeroblob(length(payload)) WHERE page=? AND payload IS NOT NULL"
			if action == "off" {
				w.switchTo("on")
				file, query = "pages.db", "UPDATE parts SET value=zeroblob(32) WHERE page=?"
			}
			db, err := sql.Open("sqlite", filepath.Join(w.root, "colab", file)+"?mode=rw")
			must(t, err)
			_, err = db.ExecContext(t.Context(), query, id(2))
			must(t, err)
			must(t, db.Close())
			err = SwitchPages(t.Context(), w.root, w.exe, "", action)
			if action == "on" {
				var failed *PageCheckError
				if !errors.As(err, &failed) || failed.Report.Ready || w.file("pages.db") || w.file("settings.json") {
					t.Fatal("a failed backup must not switch the space", err)
				}
			}
			if err == nil || !strings.Contains(err.Error(), id(2)) {
				t.Fatalf("bad page not identified: %v", err)
			}
			state, err := readSwitch(w.root)
			must(t, err)
			if (state.PageStore == 0) != (action == "on") {
				t.Fatal("marker changed on failure")
			}
			w.restart()
			w.read(1)
		})
	}
}

// Only a test process has this command. Stop at the chosen durable page
// boundary or immediately on either side of the settings rename.
func moveUntilKilled(root, action, point string) int {
	exe, err := os.Executable()
	if err == nil {
		err = switchPages(context.Background(), root, exe, "", action, func(n int) {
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
