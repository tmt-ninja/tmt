package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Ports of the membership cases in cron_service/tests.rs over a small fake Core.
const (
	departRoom   = "11111111-1111-4111-8111-111111111111"
	departJob    = "33333333-3333-4333-8333-333333333333"
	departWorker = "66666666-6666-4666-8666-666666666666"
)

func newDepartureFixture(t *testing.T) (string, *Core) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "metadata"), []byte(`{"metadata":{"squad.product.state":"working","squad.other.task":"kept","task":"identity field"}}`), 0o600)
	core := fakeTMT(t, `root=`+root+`
printf '%s\n' "$*" >> "$root/calls"
row='{"jobId":"`+departJob+`","revision":1,"legacy":{"roomId":"`+departRoom+`","cronId":1},"state":"on","nextRunAtMs":null,"definition":{"squadRoomId":"`+departRoom+`","ownerIdentityId":"`+departWorker+`","message":"check","title":null,"schedule":{"kind":"every","zone":"UTC","seconds":3600,"anchorMs":0,"from":null},"pause":PAUSE}}'
pause=null; [ -e "$root/paused" ] && pause='{"by":"`+departWorker+`","atMs":5}'
row=$(printf '%s' "$row" | sed "s/PAUSE/$pause/")
written='{"id":"`+departJob+`","revision":2,"legacy":{"roomId":"`+departRoom+`","cronId":1},"manualPause":{"by":"`+departWorker+`","atMs":5},"definition":{"squadRoomId":"`+departRoom+`","ownerIdentityId":"`+departWorker+`","message":"check","title":null,"schedule":{"kind":"every","zone":"UTC","seconds":3600,"anchorMs":0,"from":null}}}'
case "$1:$2" in
  identity:show) printf '{"identity":{"id":"%s","name":"worker","lifetime":"saved"}}\n' "$3" ;;
  identity:meta)
    case "$3" in
      list) cat "$root/metadata" ;;
      rm) [ -e "$root/fail-rm" ] && { printf '%s\n' '{"error":{"code":"STORAGE_UNAVAILABLE","message":"Store busy."}}'; exit 1; }
          printf '%s\n' "$4" >> "$root/removed"; printf '{}\n' ;;
    esac ;;
  room:leave)
    [ -e "$root/paused" ] && touch "$root/paused-at-leave"
    [ -e "$root/lose-leave" ] && { printf '%s\n' '{"error":{"code":"SQUAD_CORE_UNAVAILABLE","message":"tmt exited."}}'; exit 1; }
    printf '{}\n' ;;
  api:*)
    input=$(cat)
    case "$input" in
      *'"rooms.roster"'*) printf '{"room":{"id":"%s","name":"squad-product","revision":4,"retired":false},"members":[{"id":"%s","name":"worker","lifetime":"saved","metadata":{}}]}\n' "`+departRoom+`" "`+departWorker+`" ;;
      *'"view":"jobs"'*) printf '{"schemaVersion":1,"jobs":[%s],"nextCursor":null}\n' "$row" ;;
      *'"view":"job"'*) printf '{"schemaVersion":1,"job":%s}\n' "$row" ;;
      *'"phase":"preview"'*)
        mutation=$(printf '%s' "$input" | sed 's/.*"mutation":\({[^}]*}\).*/\1/')
        printf '{"schemaVersion":1,"mutation":%s,"requiresConsent":true,"configurationRevision":3,"previewAtMs":9,"previewDigest":"d"}' "$mutation" > "$root/preview"
        cat "$root/preview" ;;
      *'"phase":"apply"'*) touch "$root/paused"; printf '{"schemaVersion":1,"preview":%s,"requiresConsent":false,"changed":true,"removed":false,"job":%s}\n' "$(cat "$root/preview")" "$written" ;;
      *) exit 2 ;;
    esac ;;
  *) exit 2 ;;
esac`)
	return root, core
}

func TestRemovePausesBeforeLeaveAndClearsOnlyThisSquad(t *testing.T) {
	root, core := newDepartureFixture(t)
	outcome, err := RemoveMember(core, &Squad{Name: "product", RoomID: departRoom}, departWorker)
	if err != nil || !outcome.Complete {
		t.Fatal(err, Encode(outcome.Document))
	}
	if got := Encode(outcome.Document); got != `{"squad":"product","removed":{"id":"`+departWorker+`","name":"worker"},"cleared":["state"],"pausedTimers":["c1"]}` {
		t.Fatal(got)
	}
	if _, err := os.Stat(filepath.Join(root, "paused-at-leave")); err != nil {
		t.Fatal("not paused before leave")
	}
	if removed, _ := os.ReadFile(filepath.Join(root, "removed")); string(removed) != "squad.product.state\n" {
		t.Fatalf("%q", removed)
	}
	if text := membershipText("rm", outcome.Document, plain); text != "✓ Removed worker from squad product; cleared state\n" {
		t.Fatalf("%q", text)
	}
}

func TestRemoveReportsUnknownLeaveAndFailedClear(t *testing.T) {
	root, core := newDepartureFixture(t)
	os.WriteFile(filepath.Join(root, "lose-leave"), nil, 0o600)
	outcome, err := RemoveMember(core, &Squad{Name: "product", RoomID: departRoom}, departWorker)
	calls, _ := os.ReadFile(filepath.Join(root, "calls"))
	if err != nil || outcome.Complete || outcome.Document.Get("removed") != nil || Encode(Path(outcome.Document, "failed", "status")) != `"Unknown"` || strings.Count(string(calls), "room leave") != 1 {
		t.Fatal(err, Encode(outcome.Document))
	}
	failures := membershipFailures("rm", outcome.Document)
	if len(failures) != 1 || failures[0][0] != "Removal Unknown at membership: tmt exited. Timers c1 are paused. Refresh membership before another attempt." {
		t.Fatal(failures)
	}
	root, core = newDepartureFixture(t)
	os.WriteFile(filepath.Join(root, "fail-rm"), nil, 0o600)
	outcome, _ = RemoveMember(core, &Squad{Name: "product", RoomID: departRoom}, departWorker)
	if outcome.Complete || Encode(Path(outcome.Document, "removed", "id")) != `"`+departWorker+`"` || Encode(Path(outcome.Document, "failed", "stage")) != `"metadata clear"` || Encode(Path(outcome.Document, "failed", "status")) != `"Unknown"` {
		t.Fatal(Encode(outcome.Document))
	}
}
