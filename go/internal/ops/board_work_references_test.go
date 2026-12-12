package ops

import (
	"strings"
	"testing"
	"time"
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

func TestColabWorkBindsPageOwnersAndOnlyUniqueExactTodoNames(t *testing.T) {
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

func TestWorkReadsOncePerMinuteUntilColabNeedsAnUpdate(t *testing.T) {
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

func TestTheAgentsTabReadsColabWorkOnTheLane(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	core := keysTMT(t, app)
	app.work = workState{}
	if progress := runJobs(t, app, core); len(progress) != 1 || progress[0] != "" || app.work.pending || app.work.nextRead.IsZero() {
		t.Fatalf("jobs %q work %+v", progress, app.work)
	}
	if progress := runJobs(t, app, core); len(progress) != 0 {
		t.Fatalf("read again within the minute: %q", progress)
	}
}
