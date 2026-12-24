package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newDeleteFixture(t *testing.T) (string, *Core) {
	root := t.TempDir()
	room := `"room":{"id":"` + departRoom + `","name":"squad-product","revision":4,"retired":false}`
	os.WriteFile(filepath.Join(root, "full"), []byte(`{`+room+`,"members":[{"id":"`+departWorker+`","name":"worker","lifetime":"saved","metadata":{"squad.product.state":"working"}}]}`), 0o600)
	os.WriteFile(filepath.Join(root, "empty"), []byte(`{`+room+`,"members":[]}`), 0o600)
	core := fakeTMT(t, `root=`+root+`
printf '%s\n' "$*" >> "$root/calls"
roster=full; [ -e "$root/left" ] && roster=empty
case "$1:$2" in
  room:show) printf '{"room":{"id":"%s","name":"squad-product","retired":false}}\n' "`+departRoom+`" ;;
  room:list) printf '{"rooms":[{"id":"%s","name":"squad-product"}]}\n' "`+departRoom+`" ;;
  identity:show) printf '{"identity":{"id":"%s","name":"worker","lifetime":"saved"}}\n' "$3" ;;
  identity:meta) case "$3" in list) printf '{"metadata":{"squad.product.state":"working"}}\n' ;; *) printf '{}\n' ;; esac ;;
  room:leave) touch "$root/left"; printf '{}\n' ;;
  api:*)
    input=$(cat)
    printf '%s\n' "$input" >> "$root/calls"
    case "$input" in
      *'"rooms.roster"'*) cat "$root/$roster" ;;
      *'"view":"jobs"'*)
        [ -e "$root/hide" ] && [ -e "$root/left" ] && { printf '%s\n' '{"error":{"code":"STORAGE_UNAVAILABLE","message":"Store busy."}}'; exit 1; }
        pause=null; [ -e "$root/paused" ] && pause='{"by":"`+departWorker+`","atMs":5}'
        row=; [ -e "$root/job" ] && row=$(sed "s/PAUSE/$pause/g" "$root/job")
        printf '{"schemaVersion":1,"jobs":[%s],"nextCursor":null}\n' "$row" ;;
      *'"view":"job"'*) printf '{"schemaVersion":1,"job":%s}\n' "$(sed 's/PAUSE/null/g' "$root/job")" ;;
      *'"phase":"preview"'*)
        mutation=$(printf '%s' "$input" | sed 's/.*"mutation":\({[^}]*}\).*/\1/')
        printf '{"schemaVersion":1,"mutation":%s,"requiresConsent":true,"configurationRevision":3,"previewAtMs":9,"previewDigest":"d"}' "$mutation" > "$root/preview"
        cat "$root/preview" ;;
      *'"phase":"apply"'*) touch "$root/paused"; printf '{"schemaVersion":1,"preview":%s,"requiresConsent":false,"changed":true,"removed":false,"job":%s}\n' "$(cat "$root/preview")" "$(sed 's/PAUSE/{"by":"`+departWorker+`","atMs":5}/g' "$root/job")" ;;
      *'"rooms.retire"'*) [ -e "$root/refuse" ] && { printf '%s\n' '{"error":{"code":"ROOM_REVISION_CONFLICT","message":"Room changed."}}'; exit 1; }
        printf '{"id":"%s","retired":true}\n' "`+departRoom+`" ;;
      *) exit 2 ;;
    esac ;;
  *) exit 2 ;;
esac`)
	return root, core
}

func TestDeleteMovesMembersThenRetiresTheRoom(t *testing.T) {
	root, core := newDeleteFixture(t)
	plan, err := DeleteSquad(core, "product", nil, true, ConsentUnavailable, noAnswer())
	if err != nil || Encode(plan.Document) != `{"squad":"product","roomId":"`+departRoom+`","revision":4,"lead":false,"members":[{"id":"`+departWorker+`","name":"worker"}],"jobs":[]}` {
		t.Fatal(err, Encode(plan.Document))
	}
	if text := deleteText(plan.Document); text != "Delete squad product. Move worker to Common pool and keep them running. Room history is kept.\n" {
		t.Fatalf("%q", text)
	}
	if _, err := DeleteSquad(core, "product", nil, false, ConsentUnavailable, noAnswer()); err == nil || err.Code != "SQUAD_CONSENT_REQUIRED" {
		t.Fatal(err)
	}
	outcome, err := DeleteSquad(core, "product", nil, false, ConsentGiven, noAnswer())
	if err != nil || !outcome.Complete || Encode(outcome.Document.Get("closed")) != "true" {
		t.Fatal(err, Encode(outcome.Document))
	}
	calls, _ := os.ReadFile(filepath.Join(root, "calls"))
	if !strings.Contains(string(calls), `"operation":"rooms.retire","input":{"roomId":"`+departRoom+`","expectedRevision":4}`) {
		t.Fatal(string(calls))
	}
	if text := deleteText(outcome.Document); text != "Moved worker to Common pool.\nDeleted squad product. Room history is kept.\n" {
		t.Fatalf("%q", text)
	}
}

