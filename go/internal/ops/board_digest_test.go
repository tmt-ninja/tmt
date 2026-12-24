package ops

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func TestBoardDigestSourcesAndRetention(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	f := newCronFixture(t)
	vectors, _ := Arr(Path(digestVectors(t), "status"))
	response := Path(vectors[0], "response")
	f.change(func(m *Object) {
		m.Set("digestStatus", response)
	})
	a.digestWindow = DigestWeek
	a.digestViewed(a.view)
	if a.labels.digestSource != 1 {
		t.Fatal("missing initial loading state")
	}
	read := func() {
		t.Helper()
		jobs := a.digestReadJobs()
		if len(jobs) != 1 {
			t.Fatalf("got %d reads", len(jobs))
		}
		a.Apply(jobs[0].Run(f.core))
	}
	read()
	if _, stale, ok := a.labels.digest(); !ok || stale {
		t.Fatal("missing live status", a.notice)
	}
	if jobs := a.digestReadJobs(); len(jobs) != 0 {
		t.Fatal("duplicate read")
	}
	calls := Encode(f.model().Get("calls"))
	if !strings.Contains(calls, `["digest","status","--window","7d","--json"]`) {
		t.Fatal(calls)
	}
	now := a.digest.last["digest"]
	a.applyDigestLabels([]string{"digest"}, nil, DigestWeek, now.Add(time.Second))
	if _, stale, ok := a.labels.digest(); !ok || !stale {
		t.Fatal("lost short-lived stale read")
	}
	a.applyDigestLabels([]string{"digest"}, nil, DigestWeek, now.Add(31*time.Second))
	if _, _, ok := a.labels.digest(); ok {
		t.Fatal("expired labels")
	}
	a.snapshot().labelSources = nil
	a.digestViewed(a.view)
	if a.labels.digestSource != 0 {
		t.Fatal("disabled source still paints")
	}
	for _, tc := range []struct {
		sources string
		want    []string
		invalid bool
	}{
		{`[]`, nil, false}, {`["digest","stats-2"]`, []string{"digest", "stats-2"}, false}, {`["ops"]`, nil, true}, {`["-bad"]`, nil, true}, {`["digest","digest"]`, nil, true},
	} {
		path := sceneConfigFile(t, a)
		if err := os.WriteFile(path, []byte("[labels]\nsources="+tc.sources+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		config, err := ReadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		got, e := config.labelSources()
		if (e != nil) != tc.invalid || !slices.Equal(got, tc.want) {
			t.Fatalf("%s: %v %v", tc.sources, got, e)
		}
	}
}

func digestChoiceFixture() digestAsk {
	return digestAsk{room: cronRoomID, squad: "product", id: cronWorker, member: "worker", choose: &labelChoose{
		options: []labelOffer{{"Auto", "auto"}, {"Off", "off"}}, current: "off", argv: []string{"digest", cronWorker, labelValueMarker},
	}}
}

func TestBoardDigestRechecksBeforeChanging(t *testing.T) {
	f := newCronFixture(t)
	t.Parallel()
	ask := digestChoiceFixture()
	f.change(func(m *Object) { m.Set("caller", cronLead) })
	actor, problem := ask.grant(f.core)
	if problem != "" || actor.ID != cronLead {
		t.Fatal(problem, actor)
	}
	f.change(func(m *Object) { m.Set("rosterWithout", []any{cronLead}) })
	if _, ok := ask.apply(f.core, actor, labelOffer{"Off", "off"}); ok {
		t.Fatal("removed lead admitted")
	}
	f.change(func(m *Object) { m.Set("caller", nil).Set("rosterWithout", []any{}) })
	if _, ok := ask.apply(f.core, actor, labelOffer{"Off", "off"}); ok {
		t.Fatal("changed actor admitted")
	}
	if strings.Contains(Encode(f.model().Get("calls")), `"command":["digest"`) {
		t.Fatal("refusal still wrote")
	}
	actor, problem = ask.grant(f.core)
	if problem != "" {
		t.Fatal(problem)
	}
	if message, ok := ask.apply(f.core, actor, labelOffer{"Auto", "auto"}); !ok {
		t.Fatal(message)
	}
	calls := Encode(f.model().Get("calls"))
	if !strings.Contains(calls, `["digest","`+cronWorker+`","auto"]`) || strings.Count(calls, `"command":["digest"`) != 1 {
		t.Fatal(calls)
	}
}

// The board and the command line refuse for the same reason in their own words.
func TestBoardDigestSaysWhoStartedTheBoard(t *testing.T) {
	f := newCronFixture(t)
	t.Parallel()
	f.change(func(m *Object) { m.Set("caller", nil).Set("callerKind", "agent") })
	if _, problem := digestChoiceFixture().grant(f.core); !strings.HasPrefix(problem, "Digest is unchanged: an agent started this board") {
		t.Errorf("the board says %q", problem)
	}
	if _, err := managementActor(f.core, nil, digestRules); err == nil || err.Code != "SQUAD_SENDER_UNKNOWN" || !strings.HasPrefix(err.Message, "Not done: TMT cannot tell who is asking") {
		t.Errorf("the command says %v", err)
	}
}

func TestBoardDigestKeyboard(t *testing.T) {
	for _, width := range []uint16{160, 100, 80, 60} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			a := sceneBoard(t, boardLooks()[0].look)
			ask := digestChoiceFixture()
			a.showDigestMenu(ask, ManagementActor{cronLead, "Sol"})
			press := func(k tui.KeyCodeKind) { a.key(plainKey(tui.KeyCode{Kind: k})) }
			check := func(index int, label string) {
				t.Helper()
				b := tui.EmptyBuffer(tui.NewRect(0, 0, width, 36))
				a.renderFrame(b)
				if a.digest.menu == nil || a.digest.menu.choices.selected != index || !bufferContains(b, label) || a.digest.menu.custom == nil && !bufferContains(b, "›") {
					lines, _ := encodeFrame(b)
					t.Fatal(strings.Join(lines, "\n"))
				}
			}
			check(1, "Off  (current)")
			press(tui.KeyUp)
			press(tui.KeyUp)
			check(0, "Auto")
			press(tui.KeyDown)
			press(tui.KeyDown)
			press(tui.KeyDown)
			check(2, "Custom")
			press(tui.KeyEnter)
			if a.digest.menu == nil || a.digest.menu.custom == nil {
				t.Fatal("missing custom input")
			}
			a.paste("10m")
			check(2, "10m")
			press(tui.KeyEsc)
			if a.modalOpen() || len(a.jobs) != 0 {
				t.Fatal("cancel left a modal or submitted a write")
			}
		})
	}
}

