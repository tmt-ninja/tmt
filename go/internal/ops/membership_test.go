package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Ports of membership/tests.rs.
type memberFixture struct {
	root  string
	core  *Core
	squad *Squad
}

func newMemberFixture(t *testing.T, members ...*Object) *memberFixture {
	t.Helper()
	root := t.TempDir()
	list := make([]any, len(members))
	for i, member := range members {
		list[i] = member
		id, _ := Str(member.Get("id"))
		os.WriteFile(filepath.Join(root, id+"-metadata"), []byte(Encode(Obj("metadata", member.Get("metadata")))), 0o600)
	}
	os.WriteFile(filepath.Join(root, "roster"), []byte(Encode(Obj("members", list))), 0o600)
	script := `root=` + root + `
printf '%s\n' "$*" >> "$root/calls"
case "$1:$2:$3" in
  api:*)
    case "$(cat)" in
      *'"user.identity"'*)
        if [ -e "$root/user" ]; then cat "$root/user"; else
          printf '%s\n' '{"error":{"code":"USER_NAME_UNAVAILABLE","message":"no name"}}'; exit 1
        fi ;;
      *'"storage.root"'*) printf '{"dataRoot":"%s/data"}\n' "$root" ;;
      *'"orchestration.read"'*) printf '%s\n' '{"configurationRevision":1,"leads":[]}' ;;
      *'"phase":"preview"'*) printf '%s\n' '{"schemaVersion":1,"previewAtMs":9,"previewDigest":"d","requiresConsent":true,"configurationRevision":1,"mutation":{"kind":"leads.set","identityIds":['"$(cat "$root/leads")"']}}' ;;
      *'"phase":"apply"'*) printf '%s\n' '{"schemaVersion":1,"requiresConsent":false,"configurationRevision":2,"changed":true,"preview":{"schemaVersion":1,"previewAtMs":9,"previewDigest":"d","requiresConsent":true,"configurationRevision":1,"mutation":{"kind":"leads.set","identityIds":['"$(cat "$root/leads")"']}}}' ;;
      *) cat "$root/roster" ;;
    esac ;;
  whoami:*) printf '%s\n' '{"bound":false}' ;;
  room:list:*)
    if [ -e "$root/rooms" ]; then cat "$root/rooms"; else
      printf '%s\n' '{"rooms":[{"id":"room","name":"squad-p"}]}'
    fi ;;
  ls:*) printf '%s\n' '{"identities":[]}' ;;
  config:*) printf '{"paths":{"global":"%s"}}\n' "$root/config.toml" ;;
  room:show:*) cat "$root/room" ;;
  identity:show:*)
    lifetime=saved; [ -e "$root/$3-temporary" ] && lifetime=temporary
    printf '{"identity":{"id":"%s","name":"%s","lifetime":"%s"}}\n' "$3" "$3" "$lifetime" ;;
  identity:meta:list) cat "$root/$5-metadata" ;;
  identity:meta:set)
    if [ -e "$root/fail-$7" ]; then
      printf '%s\n' '{"error":{"code":"IDENTITY_METADATA_INVALID","message":"Injected metadata failure."}}'
      exit 1
    fi
    printf '%s' "$5" > "$root/$7-$4"
    printf '%s\n' '{}' ;;
  identity:meta:rm)
    rm -f "$root/$6-$4"
    printf '%s\n' '{}' ;;
  room:join:*|room:leave:*)
    if [ -e "$root/lost-reply" ]; then exit 1; fi
    printf '%s\n' '{}' ;;
  *) exit 2 ;;
esac`
	return &memberFixture{root: root, core: fakeTMT(t, script), squad: &Squad{Name: "p", RoomID: "room"}}
}

func (f *memberFixture) value(id, suffix string) (string, bool) {
	data, err := os.ReadFile(filepath.Join(f.root, id+"-squad.p."+suffix))
	return string(data), err == nil
}

func (f *memberFixture) calls() string {
	data, _ := os.ReadFile(filepath.Join(f.root, "calls"))
	return string(data)
}

func rosterMember(id string, metadata *Object) *Object {
	return Obj("id", id, "name", id, "lifetime", "saved", "metadata", metadata)
}

