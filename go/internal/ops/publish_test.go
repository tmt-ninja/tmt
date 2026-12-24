package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	leadOne      = "22222222-2222-4222-8222-222222222222"
	leadTwo      = "44444444-4444-4444-8444-444444444444"
	leadExternal = "55555555-5555-4555-8555-555555555555"
)

// leadFixture is a Core with two squads: one leads a and b, and two, a member
// of b, leads it too by the older role field. Core also admits external.
type leadFixture struct {
	root string
	core *Core
}

func newLeadFixture(t *testing.T) *leadFixture {
	root := t.TempDir()
	f := &leadFixture{root: root}
	f.put("rooms", `{"rooms":[{"id":"a","name":"squad-a"},{"id":"b","name":"squad-b"}]}`)
	f.put("a", `{"members":[{"id":"`+leadOne+`","name":"one","lifetime":"saved","metadata":{"squad.a.lead.marker":"true"}},{"id":"`+leadTwo+`","name":"two","lifetime":"saved","metadata":{}}]}`)
	f.put("b", `{"members":[{"id":"`+leadOne+`","name":"one","lifetime":"saved","metadata":{"squad.b.lead.marker":"true"}},{"id":"`+leadTwo+`","name":"two","lifetime":"saved","metadata":{"squad.b.role":"lead"}}]}`)
	f.put("caller", `{"bound":false}`)
	f.put("user", `{"error":{"code":"USER_NAME_UNAVAILABLE","message":"no name"}}`)
	f.leads(`{"identityId":"` + leadExternal + `","name":"external","retired":false},{"identityId":"` + leadOne + `","name":"one","retired":false}`)
	f.put("meta-"+leadOne, `{"metadata":{"squad.a.lead.marker":"true"}}`)
	f.put("meta-"+leadTwo, `{"metadata":{}}`)
	f.core = fakeTMT(t, `root=`+root+`
printf '%s\n' "$*" >> "$root/calls"
respond() {
  value=$(cat "$root/$1")
  printf '%s\n' "$value"
  case "$value" in *'"error"'*) return 1 ;; esac
}
case "$1:$2:$3" in
  whoami:*) respond caller; exit $? ;;
  room:list:*) respond rooms; exit $? ;;
  identity:show:*)
    case "$4$3" in *two*|*`+leadTwo+`*) id=`+leadTwo+` name=two ;; *) id=`+leadOne+` name=one ;; esac
    printf '{"identity":{"id":"%s","name":"%s","lifetime":"%s"}}\n' "$id" "$name" "$(cat "$root/lifetime" 2>/dev/null || echo saved)" ;;
  identity:create:*) printf '{}\n' ;;
  identity:meta:list) respond "meta-$5" ;;
  identity:meta:*|room:*) printf '{}\n' ;;
  api:*)
    input=$(cat)
    printf '%s\n' "$input" >> "$root/calls"
    case "$input" in
      *'"operation":"rooms.roster"'*)
        case "$input" in *'"room":"a"'*) respond a ;; *) respond b ;; esac ;;
      *'"operation":"storage.root"'*) printf '{"dataRoot":"%s/data"}\n' "$root" ;;
      *'"operation":"user.identity"'*) respond user ;;
      *'"operation":"orchestration.read"'*) respond current ;;
      *'"phase":"preview"'*)
        [ -e "$root/refuse" ] && { respond refuse; exit 1; }
        mutation=$(printf '%s' "$input" | sed 's/.*"mutation":\({[^}]*}\).*/\1/')
        printf '{"schemaVersion":1,"configurationRevision":7,"previewAtMs":9,"mutation":%s,"requiresConsent":true,"previewDigest":"digest"}\n' "$mutation" ;;
      *'"phase":"apply"'*)
        [ -e "$root/a-after" ] && cp "$root/a-after" "$root/a"
        [ -e "$root/saved" ] && cp "$root/saved" "$root/current"
        respond late ;;
      *) exit 2 ;;
    esac ;;
  *) exit 2 ;;
esac`)
	f.put("late", `{"error":{"code":"STORAGE_UNAVAILABLE","message":"Store busy."}}`)
	return f
}

func (f *leadFixture) put(file, value string) {
	os.WriteFile(filepath.Join(f.root, file), []byte(value), 0o600)
}

func (f *leadFixture) leads(rows string) {
	f.put("current", `{"configurationRevision":7,"leads":[`+rows+`]}`)
}

func (f *leadFixture) calls() string {
	data, _ := os.ReadFile(filepath.Join(f.root, "calls"))
	return string(data)
}

// untouched fails when anything but a question reached Core.
func (f *leadFixture) untouched(t *testing.T) {
	t.Helper()
	for _, write := range []string{"meta set", "meta rm", "room join", "room leave", `"phase":"apply"`} {
		if strings.Contains(f.calls(), write) {
			t.Fatalf("%q in %s", write, f.calls())
		}
	}
}

func (f *leadFixture) setLead(name string, consent Consent, answer string) (Outcome, *SquadError) {
	return SetLead(f.core, &Squad{Name: "a", RoomID: "a"}, &name, consent, asker{stdin: strings.NewReader(answer), stderr: &strings.Builder{}})
}

