package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Ports of membership/publish.rs tests.
const (
	leadOne      = "22222222-2222-4222-8222-222222222222"
	leadTwo      = "44444444-4444-4444-8444-444444444444"
	leadExternal = "55555555-5555-4555-8555-555555555555"
)

type publishFixture struct {
	root string
	core *Core
}

func newPublishFixture(t *testing.T) *publishFixture {
	root := t.TempDir()
	f := &publishFixture{root: root}
	f.put("rooms", `{"rooms":[{"id":"a","name":"squad-a"},{"id":"b","name":"squad-b"}]}`)
	f.put("a", `{"members":[{"id":"`+leadOne+`","name":"one","lifetime":"saved","metadata":{"squad.a.lead.marker":"true"}}]}`)
	f.put("b", `{"members":[{"id":"`+leadOne+`","name":"one","lifetime":"saved","metadata":{"squad.b.lead.marker":"true"}},{"id":"`+leadTwo+`","name":"two","lifetime":"saved","metadata":{"squad.b.role":"lead"}}]}`)
	f.put("caller", `{"bound":false}`)
	f.put("current", `{"configurationRevision":7,"leads":[{"identityId":"`+leadExternal+`","name":"external","retired":false}]}`)
	f.put("preview", `{"schemaVersion":1,"configurationRevision":7,"previewAtMs":1791600000000,"timeZone":"Asia/Tokyo","mutation":{"kind":"leads.set","identityIds":["`+leadOne+`","`+leadTwo+`"]},"before":{},"after":{},"changes":[],"validUntilMs":null,"requiresConsent":true,"previewDigest":"digest"}`)
	f.core = fakeTMT(t, `root=`+root+`
respond() {
  value=$(cat "$root/$1")
  printf '%s\n' "$value"
  case "$value" in *'"error"'*) return 1 ;; esac
}
case "$1" in
  whoami) respond caller; exit $? ;;
  room) respond rooms; exit $? ;;
  api)
    input=$(cat)
    printf '%s\n' "$input" >> "$root/calls"
    case "$input" in
      *'"operation":"rooms.roster"'*)
        case "$input" in *'"room":"a"'*) respond a ;; *) respond b ;; esac ;;
      *'"operation":"orchestration.read"'*) respond current ;;
      *'"phase":"preview"'*) respond preview ;;
      *) printf '%s\n' '{"error":{"code":"ORCH_CONFLICT","message":"Core configuration changed; preview again."}}'; exit 1 ;;
    esac ;;
  *) exit 2 ;;
esac`)
	return f
}

func (f *publishFixture) put(file, value string) {
	os.WriteFile(filepath.Join(f.root, file), []byte(value), 0o600)
}

func (f *publishFixture) calls() string {
	data, _ := os.ReadFile(filepath.Join(f.root, "calls"))
	return string(data)
}

func (f *publishFixture) outcome() Outcome {
	return done(Obj("squad", "a", "lead", Obj("id", leadOne, "name", "one")))
}

func noAnswer() asker { return asker{stdin: strings.NewReader(""), stderr: &strings.Builder{}} }

func TestPublicationUsesAllSquadsAndShowsCoreOnlyRemovals(t *testing.T) {
	f := newPublishFixture(t)
	mutation, after, err := leadIntent(f.core, "")
	if err != nil {
		t.Fatal(err)
	}
	preview, err := prepareLeads(f.core, mutation, after)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != 2 || !strings.Contains(f.calls(), `"input":{"phase":"preview","mutation":{"kind":"leads.set","identityIds":["`+leadOne+`","`+leadTwo+`"]}}`) {
		t.Fatal(f.calls())
	}
	text := preview.Text()
	if !strings.Contains(text, "Remove: external") || !strings.Contains(text, "Add: one") || !strings.Contains(text, "Core revision 7 · 1 removed · 2 added") {
		t.Fatal(text)
	}
}

func TestPublicationWithoutConsentNeverApplies(t *testing.T) {
	f := newPublishFixture(t)
	outcome := publishLeads(f.core, f.outcome(), ConsentUnavailable, noAnswer())
	if !outcome.Complete || Encode(Path(outcome.Document, "coreLeads", "status")) != `"preview"` || strings.Contains(f.calls(), `"phase":"apply"`) {
		t.Fatal(Encode(outcome.Document))
	}
	if got := Encode(Path(outcome.Document, "coreLeads", "message")); got != `"Squad changed. Core leads not updated yet."` {
		t.Fatal(got)
	}
	declined := publishLeads(f.core, f.outcome(), ConsentAsk, asker{stdin: strings.NewReader("n\n"), stderr: &strings.Builder{}})
	if !declined.Complete || Encode(Path(declined.Document, "coreLeads")) != `{"status":"declined","message":"Squad changed. Core leads not updated; publication declined."}` {
		t.Fatal(Encode(declined.Document))
	}
}

func TestPublicationYesAppliesOnceAndReportsConflict(t *testing.T) {
	f := newPublishFixture(t)
	outcome := publishLeads(f.core, f.outcome(), ConsentGiven, noAnswer())
	if outcome.Complete || Encode(Path(outcome.Document, "coreLeads", "error", "code")) != `"ORCH_CONFLICT"` || strings.Count(f.calls(), `"phase":"apply"`) != 1 {
		t.Fatal(Encode(outcome.Document))
	}
	if message, _ := publicationMessage(Path(outcome.Document, "coreLeads")); message != "Squad changed. Core leads not updated: Core configuration changed; preview again." {
		t.Fatal(message)
	}
	failures := membershipFailures("lead", outcome.Document)
	if len(failures) != 1 || !strings.HasPrefix(failures[0][0], "Squad changed. Core leads not updated:") {
		t.Fatal(failures)
	}
}

func TestPublicationRefusesIncompleteInventoryAndMismatchedRevision(t *testing.T) {
	f := newPublishFixture(t)
	f.put("current", `{"configurationRevision":8,"leads":[]}`)
	outcome := publishLeads(f.core, f.outcome(), ConsentGiven, noAnswer())
	if outcome.Complete || Encode(Path(outcome.Document, "coreLeads", "error", "code")) != `"SQUAD_LEADS_PREVIEW_CHANGED"` || strings.Contains(f.calls(), `"phase":"apply"`) {
		t.Fatal(Encode(outcome.Document))
	}
	g := newPublishFixture(t)
	g.put("b", `{"members":[{"id":"x","name":"x","metadata":{"squad.b.role":7}}]}`)
	if outcome := publishLeads(g.core, g.outcome(), ConsentGiven, noAnswer()); outcome.Complete || Encode(Path(outcome.Document, "coreLeads", "error", "code")) != `"SQUAD_LEADS_PREVIEW_INVALID"` {
		t.Fatal(Encode(outcome.Document))
	}
	h := newPublishFixture(t)
	h.put("caller", `{"bound":true}`)
	if outcome := publishLeads(h.core, h.outcome(), ConsentGiven, noAnswer()); outcome.Complete || !strings.Contains(Encode(outcome.Document), "incomplete caller attribution") {
		t.Fatal(Encode(outcome.Document))
	}
}