func TestLegacyLeadIsMaterializedBeforeRoleChanges(t *testing.T) {
	for _, pair := range []string{"role=reviews every merge", "role="} {
		f := newMemberFixture(t, rosterMember("sol", Obj("squad.p.role", "lead")))
		outcome, err := SetFields(f.core, f.squad, "sol", []string{pair})
		if err != nil || !outcome.Complete {
			t.Fatal(err)
		}
		if marker, _ := f.value("sol", "lead.marker"); marker != "true" {
			t.Fatal(marker)
		}
		calls := f.calls()
		if strings.HasSuffix(pair, "=") {
			if _, ok := f.value("sol", "role"); ok || strings.Index(calls, "squad.p.lead.marker true") > strings.Index(calls, "meta rm squad.p.role") {
				t.Fatal(calls)
			}
		} else if role, _ := f.value("sol", "role"); role != "reviews every merge" || strings.Index(calls, "squad.p.lead.marker true") > strings.Index(calls, "squad.p.role reviews") {
			t.Fatal(calls)
		}
	}
	for _, c := range [][3]string{{"ordinary-field", "reviewer", "task=reviewing"}, {"ordinary-role", "reviewer", "role=testing"}, {"same-lead", "lead", "role=lead"}} {
		f := newMemberFixture(t, rosterMember("sol", Obj("squad.p.role", c[1])))
		if outcome, err := SetFields(f.core, f.squad, "sol", []string{c[2]}); err != nil || !outcome.Complete {
			t.Fatal(c, err)
		}
		if _, ok := f.value("sol", "lead.marker"); ok {
			t.Fatal(c, "marker allocated")
		}
	}
	f := newMemberFixture(t, rosterMember("sol", Obj("squad.p.role", "reviewer")))
	SetFields(f.core, f.squad, "sol", []string{"role=lead"})
	if marker, _ := f.value("sol", "lead.marker"); marker != "false" {
		t.Fatal("frozen non-lead", marker)
	}
	g := newMemberFixture(t, rosterMember("sol", Obj("squad.p.role", "lead")), rosterMember("rin", Obj("squad.p.role", "lead")))
	os.WriteFile(filepath.Join(g.root, "fail-sol"), nil, 0o600)
	if _, err := SetFields(g.core, g.squad, "sol", []string{"role=reviewer"}); err == nil || err.Code != "IDENTITY_METADATA_INVALID" || strings.Contains(g.calls(), "meta set squad.p.role") {
		t.Fatal(err)
	}
}

