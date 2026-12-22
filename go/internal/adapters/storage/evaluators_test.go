package storage

import (
	"errors"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func TestEvaluatorsKeepTheUsersCommandsAndDefault(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	store, err := Open(ctx, testRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	code := func(err error) string {
		if failure, ok := errors.AsType[*core.RequestFailure](err); ok {
			return failure.Code
		}
		return ""
	}
	if custom, chosen, err := store.ReadEvaluators(ctx); err != nil || len(custom) != 0 || chosen != nil {
		t.Fatalf("new store = %v %v %v", custom, chosen, err)
	}
	local := core.CustomEvaluator{Name: "local", Argv: []string{"/opt/judge", "a b", "", "閒"}}
	if err := store.AddEvaluator(ctx, local); err != nil {
		t.Fatal(err)
	}
	if got := code(store.AddEvaluator(ctx, core.CustomEvaluator{Name: "local", Argv: []string{"/other"}})); got != "EVALUATOR_EXISTS" {
		t.Errorf("second add = %q", got)
	}
	if got := code(store.AddEvaluator(ctx, core.CustomEvaluator{Name: "x", Argv: []string{"relative"}})); got != "EVALUATOR_INVALID" {
		t.Errorf("relative program = %q", got)
	}
	if got := code(store.SetDefaultEvaluator(ctx, core.EvaluatorChoice{Name: "gone"}, false)); got != "EVALUATOR_NOT_FOUND" {
		t.Errorf("unknown default = %q", got)
	}
	want := core.EvaluatorChoice{Name: "codex", Model: "m-1", Effort: "low"}
	if err := store.SetDefaultEvaluator(ctx, want, true); err != nil {
		t.Fatal(err)
	}
	custom, chosen, err := store.ReadEvaluators(ctx)
	if err != nil || len(custom) != 1 || custom[0].Name != "local" || !slices.Equal(custom[0].Argv, local.Argv) || chosen == nil || *chosen != want {
		t.Fatalf("stored = %+v %+v %v", custom, chosen, err)
	}
	if err := store.SetDefaultEvaluator(ctx, core.EvaluatorChoice{Name: "local"}, false); err != nil {
		t.Fatal(err)
	}
	if wasDefault, err := store.RemoveEvaluator(ctx, "local"); err != nil || !wasDefault {
		t.Fatalf("remove = %v %v", wasDefault, err)
	}
	if custom, chosen, err := store.ReadEvaluators(ctx); err != nil || len(custom) != 0 || chosen != nil {
		t.Fatalf("after remove = %v %v %v", custom, chosen, err)
	}
	if _, err := store.RemoveEvaluator(ctx, "local"); code(err) != "EVALUATOR_NOT_FOUND" {
		t.Errorf("second remove = %v", err)
	}
}