func noAnswer() asker { return asker{stdin: strings.NewReader(""), stderr: &strings.Builder{}} }

func leadFailure(t *testing.T, outcome Outcome, err *SquadError) (string, string) {
	t.Helper()
	if err != nil || outcome.Complete {
		t.Fatal(err, Encode(outcome.Document))
	}
	if text := membershipText("lead", outcome.Document, plain); strings.Contains(text, "✓") {
		t.Fatalf("claims success: %q", text)
	}
	failures := membershipFailures("lead", outcome.Document)
	if len(failures) != 1 {
		t.Fatal(failures)
	}
	return failures[0][0], failures[0][1]
}

const leadTwoCommand = "tmt ops squad lead two --squad a --yes"

func TestTheLeadChangeCarriesEverySquadsLeads(t *testing.T) {
	f := newLeadFixture(t)
	preview, err := previewLeads(f.core, leadChange{"a", []resolved{{leadTwo, "two"}}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.calls(), `"mutation":{"kind":"leads.set","identityIds":["`+leadOne+`","`+leadTwo+`"]}`) {
		t.Fatal(f.calls())
	}
	if text := preview.Text(); text != "Gets a lead's rights: two\nLoses a lead's rights: external" {
		t.Fatalf("%q", text)
	}
}

func TestAMemberCannotMakeItselfLead(t *testing.T) {
	f := newLeadFixture(t)
	f.put("caller", `{"bound":true,"id":"`+leadTwo+`","name":"two"}`)
	f.put("refuse", `{"error":{"code":"ORCH_NOT_PERMITTED","message":"refused"}}`)
	outcome, err := f.setLead("two", ConsentGiven, "")
	message, hint := leadFailure(t, outcome, err)
	if message != "Not changed: two cannot make itself the lead of a. Only a current lead (one) or the user can, in their own terminal" || hint != leadTwoCommand {
		t.Fatalf("%q %q", message, hint)
	}
	if Encode(Path(outcome.Document, "lead", "name")) != `"one"` || Encode(Path(outcome.Document, "coreLeads", "error", "code")) != `"ORCH_NOT_PERMITTED"` ||
		!strings.Contains(f.calls(), `"actorId":"`+leadTwo+`"`) {
		t.Fatal(Encode(outcome.Document), f.calls())
	}
	f.untouched(t)
}

func TestTheUsersOwnIdentityAsksAsTheUser(t *testing.T) {
	f := newLeadFixture(t)
	f.put("caller", `{"bound":true,"id":"`+leadTwo+`","name":"two"}`)
	f.put("user", `{"identityId":"`+leadTwo+`","name":"two"}`)
	if actor, err := leadActor(f.core); err != nil || actor != nil {
		t.Fatal(actor, err)
	}
	f.put("caller", `{"bound":true}`)
	if _, err := leadActor(f.core); err == nil {
		t.Fatal("an incomplete caller became the user")
	}
}

func TestNoConsentChangesNothing(t *testing.T) {
	f := newLeadFixture(t)
	outcome, err := f.setLead("two", ConsentUnavailable, "")
	if message, hint := leadFailure(t, outcome, err); !strings.HasPrefix(message, "Not changed: this needs a yes") || hint != leadTwoCommand {
		t.Fatalf("%q %q", message, hint)
	}
	outcome, err = f.setLead("two", ConsentAsk, "n\n")
	if message, _ := leadFailure(t, outcome, err); message != "Nothing was changed: you said no." {
		t.Fatal(message)
	}
	f.untouched(t)
}

func TestALateRefusalPutsTheSquadBack(t *testing.T) {
	f := newLeadFixture(t)
	outcome, err := f.setLead("two", ConsentGiven, "")
	message, hint := leadFailure(t, outcome, err)
	if message != "Not changed: Store busy. The squad was put back as it was. Try again" || hint != leadTwoCommand || Path(outcome.Document, "changed") != false {
		t.Fatalf("%q %q", message, hint)
	}
	calls := f.calls()
	apply := strings.Index(calls, `"phase":"apply"`)
	for _, undo := range []string{"meta set squad.a.lead.marker true --identity " + leadOne, "meta rm squad.a.lead.marker --identity " + leadTwo} {
		if strings.Index(calls, undo) < apply {
			t.Fatal(undo, calls)
		}
	}
}

func TestALateRefusalSaysThatTheAgentStaysSaved(t *testing.T) {
	f := newLeadFixture(t)
	f.put("lifetime", "temporary")
	outcome, err := f.setLead("two", ConsentGiven, "")
	message, _ := leadFailure(t, outcome, err)
	if message != "Not changed: Store busy. The squad was put back as it was; two stays saved. Try again" || !strings.Contains(f.calls(), "identity create two") {
		t.Fatalf("%q %s", message, f.calls())
	}
}

func TestAFailedRepairNamesTheDifference(t *testing.T) {
	f := newLeadFixture(t)
	f.put("a-after", `{"members":[{"id":"`+leadTwo+`","name":"two","lifetime":"saved","metadata":{"squad.a.lead.marker":"true"}}]}`)
	outcome, err := f.setLead("two", ConsentGiven, "")
	message, hint := leadFailure(t, outcome, err)
	if !strings.HasPrefix(message, "Only half changed: Store busy. The squad a now names two as lead, but the lead's rights did not change") ||
		hint != "tmt ops squad lead one --squad a --yes" || Path(outcome.Document, "changed") != true {
		t.Fatalf("%q %q", message, hint)
	}
}

func TestALostAnswerThatWasSavedCounts(t *testing.T) {
	f := newLeadFixture(t)
	f.put("saved", `{"configurationRevision":8,"leads":[{"identityId":"`+leadOne+`","name":"one","retired":false},{"identityId":"`+leadTwo+`","name":"two","retired":false}]}`)
	outcome, err := f.setLead("two", ConsentGiven, "")
	if err != nil || !outcome.Complete || Encode(outcome.Document.Get("replaced")) != `["one"]` {
		t.Fatal(err, Encode(outcome.Document))
	}
}

func TestAnIncompleteInventoryOrOtherRevisionWritesNothing(t *testing.T) {
	f := newLeadFixture(t)
	f.put("current", `{"configurationRevision":8,"leads":[]}`)
	outcome, err := f.setLead("two", ConsentGiven, "")
	if leadFailure(t, outcome, err); Encode(Path(outcome.Document, "coreLeads", "error", "code")) != `"SQUAD_LEADS_PREVIEW_CHANGED"` {
		t.Fatal(Encode(outcome.Document))
	}
	f.untouched(t)
	g := newLeadFixture(t)
	g.put("b", `{"members":[{"id":"x","name":"x","metadata":{"squad.b.role":7}}]}`)
	outcome, err = g.setLead("two", ConsentGiven, "")
	if leadFailure(t, outcome, err); Encode(Path(outcome.Document, "coreLeads", "error", "code")) != `"SQUAD_LEADS_PREVIEW_INVALID"` {
		t.Fatal(Encode(outcome.Document))
	}
	g.untouched(t)
}

// Another lead change holds the lock: this one writes nothing and says so.
func TestTwoLeadChangesNeverMix(t *testing.T) {
	f := newLeadFixture(t)
	held, err := lockLeads(f.core)
	if err != nil {
		t.Fatal(err)
	}
	outcome, err := f.setLead("two", ConsentGiven, "")
	if message, _ := leadFailure(t, outcome, err); message != "Not changed: someone else changed the leads at the same moment. Run the command again." {
		t.Fatal(message)
	}
	f.untouched(t)
	held.Close()
	// The lead changed between the answer and the lock.
	plan, err := planLeads(f.core, &Squad{Name: "a", RoomID: "a"}, []resolved{{leadTwo, "two"}}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	f.put("a", `{"members":[{"id":"`+leadOne+`","name":"one","lifetime":"saved","metadata":{}},{"id":"`+leadTwo+`","name":"two","lifetime":"saved","metadata":{}}]}`)
	if _, half, err := plan.apply(f.core); err == nil || half || err.Code != "SQUAD_LEADS_PREVIEW_CHANGED" {
		t.Fatal(half, err)
	}
	f.untouched(t)
}

func TestTwoNamedLeadsAreBothShown(t *testing.T) {
	yes := true
	members := []*Member{{ID: leadOne, Name: "one", LeadMarker: &yes, Fields: map[string]string{}}, {ID: leadTwo, Name: "two", LeadMarker: &yes, Fields: map[string]string{}}}
	document := preparedDocument(&Squad{Name: "a", RoomID: "a"}, LayoutCrew, presetStates(LayoutCrew), nil, members)
	f := newLeadFixture(t)
	leadRights(f.core, []*Object{document})
	if doubt := leadDoubt(document.Get("squad")); doubt != "one of 2 leads" {
		t.Fatalf("%q", doubt)
	}
	if text := Encode(document); !strings.Contains(text, `"The squad names 2 leads: one, two. A squad has one.`) || !strings.Contains(Encode(document.Get("sections")), leadTwo) {
		t.Fatal(text)
	}
}

func TestListingMarksALeadWithoutRights(t *testing.T) {
	f := newLeadFixture(t)
	document := func(id, name string) *Object {
		return Obj("squad", Obj("name", "a", "lead", Obj("id", id, "name", name)))
	}
	good, differs := document(leadOne, "one"), document(leadTwo, "two")
	leadRights(f.core, []*Object{good, differs})
	if Path(good, "squad", "leadRights") != nil || Encode(Path(differs, "squad", "leadRights", "command")) != `"`+leadTwoCommand+`"` {
		t.Fatal(Encode(good), Encode(differs))
	}
	f.untouched(t)
	f.put("current", `{"error":{"code":"OPERATION_UNSUPPORTED","message":"old"}}`)
	older := document(leadTwo, "two")
	if leadRights(f.core, []*Object{older}); Path(older, "squad", "leadRights") != nil {
		t.Fatal(Encode(older))
	}
}
