package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/profile"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/providerconfig"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

// profileUsage checks the options that select an isolated provider profile.
func profileUsage(inv invocation) string {
	if inv.has("dry-run") && !inv.has("isolated") && !inv.has("profile") {
		return "--dry-run needs --isolated or --profile <name>."
	}
	if inv.has("profile") && !core.ValidProviderProfileName(inv.options["profile"]) {
		return profile.ErrName.Error()
	}
	if inv.has("isolated") && runNamesNoSeat(inv) {
		return "--isolated uses this agent's name for its profile. Name the agent: " + flavor.Binary +
			" run --isolated <name> " + inv.operands[0] + ", or choose a profile with --profile <name>."
	}
	return ""
}

// runNamesNoSeat is the shorthand that launches under a generated name.
func runNamesNoSeat(inv invocation) bool {
	return nativeRunProvider(inv.operands[0]) && (len(inv.operands) == 1 || strings.HasPrefix(inv.operands[1], "-"))
}

// launchProfile is the profile a launch selects, "" for none.
func launchProfile(inv invocation) (string, *output.Failure) {
	if inv.has("profile") {
		return inv.options["profile"], nil
	}
	if !inv.has("isolated") {
		return "", nil
	}
	name, err := (core.HostTargets{}).ValidateName(inv.operands[0])
	if err != nil {
		return "", bindingRejected(err)
	}
	if !core.ValidProviderProfileName(name.CanonicalName()) {
		failure := bindingFailure("PROFILE_NAME_INVALID", "This agent's name cannot name a profile. "+profile.ErrName.Error(), 1)
		failure.Suggestion = "Choose the profile's name yourself with --profile <name> instead of --isolated."
		return "", failure
	}
	return name.CanonicalName(), nil
}

func profileProviderAdmitted(provider string) *output.Failure {
	if profile.Supported(provider) {
		return nil
	}
	return bindingFailure("PROFILE_UNSUPPORTED", profile.ErrUnsupported.Error()+" No agent was launched.", 1)
}

func profileFailure(err error) *output.Failure {
	code := "PROFILE_UNAVAILABLE"
	if errors.Is(err, profile.ErrUnsupported) || errors.Is(err, profile.ErrAgyRoot) {
		code = "PROFILE_UNSUPPORTED"
	}
	return bindingFailure(code, err.Error()+" No agent was launched.", 1)
}

// profileSignInRequired refuses a launch that would stop at a sign-in screen
// or spend from an account the person did not choose for it.
func profileSignInRequired(prepared profile.Profile) *output.Failure {
	if prepared.SignIn.Ready() {
		return nil
	}
	reason := "has no sign-in"
	switch prepared.SignIn.State {
	case profile.SignInOther:
		reason = "has no sign-in of its own, and " + prepared.Provider + " would use " + prepared.SignIn.Source + " instead, which may bill another account"
	case profile.SignInUnknown:
		reason = "has a sign-in that " + flavor.Binary + " could not confirm"
	}
	failure := bindingFailure("PROFILE_SIGN_IN_REQUIRED",
		"Profile '"+prepared.Name+"' for "+prepared.Provider+" "+reason+". No agent was launched.", 1)
	failure.Suggestion = "Sign in to this profile yourself: " + prepared.SignIn.Command
	return failure
}

// applyProfile drops a profile inherited from the calling agent, then
// prepares the named one, if any, and points the launch at it.
func applyProfile(ctx context.Context, root home.Root, plan runPlan, name string) (runPlan, *output.Failure) {
	plan.command.Env = profile.WithoutProfile(root, plan.command.Env)
	if name == "" {
		return plan, nil
	}
	if failure := profileProviderAdmitted(plan.provider); failure != nil {
		return runPlan{}, failure
	}
	if plan.claudeChannel || plan.codexChannel != nil {
		return runPlan{}, bindingFailure("CHANNEL_UNSUPPORTED", "An isolated profile does not support a message channel. No agent was launched.", 1)
	}
	if failure := checkProfileDirectory(plan.provider, plan.command.Dir); failure != nil {
		return runPlan{}, failure
	}
	prepared, err := profile.Prepare(ctx, root, name, plan.provider, plan.command.Path)
	if err != nil {
		return runPlan{}, profileFailure(err)
	}
	if failure := profileSignInRequired(prepared); failure != nil {
		return runPlan{}, failure
	}
	plan.command = prepared.Apply(plan.command)
	plan.profile, plan.profileReport = name, &providerProfileReport{prepared}
	return plan, nil
}

