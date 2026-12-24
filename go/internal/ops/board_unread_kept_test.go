package ops

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

const keptViewer = "33333333-3333-4333-8333-333333333333"

func pageCursor(at uint64, request string) *Object {
	return Obj("answeredAtMs", Num(at), "requestId", request)
}

// Two boards end with reads that Core did not take. The next board takes over
// both, once, with the exact revisions and page cursors.
func TestKeptReadsOfSeveralBoardsGoToTheNextOneOnce(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	at := uint64(12)
	first, second := sceneBoard(t, boardLooks()[0].look), sceneBoard(t, boardLooks()[0].look)
	first.unread.writer.seen(keptViewer, unreadAnswerFor("both", 1))
	first.unread.writer.seen(keptViewer, unreadAnswerFor("marked", 4))
	first.unread.local.readAfterAck(keptViewer, unreadAnswerFor("marked", 4))
	first.unread.writer.markMember(keptViewer, sceneMember, pageCursor(500, "older"))
	first.unread.writer.body(answerBody{actor: keptViewer, member: sceneMember, request: "painted", kind: answerTurn, atMS: &at})
	first.unread.writer.legacy(keptViewer, ReadMarkers{keptViewer: {sceneMember: 9}})
	second.unread.writer.seen(keptViewer, unreadAnswerFor("both", 2))
	second.unread.writer.markMember(keptViewer, sceneMember, pageCursor(700, "newer"))
	if !first.keepReads() || !second.keepReads() || !first.keepReads() {
		t.Fatal("the reads were not kept")
	}

	next := sceneBoard(t, boardLooks()[0].look)
	next.view.meID = ptr(keptViewer)
	next.unread.local.started = true
	next.jobs = nil
	next.recallReads()
	next.recallReads()
	if len(next.jobs) != 1 {
		t.Fatalf("%d recalls", len(next.jobs))
	}
	// The board can end between the take and the loop's turn.
	next.jobs[0].work(nil)
	next.admitKeptReads(keptViewer)
	w := &next.unread.writer
	if len(w.updates) != 2 || w.updates[ackKey{keptViewer, "both"}].revision != 2 || w.updates[ackKey{keptViewer, "marked"}].revision != 4 {
		t.Fatalf("updates %+v", w.updates)
	}
	if reading := next.unread.local.viewer(keptViewer).reading; len(reading) != 1 || reading["marked"] != 4 {
		t.Fatalf("explicit reads %v", reading)
	}
	if len(w.walks) != 2 {
		t.Fatalf("walks %+v", w.walks)
	}
	for _, walk := range w.walks {
		switch walk.kind {
		case goalMembers:
			if cursor, _ := U64(Path(walk.before, "answeredAtMs")); cursor != 700 || !walk.members[sceneMember] {
				t.Fatalf("walk %+v", walk)
			}
		case goalBody:
			if walk.body.request != "painted" || *walk.body.atMS != at || walk.body.kind != answerTurn {
				t.Fatalf("body %+v", walk.body)
			}
		default:
			t.Fatalf("a watermark walk was kept: %+v", walk)
		}
	}
	if left := takeKeptReads(keptViewer); !left.empty() {
		t.Fatalf("a second board would write them again: %+v", left)
	}
}

func TestADamagedFileOfKeptReadsStopsNothing(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	path := filepath.Join(cache, "tmt-ops", "unread", keptReadsName(keptViewer))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	// A walk without its cursor would also mark later answers read.
	for _, text := range []string{"{", `{"version":1,"actor":"` + keptViewer + `","answers":[{"request":"r","member":"` + sceneMember +
		`","answeredAtMs":1}],"walks":[{"members":["` + sceneMember + `"],"before":null}],"bodies":[{}]}`} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if kept := takeKeptReads(keptViewer); !kept.empty() {
			t.Fatalf("%s gave %+v", text, kept)
		}
		app := sceneBoard(t, boardLooks()[0].look)
		app.unread.writer.seen(keptViewer, unreadAnswerFor("new", 1))
		if !app.keepReads() || len(takeKeptReads(keptViewer).answers) != 1 {
			t.Fatalf("nothing is kept after %s", text)
		}
	}
}

