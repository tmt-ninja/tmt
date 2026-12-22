package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Native LaunchPreset::capture: only the two allowlisted keys are read from
// the launcher's environment, and RuntimeRegistry::launch_settings takes the
// first model and effort any first-party parser finds in leading options.
func TestCapturePresetReadsOnlyAllowlistedEnvLikeNative(t *testing.T) {
	env := map[string]string{"GITHUB_TOKEN": "secret", "ANTHROPIC_API_KEY": "secret", "CLAUDE_MINI_PCT": "40", "PATH": "/bin"}
	lookup := func(key string) (string, bool) { value, ok := env[key]; return value, ok }
	owner := core.ProcessIncarnation{PID: 7, StartIdentity: "start"}
	preset := capturePreset("claude", "reviewer", []string{"--model", "opus", "--effort", "high", "--", "--model", "late"}, "b", owner, lookup)
	if len(preset.Env) != 1 || preset.Env["CLAUDE_MINI_PCT"] != "40" || preset.Executable != "claude" ||
		preset.Model == nil || *preset.Model != "opus" || preset.Effort == nil || *preset.Effort != "high" ||
		preset.Binding != "b" || preset.Profile != "reviewer" || preset.Owner != owner {
		t.Fatalf("capture = %+v", preset)
	}
	for _, test := range []struct {
		args          []string
		model, effort string
	}{
		{[]string{"-m", "gpt", "-c", `model_reasoning_effort="low"`}, "gpt", "low"},
		{[]string{"--unknown", "--model", "m1"}, "m1", ""},
		{[]string{"prompt", "--model", "m1"}, "", ""},
		{[]string{"--model=bad value"}, "", ""},
		{[]string{"--thinking", "medium"}, "", "medium"},
		{[]string{"--add-dir", "--model", "-m", "m2"}, "m2", ""},
	} {
		model, effort := presetLaunchSettings(test.args)
		text := func(value *string) string {
			if value == nil {
				return ""
			}
			return *value
		}
		if text(model) != test.model || text(effort) != test.effort {
			t.Fatalf("%q = %q %q", test.args, text(model), text(effort))
		}
	}
}

type presetRecordStore struct {
	ports.Store
	repo *presetRecordRepo
}

func (s presetRecordStore) Write(_ context.Context, fn func(ports.StoreTx) error) error {
	return fn(presetRecordTx{repo: s.repo})
}

type presetRecordTx struct {
	ports.StoreTx
	repo *presetRecordRepo
}

func (tx presetRecordTx) Bindings() ports.BindingRepo { return tx.repo }

type presetRecordRepo struct {
	ports.BindingRepo
	calls []string
	err   error
}

func (r *presetRecordRepo) RecordLaunchPreset(_ core.IdentityID, preset *ports.LaunchPresetCapture, clear bool) (bool, error) {
	r.calls = append(r.calls, fmt.Sprintf("preset=%t clear=%t", preset != nil, clear))
	return preset != nil, r.err
}

// Native run.rs:747-813 after the spawn: a launch that resumes nothing
// captures, a switch of a record rebinds (only a switch sets rebound), an
// ordinary resume writes nothing, and a failed write only warns with native's
// diagnostic for the step that failed.
func TestRecordLaunchPresetFollowsNativeBranches(t *testing.T) {
	binding := core.Binding{ID: "b", IdentityID: "i"}
	owner := core.ProcessIncarnation{PID: 7, StartIdentity: "start"}
	app := application{caller: callerSelector{lookup: func(string) (string, bool) { return "", false }}}
	var rebounds int
	switchPlan := runPlan{resume: &core.ResumeExpectation{}, rebound: func(core.BindingID, core.ProcessIncarnation) *ports.LaunchPresetCapture {
		rebounds++
		return nil
	}}
	for _, test := range []struct {
		name     string
		plan     runPlan
		err      error
		calls    string
		stderr   string
		rebounds int
	}{
		{"fresh", runPlan{launcher: "claude"}, nil, "[preset=true clear=true]", "", 0},
		{"ordinary resume", runPlan{launcher: "claude", resume: &core.ResumeExpectation{}}, nil, "[]", "", 0},
		{"switch without replay", switchPlan, nil, "[preset=false clear=true]", "", 1},
		{"fresh write failure", runPlan{launcher: "claude"}, errors.New("busy"), "[preset=true clear=true]",
			"could not record the bounded launch preset; this command keeps running", 0},
		{"clear failure", switchPlan, errors.New("busy"), "[preset=false clear=true]",
			"could not clear the previous launch preset; this command keeps running", 1},
	} {
		rebounds = 0
		repo := &presetRecordRepo{err: test.err}
		var stderr strings.Builder
		app.recordLaunchPreset(t.Context(), presetRecordStore{repo: repo}, binding, owner, test.plan, &stderr)
		if fmt.Sprint(repo.calls) != test.calls || rebounds != test.rebounds ||
			(test.stderr == "") != (stderr.Len() == 0) || !strings.Contains(stderr.String(), test.stderr) {
			t.Fatalf("%s: calls %v, rebounds %d, stderr %q", test.name, repo.calls, rebounds, stderr.String())
		}
	}
}