// announcePTYProfile prepares and reports the profile where the person can
// read it; the built-in member's own terminal is taken over by the agent.
func announcePTYProfile(ctx context.Context, root home.Root, inv invocation, stderr io.Writer) *output.Failure {
	name, failure := launchProfile(inv)
	if failure != nil || name == "" || len(inv.operands) < 2 && !nativeRunProvider(inv.operands[0]) {
		return failure
	}
	provider, executable, failure := profileCommand(inv)
	if failure != nil {
		return failure
	}
	if failure := checkProfileDirectory(provider, ""); failure != nil {
		return failure
	}
	prepared, err := profile.Prepare(ctx, root, name, provider, executable)
	if err != nil {
		return profileFailure(err)
	}
	if failure := profileSignInRequired(prepared); failure != nil {
		return failure
	}
	_ = providerProfileReport{prepared}.Human(stderr)
	return nil
}

func checkProfileDirectory(provider, dir string) *output.Failure {
	if dir == "" {
		dir = "."
	}
	dir, err := filepath.Abs(dir)
	if err == nil {
		err = profile.CheckDirectory(provider, dir)
	}
	if err != nil {
		return bindingFailure("PROFILE_DIRECTORY_UNSUITABLE", err.Error()+" No agent was launched.", 1)
	}
	return nil
}

// profileCommand reads the provider from the command line alone.
func profileCommand(inv invocation) (provider, executable string, failure *output.Failure) {
	command := inv.operands[0]
	if !runNamesNoSeat(inv) {
		if len(inv.operands) < 2 {
			return "", "", bindingFailure("USAGE_ERROR", "Name the agent to inspect, e.g. "+flavor.Binary+" run --isolated --dry-run "+
				core.CommandWord(command)+" claude.", 1)
		}
		command = inv.operands[1]
	}
	provider = filepath.Base(command)
	if failure := profileProviderAdmitted(provider); failure != nil {
		return "", "", failure
	}
	executable, err := exec.LookPath(command)
	if err != nil {
		return "", "", bindingFailure("RUN_LAUNCH_FAILED", "Could not find the requested executable. No agent was launched.", 1)
	}
	return provider, executable, nil
}

// profileDryRun reports what a launch would use. It creates no profile,
// opens no store and starts no agent.
func profileDryRun(ctx context.Context, root home.Root, inv invocation) output.Report {
	name, failure := launchProfile(inv)
	if failure != nil {
		return failure
	}
	provider, executable, failure := profileCommand(inv)
	if failure != nil {
		return failure
	}
	if failure := checkProfileDirectory(provider, ""); failure != nil {
		return failure
	}
	found, err := profile.Inspect(ctx, root, name, provider, executable)
	if err != nil {
		return profileFailure(err)
	}
	return providerProfileReport{found}
}

// resumeProbeEntries are the provider roots an exact resume will use.
func resumeProbeEntries(root home.Root, snapshot *core.ResumeSnapshot, providers providerconfig.Config,
	lookup func(string) (string, bool),
) []string {
	driver := string(snapshot.Selected.Driver)
	if name := snapshot.Profile(); name != "" {
		return profile.Environment(root, name, driver)
	}
	var entries []string
	for _, key := range []string{"CLAUDE_CONFIG_DIR", "CODEX_HOME", "ANTIGRAVITY_APP_DATA_DIR"} {
		if value, set := lookup(key); set && len(profile.WithoutProfile(root, []string{key + "=" + value})) == 0 {
			entries = append(entries, key+"=")
		}
	}
	return invoke.OverlayEnv(entries, providers.ChildEnvironment(driver))
}

type providerProfileReport struct{ profile.Profile }

func (r providerProfileReport) JSON() any                { return r.Profile }
func (providerProfileReport) HumanStream() output.Stream { return output.Stdout }
func (providerProfileReport) ExitStatus() int            { return 0 }

func (r providerProfileReport) Human(w io.Writer) error {
	list := func(names []string) string {
		if len(names) == 0 {
			return "none"
		}
		return strings.Join(names, ", ")
	}
	history := "has earlier conversations"
	if r.History.Empty {
		history = "empty"
	}
	state := ""
	if !r.Exists {
		state = " (not created yet)"
	}
	hooks := list(r.Hooks)
	if r.Provider == string(core.DriverCodex) {
		hooks += " (Codex runs them after you approve them once in /hooks)"
	}
	signIn := string(r.SignIn.State)
	if r.SignIn.State == profile.SignInShared {
		signIn += " with your normal sign-in"
	}
	if r.SignIn.Source != "" {
		signIn += ": " + r.SignIn.Source
	}
	if !r.SignIn.Ready() {
		signIn += "; to sign in, run: " + r.SignIn.Command
	}
	_, err := fmt.Fprintf(w, "Profile %s for %s%s\n  root     %s\n  skills   %s\n  hooks    %s\n  added    %s\n  history  %s: %s\n  sign-in  %s\n",
		r.Name, r.Provider, state, r.Root, list(r.Skills), hooks, list(r.Additions), r.History.Path, history, signIn)
	return err
}
