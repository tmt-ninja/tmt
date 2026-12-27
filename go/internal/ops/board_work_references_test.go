package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

const (
	workPage          = "33333333-3333-4333-8333-333333333333"
	workOther         = "44444444-4444-4444-8444-444444444444"
	workDonePage      = "55555555-5555-4555-8555-555555555555"
	workUncheckedPage = "66666666-6666-4666-8666-666666666666"
)

// workOwnerList is work_references/tests.rs owner_list.
func workOwnerList(now int64) string {
	at := func(ago int64) string { return Encode(Num(now - ago)) }
	return `{"spaceId":"fixture","projects":["Colab","Core"],"pages":[
	{"pageId":"` + workPage + `","workNumber":"COLAB-119","title":"Large \u001b[31mdesign reads","projects":["Colab","Core"],"lastUpdateAtMs":` + at(91_020_000) + `,
	 "link":"https://example.test/page","summary":{"status":"blocked","blockedSinceMs":` + at(91_020_000) + `,
	 "sectionProgress":{"done":2,"inProgress":1,"todo":1,"unknown":0,"total":4},
	 "sections":[{"id":"h1","title":"Handshake protocol","level":2,"done":1,"total":1,"state":"done"},
	  {"id":"h2","title":"Session auth token","level":2,"done":1,"total":1,"state":"done"},
	  {"id":"h3","title":"Reconnect prompt","level":2,"done":0,"total":1,"state":"needs-you"},
	  {"id":"h4","title":"Exponential backoff","level":2,"done":0,"total":1,"state":"unchecked"}],
	 "fields":{"owner":{"id":"` + sceneMember + `","name":"worker-before-rename"},"next":"Different next step","blocked":"Waiting \u001b]0;escape\u0007for the protocol decision"},
	 "todos":[{"id":"one","number":"COLAB-140","text":"Answer the scope questions","assignee":"worker","checked":false,"ask":"needs-you"},
	  {"id":"two","number":"COLAB-143","text":"Fix the mockup toolbar","assignee":"worker","checked":false,"ask":"sent"},
	  {"id":"three","text":"Unnumbered","assignee":"worker","checked":false},
	  {"id":"four","number":"COLAB-144","text":"Unassigned","checked":false}]}},
	{"pageId":"` + workOther + `","workNumber":"W-91","title":"Check the setup example","lastUpdateAtMs":` + at(301_000) + `,
	 "summary":{"status":"waiting-ci","sectionProgress":{"done":3,"inProgress":0,"todo":0,"unknown":0,"total":3},"fields":{"owner":{"id":"` + workOther + `","name":"sam"}}}},
	{"pageId":"` + workUncheckedPage + `","workNumber":"CORE-88","title":"Review the event contract","projects":["Core"],"lastUpdateAtMs":` + at(2_401_000) + `,
	 "summary":{"status":"unchecked","todosOmitted":true,"sectionsOmitted":true}},
	{"pageId":"` + workDonePage + `","workNumber":"COLAB-110","title":"Document page names","projects":["Colab"],"lastUpdateAtMs":` + at(121_000) + `,
	 "summary":{"status":"done","doneAtMs":` + at(121_000) + `,"release":"alpha.470"}}]}`
}

// agentsWorkCase is work_references/tests.rs agents_work: sam joins
// product with a W-91 page, and worker stays selected.
func agentsWorkCase(t *testing.T, look Look) *boardApp {
	app := sceneCase(t, "agents", look)
	workspace := &app.view.home.workspace
	workspace.Preferences.MotionOff = true
	room := sceneRoom
	sam := *workspace.Roster.Members[sceneMember]
	sam.ID, sam.Name = workOther, "sam"
	workspace.Roster.Members[workOther] = &sam
	for index := range workspace.Roster.Squads {
		if workspace.Roster.Squads[index].RoomID == room {
			workspace.Roster.Squads[index].Members = append(workspace.Roster.Squads[index].Members, workOther)
		}
	}
	row, _ := Decode([]byte(`{"id":"` + workOther + `","name":"sam","state":"working","presence":"active"}`))
	workspace.Rows[memberTarget(&room, workOther)] = row.(*Object)
	selected := memberTarget(&room, sceneMember)
	app.workspace.Selected = &selected
	document, err := Decode([]byte(workOwnerList(int64(app.nowMS))))
	if err != nil {
		t.Fatal(err)
	}
	snapshot, ok := decodeWorkSnapshot(document)
	if !ok {
		t.Fatal("owner list")
	}
	app.work.apply(time.Now(), snapshot, false)
	return app
}

