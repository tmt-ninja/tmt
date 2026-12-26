package cli

import (
	"context"
	"io"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// launchPresetEnvKeys is native runtime/launch_preset.rs ENV_KEYS: the only
// environment a launch preset records, by value.
var launchPresetEnvKeys = [...]string{"CLAUDE_AUTOCOMPACT_PCT_OVERRIDE", "CLAUDE_MINI_PCT"}

// agyPresetValueFlags is native drivers/agy.rs VALUE_FLAGS.
var agyPresetValueFlags = []string{"--add-dir", "--agent", "--conversation", "-r", "--effort", "--input-format",
	"--json-schema", "--log-file", "--mode", "--model", "-m", "--output-format", "--print-timeout", "--project", "--settings"}

// presetFlags is native launch_preset::flags: leading options only, up to
// "--" or the first positional word; an unknown option never consumes a value.
func presetFlags(args, modelFlags, effortFlags, valueFlags []string, codexConfig bool) (model, effort *string) {
	contains := func(list []string, word string) bool {
		for _, item := range list {
			if item == word {
				return true
			}
		}
		return false
	}
	for i := 0; i < len(args); i++ {
		word := args[i]
		if word == "--" || !strings.HasPrefix(word, "-") {
			break
		}
		flag, inline, hasInline := strings.Cut(word, "=")
		next := func() (string, bool) {
			if hasInline {
				return inline, true
			}
			if i+1 < len(args) {
				i++
				return args[i], true
			}
			return "", false
		}
		switch {
		case contains(modelFlags, flag) || contains(effortFlags, flag):
			if value, ok := next(); ok && validResumeSetting(value) {
				if contains(modelFlags, flag) {
					model = &value
				} else {
					effort = &value
				}
			}
		case codexConfig && (flag == "-c" || flag == "--config"):
			if value, ok := next(); ok {
				if setting, found := strings.CutPrefix(value, "model_reasoning_effort="); found {
					setting = strings.Trim(setting, `"`)
					if validResumeSetting(setting) {
						effort = &setting
					}
				}
			}
		case contains(valueFlags, flag):
			if !hasInline && i+1 < len(args) {
				i++
			}
		}
	}
	return model, effort
}

// presetLaunchSettings is native RuntimeRegistry::launch_settings: every
// first-party runtime driver's parser in registry order (Claude, Codex,
// Antigravity, Pi), the first model and effort found winning.
func presetLaunchSettings(args []string) (model, effort *string) {
	for _, parse := range []func() (*string, *string){
		func() (*string, *string) {
			return presetFlags(args, []string{"--model"}, []string{"--effort"}, nil, false)
		},
		func() (*string, *string) { return presetFlags(args, []string{"--model", "-m"}, nil, nil, true) },
		func() (*string, *string) {
			return presetFlags(args, []string{"--model", "-m"}, nil, agyPresetValueFlags, false)
		},
		func() (*string, *string) {
			return presetFlags(args, []string{"--model"}, []string{"--thinking"}, nil, false)
		},
	} {
		m, e := parse()
		if model == nil {
			model = m
		}
		if effort == nil {
			effort = e
		}
	}
	return model, effort
}

// presetEnv reads the allowlisted keys from the launcher's environment.
// Storage rejects the whole preset when a value is over 128 bytes or holds a
// control character, as native LaunchPreset::valid does.
func presetEnv(lookup func(string) (string, bool)) map[string]string {
	env := map[string]string{}
	for _, key := range launchPresetEnvKeys {
		if value, ok := lookup(key); ok {
			env[key] = value
		}
	}
	return env
}

// capturePreset is native LaunchPreset::capture of a fresh launch: the
// launcher as typed, its driver-parsed settings and allowlisted environment.
func capturePreset(launcher, profile string, args []string, binding core.BindingID, owner core.ProcessIncarnation,
	lookup func(string) (string, bool),
) *ports.LaunchPresetCapture {
	model, effort := presetLaunchSettings(args)
	return &ports.LaunchPresetCapture{Executable: launcher, Profile: profile, Model: model, Effort: effort, Env: presetEnv(lookup),
		Binding: binding, Owner: owner}
}

// reboundPreset is native switch_driver::rebound_preset: the replayed preset
// moved to this binding and owner, unassociated, with the switch's model, else
// the resumed session's reported model, else the preset's own; the switch's
// effort, else the preset's; and the launcher's allowlisted environment over
// the preset's.
func reboundPreset(preset core.ResumeLaunchPreset, binding core.BindingID, owner core.ProcessIncarnation,
	sessionModel, model, effort *string, lookup func(string) (string, bool),
) *ports.LaunchPresetCapture {
	rebound := &ports.LaunchPresetCapture{Executable: preset.Executable, Profile: preset.Profile, Model: preset.Model, Effort: preset.Effort,
		Env: map[string]string{}, Binding: binding, Owner: owner}
	if model != nil {
		rebound.Model = model
	} else if sessionModel != nil {
		rebound.Model = sessionModel
	}
	if effort != nil {
		rebound.Effort = effort
	}
	for key, value := range preset.Env {
		rebound.Env[key] = value
	}
	for key, value := range presetEnv(lookup) {
		rebound.Env[key] = value
	}
	return rebound
}

type launchSettings struct{ model, effort *string }

// recordLaunchPreset is native run.rs:747-813 once the child started: a
// switch of a remembered record rebinds its replayed preset, a launch that
// resumes nothing captures its own, and either is remembered; with no preset
// a fresh launch or a switch clears the older one. Failures only warn.
func (app application) recordLaunchPreset(ctx context.Context, store ports.Store, binding core.Binding,
	owner core.ProcessIncarnation, plan runPlan, stderr io.Writer,
) {
	var preset *ports.LaunchPresetCapture
	switch {
	case plan.rebound != nil:
		preset = plan.rebound(binding.ID, owner)
	case plan.resume == nil && plan.launcher != "" && !plan.fileSettings:
		preset = capturePreset(plan.launcher, plan.profile, withoutStartOptions(core.DriverName(plan.provider), plan.command.Args), binding.ID, owner, app.caller.lookup)
	}
	if plan.settings != nil && plan.provider == string(core.DriverCodex) {
		err := store.Write(ctx, func(tx ports.StoreTx) error {
			owns, err := ownsStart(tx, binding, &owner, uint64(wallClock{}.NowMs()))
			if err != nil {
				return err
			}
			if !owns {
				return errAgentReplaced
			}
			record, err := tx.Bindings().ReadStartOptions(binding.IdentityID, core.DriverCodex)
			if err != nil {
				return err
			}
			if record.Options == nil {
				return errAgentReplaced
			}
			if plan.settings.model != nil {
				record.Options.Next.Model = plan.settings.model
			}
			if plan.settings.effort != nil {
				record.Options.Next.Effort = plan.settings.effort
			}
			return saveTurnOptions(tx, binding.IdentityID, record)
		})
		if err != nil {
			_ = warn(stderr, flavor.Binary+": could not save the member settings for later starts.")
		}
		return
	}
	if plan.settings != nil {
		// A restart that changes the model or effort of the same session
		// changes what later resumes replay too.
		var changed bool
		err := store.Write(ctx, func(tx ports.StoreTx) error {
			var err error
			changed, err = tx.Bindings().ChangeLaunchPreset(binding.IdentityID, plan.settings.model, plan.settings.effort)
			return err
		})
		if err != nil {
			_ = warn(stderr, flavor.Binary+": could not remember the changed launch settings; this command keeps running.")
		}
		if err != nil || changed {
			return
		}
		preset = &ports.LaunchPresetCapture{Executable: plan.provider, Model: plan.settings.model, Effort: plan.settings.effort,
			Env: presetEnv(app.caller.lookup), Binding: binding.ID, Owner: owner}
	}
	clear := plan.resume == nil || plan.rebound != nil
	if preset == nil && !clear {
		return
	}
	var remembered bool
	err := store.Write(ctx, func(tx ports.StoreTx) error {
		var err error
		remembered, err = tx.Bindings().RecordLaunchPreset(binding.IdentityID, preset, clear)
		return err
	})
	switch {
	case err == nil:
	case remembered:
		_ = warn(stderr, flavor.Binary+": could not record the bounded launch preset; this command keeps running.")
	default:
		_ = warn(stderr, flavor.Binary+": could not clear the previous launch preset; this command keeps running.")
	}
}
