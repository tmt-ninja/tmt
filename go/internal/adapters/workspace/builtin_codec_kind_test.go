package workspace

import (
	"strings"
	"testing"
)

// Native adapters/src/workspace/tests.rs:593
// built_in_codec_round_trips_and_neither_codec_admits_the_other_kind: a
// built-in snapshot is not a tmux one and the reverse, and a built-in
// document naming another host, another version or members that are not a
// list is not read.
func TestWorkspaceBuiltinAndTmuxCodecsRefuseEachOthersDocuments(t *testing.T) {
	builtin, err := EncodeBuiltin(BuiltinSnapshot{CapturedAtMs: 5, Members: []BuiltinMember{
		{Identity: SnapshotIdentity{ID: "a", Name: "a", Lifetime: "saved", Binding: "binding-a"}},
		{Identity: SnapshotIdentity{ID: "b", Name: "b", Lifetime: "saved", Binding: "binding-b"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeBuiltin(builtin); err != nil {
		t.Fatalf("the built-in document itself: %v: %s", err, builtin)
	}
	if _, err := DecodeSnapshot(builtin); err == nil {
		t.Errorf("the tmux codec read a built-in document: %s", builtin)
	}
	tmux := snapshotFixture(t, "/tmp/example/socket", 1, 1)
	if _, err := DecodeBuiltin(tmux); err == nil {
		t.Errorf("the built-in codec read a tmux document: %s", tmux)
	}
	text := string(builtin)
	for name, broken := range map[string]string{
		"another host":    strings.Replace(text, `"pty"`, `"tmux"`, 1),
		"another version": strings.Replace(text, `"version":1`, `"version":2`, 1),
		"members no list": strings.Replace(strings.Replace(text, `"members":[`, `"members":{`, 1), `]}`, `}}`, 1),
	} {
		if broken == text {
			t.Fatalf("%s: the mutation did not touch the document: %s", name, text)
		}
		if _, err := DecodeBuiltin([]byte(broken)); err == nil {
			t.Errorf("%s was read: %s", name, broken)
		}
	}
}