func openCustomDigest(t *testing.T) *boardApp {
	t.Helper()
	a := sceneBoard(t, boardLooks()[0].look)
	a.showDigestMenu(digestChoiceFixture(), ManagementActor{cronLead, "Sol"})
	drawSized(a, 36, 15)
	pressKey(a, tui.KeyDown, 0)
	drawSized(a, 36, 15)
	pressKey(a, tui.KeyEnter, 0)
	drawSized(a, 36, 15)
	if a.digest.menu == nil || a.digest.menu.custom == nil {
		t.Fatal("Custom did not open")
	}
	return a
}

func TestBoardDigestRejectedInputCannotSubmitDefaultOrPreviousValue(t *testing.T) {
	for _, prior := range []string{"", "10m", strings.Repeat("1", 128)} {
		t.Run(fmt.Sprint(len(prior)), func(t *testing.T) {
			a := openCustomDigest(t)
			m := a.digest.menu
			a.paste(prior)
			if len(prior) == 128 {
				a.key(plainKey(tui.CharKey('s')))
			} else {
				a.paste(strings.Repeat("x", 129))
			}
			screen := screenOf(a, 36, 15)
			pressKey(a, tui.KeyEnter, 0)
			if len(a.jobs) != 0 || a.digest.menu != m {
				t.Fatalf("rejected input submitted %q or closed the draft: %d jobs\n%s", prior, len(a.jobs), screen)
			}
			if !strings.Contains(screen, "128 bytes") || m.custom.String() != prior {
				t.Fatalf("expected the limit and the preserved value\n%s", screen)
			}
			if set := m.hits.Buttons[0]; set != nil {
				a.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: set.X, Row: set.Y})
			}
			pressKey(a, tui.KeyHome, 0)
			pressKey(a, tui.KeyEnd, 0)
			pressKey(a, tui.KeyEnter, 0)
			if len(a.jobs) != 0 || a.digest.menu != m {
				t.Fatal("mouse or navigation bypassed the rejection")
			}
			a.key(tui.NewKeyEvent(tui.CharKey('u'), tui.KeyModControl))
			a.paste("20s")
			if screen := screenOf(a, 36, 15); strings.Contains(screen, "128 bytes") || m.custom.String() != "20s" {
				t.Fatalf("retry did not replace the duration\n%s", screen)
			}
			pressKey(a, tui.KeyEnter, 0)
			if len(a.jobs) != 1 || a.digest.menu != nil {
				t.Fatal("corrected duration did not submit once")
			}
		})
	}
}