func TestPageWorkBindsPageOwnersAndOnlyUniqueExactTodoNames(t *testing.T) {
	document, _ := Decode([]byte(strings.Replace(workOwnerList(1_800_000_000_000), `"assignee":"worker","checked":false,"ask":"sent"`, `"assignee":"worker\u001b[0m","checked":false,"ask":"sent"`, 1)))
	snapshot, ok := decodeWorkSnapshot(document)
	if !ok {
		t.Fatal("decode")
	}
	roster := &OpsRoster{Members: map[string]*OpsMember{sceneMember: {ID: sceneMember, Name: "worker"}}}
	if entry := snapshot.bound(roster)[sceneMember]; entry.binding.chip(entry.count) != "✕ COLAB-119 +1" {
		t.Fatalf("chip %q", entry.binding.chip(entry.count))
	}
	roster.Members[workDonePage] = &OpsMember{ID: workDonePage, Name: "worker"}
	if entry := snapshot.bound(roster)[sceneMember]; entry.binding.chip(entry.count) != "✕ COLAB-119" {
		t.Fatalf("a shared name binds no to-do: %q", entry.binding.chip(entry.count))
	}
	if snapshot.references.get("tmt/colab/colab-119") == nil || snapshot.references.get("COLAB-110") == nil ||
		snapshot.references.get("colab://block/"+workPage+"/h3") == nil {
		t.Fatalf("references %v", snapshot.references)
	}
}

func TestPageMessageReferences(t *testing.T) {
	ref := &workReference{number: "W-116", title: "Outline"}
	work := workReferences{ref.number: ref}
	for _, token := range []string{"tmt/page/W-116", "tmt/colab/W-116"} {
		got := expandWorkReferences(token, work, 100)
		if work.get(token) != ref || got == nil || *got != "tmt/page/W-116 (Outline)" {
			t.Fatalf("failed to resolve and send %q as a page reference", token)
		}
	}
}

func TestPageRecoveryOnNarrowBoard(t *testing.T) {
	for script, command := range map[string]string{
		`echo '{"error":{"code":"EXTENSION_NOT_INSTALLED","message":"missing"}}'; exit 3`: "tmt extension install page",
		`echo '{"pageId":"` + workPage + `","running":false}'`:                            "tmt page serve",
		`echo '{"pageId":"` + workPage + `","running":true,"link":null}'`:                 "tmt remote status",
	} {
		a := agentsWorkCase(t, boardLooks()[0].look)
		drawSized(a, 36, 15)
		a.opener = []string{"/usr/bin/false", "{url}"}
		a.openMemberLink(linkHit{target: linkTarget{kind: linkWork, value: "colab://block/" + workPage + "/h3"}})
		pressKey(a, tui.KeyEnter, 0)
		runJobs(t, a, fakeTMT(t, script))
		if got := screenOf(a, 36, 15); !strings.Contains(got, "✕ ") || !strings.Contains(got, command) {
			t.Errorf("expected %q in footer:\n%s", command, got)
		}
	}
}

func TestWorkReadsOncePerMinuteUntilPagesNeedsAnUpdate(t *testing.T) {
	var w workState
	now := time.Unix(1_800_000_000, 0)
	if !w.request(now) || w.request(now) {
		t.Fatal("one read at a time")
	}
	w.apply(now, &workSnapshot{space: "s", references: workReferences{}}, false)
	if w.request(now.Add(59*time.Second)) || !w.request(now.Add(60*time.Second)) {
		t.Fatal("the next read waits a minute from completion")
	}
	w.apply(now, nil, true)
	if !w.stale || w.bindings(&OpsRoster{}) != nil || w.request(now.Add(time.Hour)) {
		t.Fatal("a failed read marks the old chips stale; a missing --work stops reading")
	}
	w.explicit = true
	if !w.request(now) {
		t.Fatal("an explicit refresh reads again")
	}
}

func TestTheAgentsTabReadsPageWorkOnTheLane(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	core := fakeTMT(t, `[ "$*" = "page ls --work --json" ] || exit 8
echo '`+workOwnerList(int64(app.nowMS))+`'`)
	app.work = workState{}
	if progress := runJobs(t, app, core); len(progress) != 1 || progress[0] != "" || app.work.pending || app.work.snapshot == nil || app.work.nextRead.IsZero() {
		t.Fatalf("jobs %q work %+v", progress, app.work)
	}
	if progress := runJobs(t, app, core); len(progress) != 0 {
		t.Fatalf("read again within the minute: %q", progress)
	}
}

