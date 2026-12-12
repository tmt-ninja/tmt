package ops

import "testing"

func TestAPaneScreenIsOnlyTheAskedIdentitysAnsiOrPlainText(t *testing.T) {
	id := "11111111-1111-4111-8111-111111111111"
	answer := func(identity, format string) *Object {
		return Obj("identityId", identity, "host", "tmux", "format", format, "text", "\x1b[31mhi\x1b[0m\nthere")
	}
	screen := paneScreenFrom(id, answer(id, "ansi"), 7)
	if screen.kind != screenShown || len(screen.rows) != 2 || screen.width != 5 || screen.readMS != 7 {
		t.Fatalf("%+v", screen)
	}
	for _, bad := range []*Object{answer("22222222-2222-4222-8222-222222222222", "ansi"), answer(id, "html"), Obj("identityId", id, "format", "ansi")} {
		if paneScreenFrom(id, bad, 0).kind != screenUnavailable {
			t.Fatalf("%v", bad)
		}
	}
}

func TestAFailedScreenReadKeepsTheLastScreenAndBacksOff(t *testing.T) {
	var screen liveScreen
	screen.apply(shownScreen("ok", 0), 0)
	screen.apply(screenObservation{kind: screenUnavailable, reason: "slow"}, 1_000)
	if screen.observation.kind != screenShown || screen.failed == nil || screen.dueMS != 3_000 {
		t.Fatalf("%+v", screen)
	}
	for range 4 {
		screen.apply(screenObservation{kind: screenUnavailable}, 10_000)
	}
	if screen.dueMS != 18_000 {
		t.Fatalf("the wait stops at 8 s: %d", screen.dueMS)
	}
	screen.apply(screenObservation{kind: screenGone}, 20_000)
	if screen.observation.kind != screenGone || screen.failed != nil || screen.dueMS != 21_000 {
		t.Fatalf("%+v", screen)
	}
}
