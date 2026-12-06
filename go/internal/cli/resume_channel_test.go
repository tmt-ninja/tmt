package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

func TestLaunchChannelRefusesBeforeCallerOrStorage(t *testing.T) {
	world := t.TempDir()
	t.Chdir(world)
	root := filepath.Join(world, "data")
	t.Setenv(home.EnvHome, root)
	for _, args := range [][]string{
		{"run", "--channel", "Agent", "claude"},
		{"run", "--resume", "--channel", "Agent"},
		{"resume", "--channel", "Agent"},
	} {
		t.Run(args[0]+"/"+args[1], func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			status := Main(args, &stdout, &stderr)
			if status != 1 || stdout.Len() != 0 || stderr.String() != "error: Message channels require experimental.channel=true\n" {
				t.Fatalf("%v status=%d stdout=%q stderr=%q", args, status, &stdout, &stderr)
			}
			if _, err := os.Lstat(root); !os.IsNotExist(err) {
				t.Fatalf("%v touched the data root: %v", args, err)
			}
		})
	}
}

// Native run_command/channel/tests.rs
// exact_resume_reuses_preference_unless_a_flag_overrides_it and run.rs
// remember_channel.
func TestResumeChannelModeMatchesNative(t *testing.T) {
	for _, tc := range []struct {
		remembered *bool
		want       channelMode
	}{{nil, channelDefault}, {new(true), channelRequired}, {new(false), channelDisabled}} {
		if got := resumeChannelMode(channelDefault, true, tc.remembered); got != tc.want {
			t.Fatalf("flagless resume with %v = %v", tc.remembered, got)
		}
		if got := resumeChannelMode(channelDefault, false, tc.remembered); got != channelDefault {
			t.Fatalf("fresh launch with %v = %v", tc.remembered, got)
		}
		for _, explicit := range []channelMode{channelRequired, channelDisabled} {
			if got := resumeChannelMode(explicit, true, tc.remembered); got != explicit {
				t.Fatalf("explicit %v with %v = %v", explicit, tc.remembered, got)
			}
		}
	}
	for _, tc := range []struct {
		requested channelMode
		resuming  bool
		want      bool
	}{{channelDefault, false, true}, {channelDefault, true, false}, {channelRequired, true, true}, {channelDisabled, true, true}} {
		if got := rememberResumeChannel(tc.requested, tc.resuming); got != tc.want {
			t.Fatalf("remember %v resuming %v = %v", tc.requested, tc.resuming, got)
		}
	}
	if requestedChannelMode(invocation{}) != channelDefault {
		t.Fatal("no flag is not the default request")
	}
}

// Native run.rs channel selection for an exact resume: require_enabled
// refuses an explicit --channel without experimental.channel, which otherwise
// leaves the resume plain; with it, an explicit flag wins and a flagless
// resume takes the choice remembered for the preferred driver.
func TestResumePlanChannelPolicyMatchesNative(t *testing.T) {
	world := t.TempDir()
	root := home.Root{Dir: world, Config: filepath.Join(world, "config.json")}
	t.Chdir(world)
	saved := true
	for _, driver := range []core.DriverName{core.DriverClaude, core.DriverCodex, "pi"} {
		snapshot := &core.ResumeSnapshot{PreferredDriver: &driver,
			Selected: &core.ResumeSession{Driver: driver, Channel: &saved}}
		if _, failure := resolveResumePlan(root, snapshot, false, channelRequired); failure == nil || failure.Code != "CHANNEL_DISABLED" ||
			failure.Message != "Message channels require experimental.channel=true." {
			t.Fatalf("%s explicit channel while disabled = %v", driver, failure)
		}
		for _, requested := range []channelMode{channelDefault, channelDisabled} {
			if plan, failure := resolveResumePlan(root, snapshot, false, requested); failure != nil || plan.Channel == nil || *plan.Channel {
				t.Fatalf("%s %v while disabled = %+v, %v", driver, requested, plan, failure)
			}
		}
	}
	if err := os.WriteFile(root.Config, []byte(`{"experimental":{"channel":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	other := core.DriverClaude
	for _, tc := range []struct {
		preferred core.DriverName
		saved     *bool
		requested channelMode
		want      bool
	}{
		{"pi", new(true), channelDefault, true},
		{"pi", new(false), channelDefault, false},
		{"pi", nil, channelDefault, false},
		{"pi", new(true), channelDisabled, false},
		{"pi", new(false), channelRequired, true},
		{other, new(true), channelDefault, false}, // remembered for another driver
	} {
		preferred := tc.preferred
		snapshot := &core.ResumeSnapshot{PreferredDriver: &preferred,
			Selected: &core.ResumeSession{Driver: "pi", Channel: tc.saved}}
		plan, failure := resolveResumePlan(root, snapshot, false, tc.requested)
		if failure != nil || plan.Channel == nil || *plan.Channel != tc.want {
			t.Fatalf("%+v = %+v, %v", tc, plan, failure)
		}
	}
}

// Native run.rs channel_preflight_failure and remember_channel: only an
// inherited required channel suggests --no-channel, and only an explicit flag
// records the choice.
func TestResumeChannelFailureAndChoiceMatchNative(t *testing.T) {
	flagless, explicit := invocation{}, invocation{options: map[string]string{"channel": ""}}
	if failure := resumeChannelFailure(flagless, "My Worker", bindingFailure("CHANNEL_UNAVAILABLE", "x", 1)); failure.Suggestion !=
		"This session was launched with a message channel; resume without it: "+flavor.Binary+" resume --no-channel -- 'My Worker'" {
		t.Fatalf("flagless suggestion = %q", failure.Suggestion)
	}
	if failure := resumeChannelFailure(explicit, "Worker", bindingFailure("CHANNEL_UNAVAILABLE", "x", 1)); failure.Suggestion != "" {
		t.Fatalf("explicit suggestion = %q", failure.Suggestion)
	}
	if resumeChannelChoice(flagless, true) != nil {
		t.Fatal("a flagless resume records its channel choice")
	}
	if got := resumeChannelChoice(explicit, true); got == nil || !*got {
		t.Fatalf("explicit choice = %v", got)
	}
	noChannel := invocation{options: map[string]string{"no-channel": ""}}
	if got := resumeChannelChoice(noChannel, false); got == nil || *got {
		t.Fatalf("explicit --no-channel choice = %v", got)
	}
}
