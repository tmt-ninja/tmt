package ops

import (
	"strings"
	"testing"
)

func TestARunResultMessageKeepsTheNewestLinesThatFitInAFence(t *testing.T) {
	result := Obj("exitCode", Num(0), "startedMs", Num(0), "endedMs", Num(2_000), "stdout", "one\n```two\nthree\n", "stderr", "")
	text, ok := runResultMessage("make test", result, 1_000)
	if !ok || text != "! make test\n✓ exited 0 · 2s\n\n~~~\none\n```two\nthree\n~~~" {
		t.Fatalf("%v %q", ok, text)
	}
	result.Set("stdout", strings.Repeat("output line\n", 20))
	full, _ := runResultMessage("make test", result, 1_000)
	short, ok := runResultMessage("make test", result, len(full)-1)
	if !ok || !strings.Contains(short, "(3 earlier lines omitted)") || strings.Count(short, "output line") != 17 {
		t.Fatalf("%v %q", ok, short)
	}
	if _, ok := runResultMessage("make test", result, 10); ok {
		t.Fatal("nothing fits")
	}
}

func TestRunResultHintsShortenToTheRoomLeft(t *testing.T) {
	if got := runResultHints(false, 20); got != "e edit · Esc close" {
		t.Fatal(got)
	}
	if got := runResultHints(true, 20); got != "s send · Esc close" {
		t.Fatal(got)
	}
	if got := runResultHints(true, 3); got != "" {
		t.Fatal(got)
	}
}

func TestLiveOutputJoinsPartialLinesOfOneStream(t *testing.T) {
	s := standaloneState{runID: 1, page: &runPage{kind: runPageRunning}}
	s.progress(1, "a", false, false)
	s.progress(1, "b\nc", false, false)
	s.progress(1, "d\n", true, false)
	s.progress(2, "ignored\n", false, false)
	if len(s.live) != 3 || s.live[0].text != "ab" || s.live[1].text != "c" || s.live[2].text != "d" || !s.live[2].stderr {
		t.Fatalf("%+v", s.live)
	}
}