// A failed write is repeated after a pause that grows, and at once when the
// person reads something more. It holds back neither a reload nor a jump.
func TestAFailedReadMarkIsWrittenAgainAfterAPause(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	w := &app.unread.writer
	answer := unreadAnswerFor("one", 1)
	w.seen(keptViewer, answer)
	last := time.Duration(0)
	for range 6 {
		at := w.retryAt
		if _, ok := w.offer(at.Add(-time.Millisecond)); ok && !at.IsZero() {
			t.Fatal("offered before its pause ended")
		}
		if _, ok := w.offer(at); !ok {
			t.Fatal("not offered after its pause")
		}
		started := time.Now()
		app.acknowledgmentsWritten(keptViewer, []unreadAnswer{answer}, nil, unavailable("no"))
		pause := w.retryAt.Sub(started)
		if pause < last-time.Second || pause < 4*time.Second || pause > 6*time.Minute {
			t.Fatalf("pause %v after %v", pause, last)
		}
		last = pause
	}
	w.seen(keptViewer, unreadAnswerFor("two", 1))
	if _, ok := w.offer(time.Now()); !ok {
		t.Fatal("a new read waits for an old pause")
	}
	w.queued = false
	app.jobs, app.inFlight = nil, 0
	app.TakeJobs()
	if !w.queued || app.inFlight != 0 {
		t.Fatalf("queued %v, %d in flight hold back a jump", w.queued, app.inFlight)
	}
}

// A walk that fails lets the others go first, and marking more read while a
// page is out starts from the later cursor.
func TestWalksAreKeptThroughFailuresAndNewMarks(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	w := &app.unread.writer
	w.legacy(keptViewer, ReadMarkers{keptViewer: {sceneMember: 9}})
	w.markMember(keptViewer, sceneMember, pageCursor(500, "a"))
	out := w.walks[0]
	if out.kind != goalMembers {
		t.Fatal("what the person marked goes before the migration")
	}
	app.walkStepped(out, nil, nil, unavailable("no"))
	if len(w.walks) != 2 || w.walks[0].kind != goalLegacy || !w.walks[1].sameGoal(out) {
		t.Fatalf("walks after a failure %+v", w.walks)
	}
	w.markMember(keptViewer, sceneMember, pageCursor(700, "b"))
	next := out
	next.before = pageCursor(300, "c")
	app.walkStepped(out, &ackCompleted{actor: keptViewer}, &next, nil)
	if len(w.walks) != 2 {
		t.Fatalf("walks %+v", w.walks)
	}
	if at, _ := U64(Path(w.walks[0].before, "answeredAtMs")); at != 700 {
		t.Fatalf("an older page replaced the later start: %d", at)
	}
	w.legacy(keptViewer, ReadMarkers{keptViewer: {sceneMember: 9}})
	if len(w.walks) != 2 {
		t.Fatal("a view restarted the pending migration")
	}
}

// Marking read is at the revision that the person saw. When a later answer
// raised it before the repeated write, Core refuses, and it stays unread.
func TestARepeatedReadMarkNeverMarksALaterAnswerRead(t *testing.T) {
	app := sceneCase(t, "unread-idle", boardLooks()[0].look)
	actor := *app.view.meID
	page := app.unreadPage()
	seen := *page.answer(sceneMember, "unread-1")
	app.unread.writer.seen(actor, seen)
	app.acknowledgmentsWritten(actor, []unreadAnswer{seen}, nil, unavailable("tmt did not finish in time; the outcome is unknown."))
	page.answer(sceneMember, "unread-1").revision++
	document := Obj("items", []any{Obj("requestId", "unread-1", "revision", Num(seen.revision), "status", "conflict", "current", Num(seen.revision+1))})
	completed, err := readAckCompleted(actor, []unreadAnswer{seen}, document)
	if err != nil {
		t.Fatal(err)
	}
	app.acknowledgmentsWritten(actor, []unreadAnswer{seen}, completed, nil)
	if held := page.answer(sceneMember, "unread-1"); held.acknowledged || len(app.unread.writer.updates) != 0 || app.unreadCount(sceneMember).total != 2 {
		t.Fatalf("%+v, pending %v", held, app.unread.writer.updates)
	}
}

