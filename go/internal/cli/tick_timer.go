package cli

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"io"
	"os"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tick"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func registerTickTimerGrammar() {
	timer := grammar.child("tick").child("timer")
	timer.child("install").options = []string{"yes"}
	timer.child("remove").options = []string{"yes"}
}

const timerConsentHint = "Review " + flavor.Binary + " tick timer preview, then explicitly approve install or remove with --yes or at an interactive terminal."

func (app application) runTickTimer(ctx context.Context, root home.Root, userHome string, inv invocation, stdout, stderr io.Writer) int {
	if len(inv.path) != 3 {
		command := flavor.Binary + " tick timer"
		return publish(stdout, stderr, talkUsage("error: '"+command+"' requires a subcommand but one was not provided\n"+
			"  [subcommands: preview, status, install, remove]\n\nUsage: "+command+" [OPTIONS] <COMMAND>\n"), inv.json)
	}
	fail := func(code, message string) int {
		return publish(stdout, stderr, bindingFailure(code, message, 1), inv.json)
	}
	inspect := func() int { return fail("TICK_TIMER_IO", "Could not inspect or present the user timer plan.") }
	executable, err := os.Executable()
	if err != nil {
		return inspect()
	}
	plan, err := tick.DiscoverTimer(root, executable, userHome, invoke.LookupEnv)
	if err != nil {
		return inspect()
	}
	action := inv.path[2]
	if action == "preview" {
		if err := writeTickTimer(stdout, inv.json, plan.Preview()); err != nil {
			return inspect()
		}
		return 0
	}
	if app.timerManager == nil {
		return inspect()
	}
	if action == "status" {
		status, err := plan.Status(ctx, app.timerManager)
		if err != nil || writeTickTimer(stdout, inv.json, status) != nil {
			return inspect()
		}
		return 0
	}
	if action == "remove" {
		plan, err = plan.ForRemoval()
		if err != nil {
			return inspect()
		}
	}
	if !inv.json && writeTickTimer(stdout, false, plan.Preview()) != nil {
		return inspect()
	}
	if !inv.has("yes") {
		diagnostic, _ := stderr.(*os.File)
		if clistyle.DetectInteraction(inv.json, app.stdin, nil, diagnostic).Prompt() != clistyle.Interactive {
			return fail("TICK_TIMER_CONSENT_REQUIRED", timerConsentHint)
		}
		question := "Install these user timer files and register the finite minute tick"
		if action == "remove" {
			question = "Stop the owned user timer and remove only its unchanged generated files"
		}
		yes, err := askOrchWriteConsent(app.stdin, stderr, question, "No timer changes made.")
		if err != nil {
			return inspect()
		}
		if !yes {
			return 0
		}
	}
	result, err := plan.Apply(ctx, action == "install", app.timerManager)
	if err != nil || writeTickTimer(stdout, inv.json, result) != nil {
		return fail("TICK_TIMER_UNCONFIRMED", "Timer changes were not confirmed. Inspect the owned files and user manager before retrying.")
	}
	return 0
}

func writeTickTimer(w io.Writer, compact bool, value any) error {
	var opts []json.Options
	if !compact {
		opts = append(opts, jsontext.WithIndent("  "))
	}
	data, err := json.Marshal(value, opts...)
	if err != nil {
		return err
	}
	_, err = w.Write(append(data, '\n'))
	return err
}

func runTimerManager(ctx context.Context, program string, args []string) error {
	if program == "systemctl" {
		var found bool
		program, found = invoke.FindExecutable(program, invoke.Getenv("PATH"))
		if !found {
			return errors.New("systemctl is unavailable")
		}
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		return errors.New("timer manager needs a deadline")
	}
	result, err := (process.Runner{}).Run(ctx, ports.ProcessSpec{
		Path: program, Args: args, Env: os.Environ(), Timeout: time.Until(deadline), MaxOut: 8192,
	})
	if err != nil {
		return err
	}
	if result.ExitCode != 0 || result.Truncated {
		return errors.New("timer manager did not confirm the operation")
	}
	return nil
}
