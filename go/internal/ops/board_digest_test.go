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
	if a.digest.menu == nil {
		t.Fatal("missing menu", a.notice)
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
}