func TestDeleteReportsAnUnconfirmedRetirement(t *testing.T) {
	root, core := newDeleteFixture(t)
	os.WriteFile(filepath.Join(root, "refuse"), nil, 0o600)
	outcome, err := DeleteSquad(core, "product", nil, false, ConsentGiven, noAnswer())
	if err != nil || outcome.Complete || Encode(Path(outcome.Document, "failed", "stage")) != `"room"` {
		t.Fatal(err, Encode(outcome.Document))
	}
	if text := deleteText(outcome.Document); text != "Moved worker to Common pool.\nDeletion of product was not confirmed. Room changed.\n" {
		t.Fatalf("%q", text)
	}
}

// A delete that stops half way has paused the jobs already, so it says that and
// how to go on or back.
func TestAStoppedDeleteNamesItsPausedJobs(t *testing.T) {
	job := `{"id":"` + departJob + `","jobId":"` + departJob + `","displayId":"j1","revision":1,"legacy":{"roomId":"` + departRoom + `","cronId":1},"state":"on","nextRunAtMs":null,"target":{"identityName":"worker"},"manualPause":PAUSE,"definition":{"squadRoomId":"` + departRoom + `","ownerIdentityId":"` + departWorker + `","message":"check","title":null,"schedule":{"kind":"every","zone":"UTC","seconds":3600,"anchorMs":0,"from":null},"pause":PAUSE}}`
	for _, test := range []struct{ name, flag, stage, text, board string }{
		{"the room is not closed", "refuse", "room",
			"Moved worker to Common pool.\nDeletion of product was not confirmed. Room changed.\nThese jobs are paused now: j1.\n" +
				"To finish the delete, run it again: tmt ops squad delete product\n" +
				"To keep the squad, add its agents again: tmt ops squad add worker --squad product\nThen resume each job: tmt orch job resume j1\n",
			"Paused now: j1. Moved worker to Common pool; closing the room failed: Room changed. product still exists. Delete again to finish, or add the agents again and resume the jobs."},
		{"the jobs cannot be read", "hide", "jobs",
			"Moved worker to Common pool.\nDeletion of product was not confirmed. Store busy.\nIts jobs may be paused now. See them: tmt orch job ls\n" +
				"To finish the delete, run it again: tmt ops squad delete product\n",
			"Its jobs may be paused now. Moved worker to Common pool; pausing its jobs was not confirmed: Store busy. product still exists. Delete again to finish, or add the agents again and resume the jobs."},
	} {
		t.Run(test.name, func(t *testing.T) {
			root, core := newDeleteFixture(t)
			os.WriteFile(filepath.Join(root, "job"), []byte(job), 0o600)
			os.WriteFile(filepath.Join(root, test.flag), nil, 0o600)
			outcome, err := DeleteSquad(core, "product", nil, false, ConsentGiven, noAnswer())
			if err != nil || outcome.Complete || Path(outcome.Document, "failed", "stage") != test.stage {
				t.Fatal(err, Encode(outcome.Document))
			}
			if _, err := os.Stat(filepath.Join(root, "paused")); err != nil {
				t.Fatal("the job was not paused")
			}
			if text := deleteText(outcome.Document); text != test.text {
				t.Errorf("%q", text)
			}
			squad := &frozenSquad{room: roomTarget{name: "product"}, members: [][2]string{{departWorker, "worker"}}}
			if text, failed := squad.notice(outcome.Document, nil); !failed || text != test.board {
				t.Errorf("%q", text)
			}
		})
	}
}