func TestWorkLinkChoice(t *testing.T) {
	a := agentsWorkCase(t, boardLooks()[0].look)
	dir := t.TempDir()
	opened := filepath.Join(dir, "opened")
	opener := filepath.Join(dir, "opener")
	writeExecutable(t, opener, "#!/bin/sh\nprintf '%s' \"$1\" > '"+opened+"'\n")
	a.opener = []string{opener, "{url}"}
	const link = "https://example.test/p/33333333#anchor=block-h3"
	core := fakeTMT(t, `[ "$*" = "page open `+workPage+` --block h3 --json" ] || exit 8
echo '{"pageId":"`+workPage+`","running":true,"link":"`+link+`"}'`)
	key := "colab://block/" + workPage + "/h3"
	choose := func() {
		a.openMemberLink(linkHit{target: linkTarget{kind: linkWork, value: key}})
		if a.menu == nil || len(a.menu.entries) != 2 || a.menu.entries[1].kind != choiceLinkCopy {
			t.Fatal("expected Work menu with Copy")
		}
	}
	choose()
	pressKey(a, tui.KeyEnter, 0)
	if progress := runJobs(t, a, core); len(progress) != 1 || a.notice == nil || a.notice.text != "Opened block." {
		t.Fatalf("jobs %v notice %+v", progress, a.notice)
	}
	for deadline := time.Now().Add(5 * time.Second); ; {
		raw, _ := os.ReadFile(opened)
		if string(raw) == link {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("opener received %q", raw)
		}
		time.Sleep(10 * time.Millisecond)
	}
	choose()
	a.work.snapshot.references[key] = &workReference{number: key, page: workPage, block: "h4"}
	pressKey(a, tui.KeyEnter, 0)
	if len(a.TakeJobs()) != 0 || a.notice == nil || !strings.Contains(a.notice.text, "changed") {
		t.Fatal("a refresh redirected an open menu")
	}
	a.openWorkLink("tmt/page/colab-119", tui.Rect{})
	if a.menu == nil || a.menu.entries[0].work.page != workPage {
		t.Fatal("number alias failed")
	}
	copyPath := filepath.Join(dir, "copied")
	clipboard := filepath.Join(dir, "clipboard")
	writeExecutable(t, clipboard, "#!/bin/sh\ncat > '"+copyPath+"'\n")
	a.clipboard = []string{clipboard}
	pressKey(a, tui.KeyDown, 0)
	pressKey(a, tui.KeyEnter, 0)
	runJobs(t, a, core)
	if raw, _ := os.ReadFile(copyPath); string(raw) != "tmt/page/colab-119" {
		t.Fatalf("copied %q", raw)
	}
}

func TestWorkLinkResolution(t *testing.T) {
	const page = "https://example.test/p/33333333"
	const reply = `{"pageId":"` + workPage + `","running":true,"shortLink":"` + page + `"}`
	for _, tc := range []struct{ name, refusal, want string }{
		{"unstructured", `echo '{"code":"COLAB_NOT_STRUCTURED","message":"plain page"}' >&2`, "Opened page."},
		{"legacy", `echo "{\"error\":{\"code\":\"COLAB_INPUT_INVALID\",\"message\":\"error: unexpected argument '--block' found\"}}"`, "Opened the page. This version cannot open a section."},
		{"missing", `echo '{"error":{"code":"COLAB_BLOCK_NOT_FOUND","message":"gone"}}'`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core := fakeTMT(t, `case "$*" in
"page open `+workPage+` --block h3 --json") `+tc.refusal+`; exit 1;;
"page open `+workPage+` --json") echo '`+reply+`';;
*) exit 9;;
esac`)
			link, notice, err := (workReference{page: workPage, block: "h3"}).openLink(core)
			if tc.want == "" {
				if err == nil || err.Code != "COLAB_BLOCK_NOT_FOUND" || link != "" {
					t.Fatal("missing block must not fall back")
				}
			} else if err != nil || link != page || notice != tc.want {
				t.Fatalf("%q %q %v", link, notice, err)
			}
		})
	}
	for _, tc := range []struct {
		field         string
		value         any
		block, reason string
	}{
		{"pageId", workOther, "", "selected page"},
		{"running", false, "", "stopped"},
		{"shortLink", nil, "", "No page link"},
		{"shortLink", "file:///tmp/other", "", "valid web link"},
		{"shortLink", page + "#anchor=block-h30", "h3", "selected block"},
	} {
		doc, _ := Decode([]byte(reply))
		doc.(*Object).Set(tc.field, tc.value)
		core := fakeTMT(t, "echo '"+Encode(doc)+"'")
		link, _, err := (workReference{page: workPage, block: tc.block}).openLink(core)
		if link != "" || err == nil || !strings.Contains(err.Message, tc.reason) {
			t.Fatalf("%s got %q %v", tc.reason, link, err)
		}
	}
}