func TestRetiredNoteRefusesBeforeCoreAndLegacyNoteClears(t *testing.T) {
	f := newMemberFixture(t, rosterMember("sol", Obj()))
	_, err := SetFields(f.core, f.squad, "sol", []string{"task=new work", "note=old summary"})
	what, hint := err.human()
	if err.Code != "SQUAD_NOTE_RETIRED" || what != "The per-member note is retired" || !strings.Contains(hint, "tmt notes path --identity <member>") || f.calls() != "" {
		t.Fatal(err)
	}
	g := newMemberFixture(t, rosterMember("sol", Obj("squad.p.note", "legacy")))
	stored := filepath.Join(g.root, "sol-squad.p.note")
	os.WriteFile(stored, []byte("legacy"), 0o600)
	outcome, err := SetFields(g.core, g.squad, "sol", []string{"note="})
	if err != nil || !outcome.Complete || Encode(outcome.Document.Get("applied")) != `["squad.p.note"]` {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(stored); statErr == nil {
		t.Fatal("note kept")
	}
}

func TestTheUserCannotJoinAndOthersStillDo(t *testing.T) {
	f := newMemberFixture(t, rosterMember("lead", Obj()), rosterMember("ben", Obj()), rosterMember("worker", Obj()))
	os.WriteFile(filepath.Join(f.root, "user"), []byte(`{"identityId":"ben","name":"ben","created":false}`), 0o600)
	os.WriteFile(filepath.Join(f.root, "roster"), []byte(Encode(Obj("members", []any{rosterMember("lead", Obj())}))), 0o600)
	outcome, err := AddMembers(f.core, f.squad, LayoutTeam, []string{"ben", "worker"})
	if err != nil || outcome.Complete {
		t.Fatal(err)
	}
	results := outcome.Document.Get("results").([]any)
	if Encode(Path(results[0], "error", "code")) != `"SQUAD_MEMBER_IS_USER"` || Encode(Path(results[1], "added")) != "true" || Encode(Path(results[1], "stateSet")) != `"working"` {
		t.Fatal(Encode(outcome.Document))
	}
	calls := f.calls()
	if !strings.Contains(calls, "room join room --identity worker") || strings.Contains(calls, "room join room --identity ben") {
		t.Fatal(calls)
	}
	failures := membershipFailures("add", outcome.Document)
	if len(failures) != 1 || failures[0][0] != "ben was not added. 'ben' is your own name, not an agent. To use this name for an agent, choose another for yourself: tmt ops squad me <name>" {
		t.Fatal(failures)
	}
	if text := membershipText("add", outcome.Document, plain); text != "✓ Added worker to squad p (state working)\n" {
		t.Fatalf("%q", text)
	}
}

func cappedMetadata(role string) *Object {
	metadata := Obj("squad.p.role", role)
	for i := 0; i < 63; i++ {
		metadata.Set("fixture"+string(rune('a'+i/26))+string(rune('a'+i%26)), "value")
	}
	return metadata
}

func TestSelectingAndClearingLeadsChangeOnlyMarkers(t *testing.T) {
	f := newMemberFixture(t, rosterMember("sol", Obj("squad.p.role", "lead")), rosterMember("rin", Obj("squad.p.role", "reviews every merge")))
	os.WriteFile(filepath.Join(f.root, "leads"), []byte(`"rin"`), 0o600)
	outcome, err := SetLead(f.core, f.squad, ptr("rin"), ConsentGiven, noAnswer())
	if err != nil || Encode(outcome.Document.Get("replaced")) != `["sol"]` {
		t.Fatal(err, Encode(outcome.Document))
	}
	rin, _ := f.value("rin", "lead.marker")
	sol, _ := f.value("sol", "lead.marker")
	if rin != "true" || sol != "false" || strings.Contains(f.calls(), "meta set squad.p.role") || strings.Contains(f.calls(), "meta rm squad.p.role") {
		t.Fatal(f.calls())
	}
	if text := membershipText("lead", outcome.Document, plain); text != "✓ rin leads squad p (replaces sol; sol remains a member)\nGets a lead's rights: rin\n" {
		t.Fatalf("%q", text)
	}
	g := newMemberFixture(t, rosterMember("sol", Obj("squad.p.role", "lead")), rosterMember("rin", Obj("squad.p.role", "reviewer", "squad.p.lead.marker", "true")), rosterMember("worker", Obj("squad.p.state", "blocked")))
	os.WriteFile(filepath.Join(g.root, "leads"), nil, 0o600)
	cleared, err := SetLead(g.core, g.squad, nil, ConsentGiven, noAnswer())
	if err != nil || cleared.Document.Get("lead") != nil || Encode(cleared.Document.Get("replaced")) != `["sol","rin"]` || strings.Contains(g.calls(), "room join") {
		t.Fatal(err, Encode(cleared.Document))
	}
	if text := membershipText("lead", cleared.Document, plain); text != "✓ Squad p has no lead; sol, rin remain members\nEveryone keeps the rights they have.\nNo squad has a lead after this. Only the user can choose the next one.\n" {
		t.Fatalf("%q", text)
	}
}

func TestLeadPreflightRefusesCappedMetadataBeforeWrites(t *testing.T) {
	f := newMemberFixture(t, rosterMember("sol", cappedMetadata("lead")), rosterMember("rin", Obj("squad.p.role", "reviewer")))
	if _, err := SetLead(f.core, f.squad, ptr("rin"), ConsentGiven, noAnswer()); err == nil || err.Message != "An identity may have at most 64 metadata entries." || strings.Contains(f.calls(), "meta set") || strings.Contains(f.calls(), "room join") {
		t.Fatal(err)
	}
	g := newMemberFixture(t, rosterMember("sol", Obj("squad.p.role", "lead")), rosterMember("rin", cappedMetadata("lead")))
	if _, err := SetLead(g.core, g.squad, nil, ConsentGiven, noAnswer()); err == nil || err.Code != "IDENTITY_METADATA_INVALID" || strings.Contains(g.calls(), "meta set") {
		t.Fatal(err)
	}
}