func TestBoardDigestCustomShowsResetAndRespectsFocus(t *testing.T) {
	a := openCustomDigest(t)
	for _, width := range []uint16{36, 48, 80} {
		screen := screenOf(a, width, 15)
		if !strings.Contains(screen, "20s, 10m or 1h") || !strings.Contains(screen, "Empty restores default") {
			t.Fatalf("missing Custom instructions at %d\n%s", width, screen)
		}
	}
	a.paste("20s")
	pressKey(a, tui.KeyBackTab, 0)
	a.paste("1h")
	m := a.digest.menu
	if m.custom.String() != "20s" || m.state.Focus != (tui.Focus{Kind: tui.FocusButtons, Index: 1}) {
		t.Fatal("Cancel should own input")
	}
	pressKey(a, tui.KeyEnter, 0)
	if a.modalOpen() || len(a.jobs) != 0 {
		t.Fatal("Cancel submitted a change")
	}
}

func TestBoardDigestCustomPointerEditsThePaintedValue(t *testing.T) {
	a := openCustomDigest(t)
	a.paste("10m")
	drawSized(a, 36, 15)
	m := a.digest.menu
	field := m.hits.Fields[0]
	a.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: field.X + 1, Row: field.Y})
	pressKey(a, tui.KeyBackspace, 0)
	a.key(plainKey(tui.CharKey('2')))
	drawSized(a, 36, 15)
	if m.custom.String() != "20m" || a.inputCaret == nil || *a.inputCaret != (tui.Position{X: field.X + 1, Y: field.Y}) {
		t.Fatalf("edit %q caret %v field %v", m.custom.String(), a.inputCaret, field)
	}
	pressKey(a, tui.KeyTab, 0)
	if screen := screenOf(a, 36, 15); !strings.Contains(screen, "›Set") || a.inputCaret != nil {
		t.Fatalf("focus did not move to Set\n%s", screen)
	}
}

func TestBoardDigestCustomChangeStaysWithTheSelectedIdentity(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	f := newCronFixture(t)
	f.change(func(m *Object) { m.Set("room", sceneRoom) })
	draw := func() { a.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 100, 36))) }
	key := func(code tui.KeyCode) { a.key(plainKey(code)); draw() }
	run := func() {
		t.Helper()
		if len(a.jobs) != 1 {
			t.Fatalf("expected exactly one job, got %d (%+v)", len(a.jobs), a.notice)
		}
		job := a.jobs[0]
		a.jobs = nil
		a.Apply(job.Run(f.core))
		draw()
	}
	choose := digestChoiceFixture().choose
	a.labels.sources = []labelSource{{name: "digest", snapshot: labelSnapshot{rows: labelRows{sceneMember: {{action: choose}}}}}}
	draw()
	key(tui.CharKey('D'))
	if len(a.jobs) != 0 || a.digest.menu != nil {
		t.Fatal("choice targeted a different member")
	}
	choose.argv[1] = sceneMember
	a.labels.sources[0].snapshot.stale = true
	key(tui.CharKey('D'))
	if len(a.jobs) != 0 {
		t.Fatal("stale action admitted")
	}
	a.labels.sources[0].snapshot.stale = false
	key(tui.CharKey('D'))
	run()
	if a.digest.menu == nil || a.notice != nil {
		t.Fatal("missing menu, or its progress line stays", a.notice)
	}
	key(tui.KeyCode{Kind: tui.KeyDown})
	key(tui.KeyCode{Kind: tui.KeyEnter})
	a.paste("10m")
	key(tui.KeyCode{Kind: tui.KeyEnter})
	run()
	calls := Encode(f.model().Get("calls"))
	if !strings.Contains(calls, `["digest","`+sceneMember+`","10m"]`) || strings.Count(calls, `"command":["digest"`) != 1 || a.modalOpen() || a.notice == nil || a.notice.failed {
		t.Fatalf("expected one exact custom setting, got %+v %s", a.notice, calls)
	}

	key(tui.CharKey('D'))
	run()
	key(tui.KeyCode{Kind: tui.KeyDown})
	key(tui.KeyCode{Kind: tui.KeyEnter})
	a.paste("10m")
	a.key(tui.NewKeyEvent(tui.CharKey('u'), tui.KeyModControl))
	key(tui.KeyCode{Kind: tui.KeyEnter})
	run()
	calls = Encode(f.model().Get("calls"))
	if !strings.Contains(calls, `["digest","`+sceneMember+`","default"]`) || strings.Count(calls, `"command":["digest"`) != 2 || a.modalOpen() || a.notice == nil || a.notice.failed {
		t.Fatalf("clearing Custom should restore the same member's default once, got %+v %s", a.notice, calls)
	}
}
