package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// The board in an agent's bound pane names that agent, which stays an ordinary
// member; a person with no recorded user is told how to record one.
func TestJobActorIsVerifiedNeverAssumed(t *testing.T) {
	root, store := bindingCommandWorld(t)
	const id = "33333333-3333-4333-8333-333333333333"
	if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		return tx.Identities().Insert(core.Identity{ID: id, Name: "Ben", CanonicalName: "ben", Lifetime: core.LifetimeSaved}, 1000)
	}); err != nil {
		t.Fatal(err)
	}
	app := application{caller: callerSelector{lookup: callerKindLookup(nil), ancestry: callerKindPS(callerShellChain, nil, nil)}}
	if actor, failure := app.jobActor(t.Context(), root, store, nil); actor != nil || failure == nil ||
		failure.Code != "ORCH_SENDER_UNKNOWN" || !strings.Contains(failure.Message, "identity meta set user true") {
		t.Fatalf("person without a recorded user = %+v, %+v", actor, failure)
	}
	named := "Ben"
	if actor, failure := app.jobActor(t.Context(), root, store, &named); failure != nil || actor.ID != id || actor.RecordedUser {
		t.Fatalf("named identity = %+v, %+v", actor, failure)
	}
	if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		value := "true"
		_, err := tx.Identities().ApplyMetadata(id, []core.MetadataChange{{
			Key: "user", Expect: core.MetadataExpectation{Mode: core.MetadataAbsent}, Value: &value,
		}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv(flavor.EnvHome, root.Dir)
	var out bytes.Buffer
	if status := systemApplication().run(t.Context(), []string{"config", "set", "user.name", "Ben", "--global"}, &out, &out); status != 0 {
		t.Fatal(out.String())
	}
	if actor, failure := app.jobActor(t.Context(), root, store, &named); failure != nil || !actor.RecordedUser {
		t.Fatalf("recorded user = %+v, %+v", actor, failure)
	}
	app.caller.lookup = callerKindLookup(map[string]string{"TMT_AGENT": "codex"})
	if actor, failure := app.jobActor(t.Context(), root, store, nil); actor != nil || failure != nil {
		t.Fatalf("an unbound agent = %+v, %+v", actor, failure)
	}
}