func TestABoardThatEndsAfterAFailedReadMarkDoesNotWaitForAnother(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	a := sceneBoard(t, boardLooks()[0].look)
	w := &a.unread.writer
	answer := unreadAnswerFor("one", 1)
	w.seen(keptViewer, answer)
	a.acknowledgmentsWritten(keptViewer, []unreadAnswer{answer}, nil, unavailable("no answer"))
	// Without a Core: a write would crash here.
	if lost := a.finishUnread(nil); lost != "" {
		t.Fatalf("lost %q", lost)
	}
	if kept := takeKeptReads(keptViewer); kept.answers["one"].revision != 1 {
		t.Fatalf("kept %+v", kept)
	}
}

// One board cleared the manual unread mark and the other only showed the same
// answer: in either order the mark goes. A later answer keeps its own mark.
func TestAClearedUnreadMarkStaysClearedBesideAnotherBoard(t *testing.T) {
	kept := func(revision uint64, explicit bool) keptReads {
		return keptReads{answers: map[string]unreadAnswer{"one": unreadAnswerFor("one", revision)}, explicit: map[string]bool{"one": explicit}}
	}
	for _, test := range []struct {
		name          string
		first, second keptReads
		want          bool
	}{
		{"shown last", kept(1, true), kept(1, false), true},
		{"cleared last", kept(1, false), kept(1, true), true},
		{"only shown", kept(1, false), kept(1, false), false},
		{"a later answer shown", kept(1, true), kept(2, false), false},
		{"an earlier answer cleared", kept(2, false), kept(1, true), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			test.first.add(test.second)
			if got := test.first.explicit["one"]; got != test.want {
				t.Fatalf("explicit %v, want %v", got, test.want)
			}
		})
	}
}

// Core refuses a whole batch for one entry that it cannot read. Only that one
// is given up, and the person hears of it once.
func TestOneRefusedReadMarkDoesNotDropTheOthers(t *testing.T) {
	for _, bad := range [][]string{{"r00"}, {"r37"}, {"r59"}, {"r05", "r06", "r58"}} {
		app := sceneBoard(t, boardLooks()[0].look)
		w := &app.unread.writer
		for index := range 60 {
			w.seen(keptViewer, unreadAnswerFor(fmt.Sprintf("r%02d", index), 1))
		}
		written, notices, writes := map[string]bool{}, 0, 0
		for ; len(w.updates) > 0 && writes < 100; writes++ {
			if _, ok := w.offer(time.Now()); !ok {
				t.Fatal("the rest waits")
			}
			actor, answers := w.batch()
			app.notice = nil
			if slices.ContainsFunc(answers, func(answer unreadAnswer) bool { return slices.Contains(bad, answer.request) }) {
				app.acknowledgmentsWritten(actor, answers, nil, newError("API_INPUT_INVALID", "Invalid bounded input."))
			} else {
				for _, answer := range answers {
					written[answer.request] = true
				}
				app.acknowledgmentsWritten(actor, answers, &ackCompleted{actor: actor}, nil)
			}
			if app.notice != nil {
				notices++
			}
		}
		if len(written) != 60-len(bad) || notices != len(bad) || writes > 40 {
			t.Fatalf("%v: %d written, %d notices, %d writes", bad, len(written), notices, writes)
		}
	}
}
