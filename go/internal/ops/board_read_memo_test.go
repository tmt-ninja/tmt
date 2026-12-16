package ops

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A read that hears exactly what it heard last time comes back unchanged
// (no frame); any change in what it asked or heard, or a failed call,
// comes back changed, and its apply always runs (#7784).
func TestARepeatedIdenticalReadPaintsNoFrame(t *testing.T) {
	root := t.TempDir()
	answer := filepath.Join(root, "answer")
	core := fakeTMT(t, `[ -f "`+answer+`" ] || exit 7; cat "`+answer+`"`)
	write := func(text string) {
		if err := os.WriteFile(answer, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	applied := 0
	read := func(args ...string) LaneJob {
		return LaneJob{work: func(core *Core) func(*boardApp) {
			_, _ = core.JSON(args...)
			return func(*boardApp) { applied++ }
		}}
	}
	memo := NewReadMemo()
	board := &BoardSession{app: &boardApp{}}
	run := func(job LaneJob) bool {
		return board.Apply(job.RunRemembered(core, memo, func(BoardEvent) {}))
	}
	job := read("status")
	write(`{"n":1}`)
	if !run(job) {
		t.Fatal("a first read must paint")
	}
	if run(job) {
		t.Fatal("an identical read painted a frame")
	}
	write(`{"n":2}`)
	if !run(job) {
		t.Fatal("a changed answer did not paint")
	}
	if err := os.Remove(answer); err != nil {
		t.Fatal(err)
	}
	if !run(job) {
		t.Fatal("a failed read did not paint")
	}
	write(`{"n":2}`)
	if !run(job) {
		t.Fatal("the read after a failure must paint")
	}
	if !run(read("other")) {
		t.Fatal("another job's first read must paint")
	}
	if applied != 6 {
		t.Fatalf("applied %d of 6 results; an unchanged read still applies", applied)
	}
}

// Saving the view state keeps only its own books: the save's result
// applies, but paints no frame (#7784).
func TestAViewStateSavePaintsNoFrame(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	board := &BoardSession{app: app, view: openViewSession(viewLayerPath(t.TempDir(), "default"), false, false)}
	app.tab = TabActivity
	save, ok := board.ViewJob(time.Now())
	if !ok {
		t.Fatal("a changed view queued no save")
	}
	if board.Apply(save.Run(nil)) {
		t.Fatal("the view-state save painted a frame")
	}
	if _, again := board.ViewJob(time.Now()); again {
		t.Fatal("the saved view was not kept as saved")
	}
}

// A selection's read always paints: the lane may have dropped an earlier
// identical one unapplied when the selection moved on, so the screen never
// showed it.
func TestASlotReadIsNeverMarkedUnchanged(t *testing.T) {
	core := fakeTMT(t, `printf '{"n":1}'`)
	job := LaneJob{slot: selectedSlot, work: func(core *Core) func(*boardApp) {
		_, _ = core.JSON("status")
		return func(*boardApp) {}
	}}
	memo := NewReadMemo()
	for run := range 2 {
		if job.RunRemembered(core, memo, func(BoardEvent) {}).unchanged {
			t.Fatalf("run %d of the same selected read came back unchanged", run+1)
		}
	}
}
