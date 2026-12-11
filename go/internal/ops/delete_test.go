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
  room:show) printf '{"room":{"id":"%s","name":"squad-product"}}\n' "`+departRoom+`" ;;
  room:list) printf '{"rooms":[{"id":"%s","name":"squad-product"}]}\n' "`+departRoom+`" ;;
  identity:show) printf '{"identity":{"id":"%s","name":"worker","lifetime":"saved"}}\n' "$3" ;;
  identity:meta) case "$3" in list) printf '{"metadata":{"squad.product.state":"working"}}\n' ;; *) printf '{}\n' ;; esac ;;
  room:leave) touch "$root/left"; printf '{}\n' ;;
  api:*)
    input=$(cat)
    printf '%s\n' "$input" >> "$root/calls"
    case "$input" in
      *'"rooms.roster"'*) cat "$root/$roster" ;;
      *'"view":"jobs"'*) printf '{"schemaVersion":1,"jobs":[],"nextCursor":null}\n' ;;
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
	plan, err := DeleteSquad(core, "product", true, ConsentUnavailable, ConsentUnavailable, noAnswer())
	if err != nil || Encode(plan.Document) != `{"squad":"product","roomId":"`+departRoom+`","revision":4,"lead":false,"members":[{"id":"`+departWorker+`","name":"worker"}]}` {
		t.Fatal(err, Encode(plan.Document))
	}
	if text := deleteText(plan.Document); text != "Delete squad product. Move worker to Common pool and keep them running. Room history is kept.\n" {
		t.Fatalf("%q", text)
	}
	if _, err := DeleteSquad(core, "product", false, ConsentUnavailable, ConsentUnavailable, noAnswer()); err == nil || err.Code != "SQUAD_CONSENT_REQUIRED" {
		t.Fatal(err)
	}
	outcome, err := DeleteSquad(core, "product", false, ConsentGiven, ConsentUnavailable, noAnswer())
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
	outcome, err := DeleteSquad(core, "product", false, ConsentGiven, ConsentUnavailable, noAnswer())
	if err != nil || outcome.Complete || Encode(Path(outcome.Document, "failed", "stage")) != `"room"` {
		t.Fatal(err, Encode(outcome.Document))
	}
	if text := deleteText(outcome.Document); text != "Moved worker to Common pool.\nDeletion of product was not confirmed. Room changed.\n" {
		t.Fatalf("%q", text)
	}
}
