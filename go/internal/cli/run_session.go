package cli

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type sessionRunReport struct {
	Member  string `json:"member"`
	Host    string `json:"host"`
	Session string `json:"session"`
	Pane    string `json:"pane"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

func (r sessionRunReport) JSON() any                  { return r }
func (r sessionRunReport) HumanStream() output.Stream { return output.Stdout }
func (r sessionRunReport) ExitStatus() int {
	if r.Status == "started" {
		return 0
	}
	return 1
}
func (r sessionRunReport) Human(w io.Writer) error {
	_, err := fmt.Fprintln(w, r.Message)
	return err
}

// runInSession checks the request as the original caller. The command in
// the pane does its own normal admission and is the only binding writer.
func (app application) runInSession(ctx context.Context, root home.Root, inv invocation, stderr io.Writer) output.Report {
	if failure := requireIndependentHost(ctx, inv.operands[0]); failure != nil {
		return failure
	}
	if failure := requireLaunchSettings(root, inv); failure != nil {
		return failure
	}
	providers, failure := readLaunchProviders(root)
	if failure != nil {
		return failure
	}
	app.providers = providers
	resume := inv.has("resume")
	selected := inv
	if !resume {
		var autoNamed bool
		selected, autoNamed, failure = app.selectRunCommand(ctx, root, inv)
		if failure != nil {
			return failure
		}
		if autoNamed {
			inv = selected
		}
	}
	name := selected.operands[0]
	var snapshot *core.ResumeSnapshot
	failure = app.withLaunchStore(ctx, root, func(store ports.Store) *output.Failure {
		var refused *output.Failure
		snapshot, refused = readResumeSnapshot(ctx, store, identitySelection{explicit: &name}, !resume)
		if refused != nil || snapshot == nil {
			return refused
		}
		if blocked := preflightResume(ctx, (runtime.Observer{Process: process.Runner{}}).Observe, *snapshot); blocked != nil {
			if blocked.Reason == agentAlive {
				b := snapshot.PriorBinding
				blocked.Message = fmt.Sprintf("%s is already running in %s pane %s. To move it, run %s resume --move -- %s.", name, b.Server.Host, b.PaneID, flavor.Binary, core.CommandWord(name))
			}
			return blocked
		}
		return nil
	})
	if failure != nil {
		return failure
	}
	request := workspace.MemberLaunch{Name: name, Session: inv.options["session"]}
	if snapshot != nil {
		request.ID = snapshot.Identity.ID
	}
	if resume {
		if snapshot == nil || snapshot.Selected == nil {
			return bindingFailure("RESUME_UNAVAILABLE", name+" has no remembered session to resume.", 1)
		}
		for _, key := range []string{"model", "effort"} {
			if inv.has(key) && !validResumeSetting(inv.options[key]) {
				return bindingFailure("RESUME_SETTINGS_INVALID", "Model and effort must be bounded, non-option tokens.", 1)
			}
		}
		probe := providerProbeLookup(app.caller.lookup, resumeProbeEntries(root, snapshot, providers, app.caller.lookup))
		if failure := resumeSessionPresenceFailure(ctx, snapshot, false, probe); failure != nil {
			return failure
		}
		plan, failure := resolveResumePlan(root, snapshot, requestedChannelMode(inv))
		if failure != nil {
			return failure
		}
		failure = app.withLaunchStore(ctx, root, func(store ports.Store) *output.Failure {
			options, failure := app.checkResumeOptions(ctx, root, store, inv, snapshot, snapshot.Selected.Driver, false, stderr)
			if failure != nil {
				return failure
			}
			if _, failure = prepareExactResume(ctx, root, inv, snapshot, plan, io.Discard, providers, options); failure != nil {
				return failure
			}
			return app.confirmMoveFirst(ctx, root, store, inv, *snapshot, stderr)
		})
		if failure != nil {
			return failure
		}
	} else {
		if _, err := core.ValidateName(name); err != nil {
			return bindingRejected(err)
		}
		typed := len(inv.operands) > 1
		options, failure := app.checkRunOptions(ctx, root, selected, typed, false, stderr)
		if failure != nil {
			return failure
		}
		if options != nil && options.missing != "" {
			inv.options[acceptMissingOptions] = ""
		}
		if failure := applyRememberedOptions(&selected, options, typed); failure != nil {
			return failure
		}
		if _, failure := prepareRun(ctx, root, selected, runCallerHosts{}, providers); failure != nil {
			return failure
		}
	}
	executable, err := invoke.CoreExecutable()
	if err != nil {
		return bindingFailure("RUN_LAUNCH_FAILED", err.Error(), 1)
	}
	request.Directory, err = os.Getwd()
	if err != nil {
		return bindingFailure("RUN_LAUNCH_FAILED", err.Error(), 1)
	}
	host := inv.options["host"]
	target, server, failure := app.sessionHost(ctx, root, host, name)
	if failure != nil {
		return failure
	}
	request.Server = server
	if host == "tmux" {
		client, err := app.tmux()
		if err != nil {
			return bindingFailure("HOST_NOT_AVAILABLE", err.Error(), 3)
		}
		request.Confirm = client.ConfirmSessionLaunch
	}
	request.Argv = append([]string{executable}, memberLaunchArguments(inv, resume, name, host)...)
	pane, started, err := request.Open(ctx, root, target)
	if err != nil && pane == "" {
		return bindingFailure("RUN_LAUNCH_FAILED", fmt.Sprintf("Could not confirm opening a pane in %s. Check the session before retrying. %v", host, err), 1)
	}
	r := sessionRunReport{Member: name, Host: host, Session: request.Session, Pane: pane, Status: "started"}
	where := fmt.Sprintf("%s session %q (created if missing), pane %s", host, r.Session, pane)
	r.Message = name + " started in " + where + "."
	if !started {
		r.Status = "unconfirmed"
		r.Message = fmt.Sprintf("Could not confirm %s in %s. The pane stays open. Look there and run %s check -- %s before starting it again.", name, where, flavor.Binary, core.CommandWord(name))
		if err != nil {
			r.Message += " " + err.Error()
		}
	}
	return r
}

// Only ask the requested host. A missing server must not be started by the template.
func (app application) sessionHost(ctx context.Context, root home.Root, host, name string) (templateHost, core.ServerEvidence, *output.Failure) {
	target := templateHost{name: host, root: root}
	var server core.ServerEvidence
	lookup := app.caller.lookup
	if lookup == nil {
		lookup = invoke.LookupEnv
	}
	if host == "tmux" {
		client, err := app.tmux()
		if err == nil {
			target.socket = callerTmuxSocket(lookup)
			seen, err := client.Discover(ctx, target.socket, "")
			if err == nil && len(seen.Candidates) > 0 {
				target.launch = tmux.SessionLaunch(target.socket, name)
				return target, seen.Candidates[0].Server, nil
			}
		}
		return target, server, bindingFailure("HOST_NOT_AVAILABLE", "Cannot reach tmux. Open tmux first or use --host pty without --session.", 3)
	}
	report := listHostTemplates(ctx, root, lookup)
	if failure, failed := report.(*output.Failure); failed {
		return target, server, failure
	}
	for _, row := range report.(hostListReport).Hosts {
		if row.Host != host || row.Launch == nil {
			continue
		}
		target.launch = row.Launch.Argv
		observed, _, _, err := target.Observe(ctx)
		if err != nil {
			return target, server, bindingFailure("HOST_NOT_AVAILABLE", "Cannot reach "+host+". Open it first or use --host pty without --session.", 3)
		}
		return target, core.ServerEvidence{Host: host, PID: observed.PID, StartTime: observed.StartIdentity}, nil
	}
	return target, server, bindingFailure("HOST_NOT_AVAILABLE", "A person must approve this driver with "+flavor.Binary+" driver install "+host+".", 3)
}
