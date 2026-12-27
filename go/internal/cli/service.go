package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/api"
	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/interrupt"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tick"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

// ensureBudget bounds the store read that an automatic start adds to a hook or
// a command.
const ensureBudget = 300 * time.Millisecond

func (app application) serviceStarter(executable string) tick.Starter {
	return tick.Starter{Executable: executable, Environ: os.Environ(), Spawn: process.StartResident}
}

// sandboxed reports a provider sandbox. A clock that starts inside one would
// fail every write and every wake, so nothing starts one there.
func sandboxed() bool {
	_, marked := invoke.LookupEnv("CODEX_SANDBOX")
	return marked
}

// ensureClock starts the background clock when work needs one. Only installed
// binaries start it: a development build must not become the user's clock. It
// is advisory, so its caller never learns of a failure.
func (app application) ensureClock(ctx context.Context, root home.Root, store *storage.Storage) {
	now := tick.Now()
	if !app.processEntry || app.hookFlusherExecutable == "" || sandboxed() || !tick.MayStart(root, now) {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), ensureBudget)
	defer cancel()
	if store == nil {
		// Like a hook's own worker: an absent or older store is left alone.
		opened, err := storage.OpenHookFlusher(ctx, root)
		if err != nil {
			return
		}
		defer opened.Close()
		store = opened
	}
	need, err := tick.ReadServiceNeed(ctx, root, store)
	if err != nil {
		return
	}
	installed, err := install.InspectNativeInstallation(app.hookFlusherExecutable)
	if err != nil {
		return
	}
	_ = app.serviceStarter(installed.Launcher()).Ensure(root, need, now)
}

// watchClock keeps an eye on the clock while this long-lived process runs. stop
// waits for it.
func (app application) watchClock(ctx context.Context, root home.Root) (stop func()) {
	if !app.processEntry || app.hookFlusherExecutable == "" || sandboxed() {
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	var watch sync.WaitGroup
	watch.Go(func() {
		// The launcher's path outlives an upgrade; this program may not.
		if installed, err := install.InspectNativeInstallation(app.hookFlusherExecutable); err == nil {
			app.serviceStarter(installed.Launcher()).Watch(ctx, root, process.Runner{})
		}
	})
	return func() { cancel(); watch.Wait() }
}

func readService(ctx context.Context, root home.Root, store *storage.Storage) (tick.ServiceStatus, error) {
	need, err := tick.ReadServiceNeed(ctx, root, store)
	if err != nil {
		return tick.ServiceStatus{}, err
	}
	return tick.ObserveService(root, need, uint64(time.Now().UnixMilli()))
}

func (app application) startService(ctx context.Context, root home.Root, store *storage.Storage) (tick.ServiceStatus, error) {
	if sandboxed() {
		return tick.ServiceStatus{}, tick.ErrServiceSandboxed
	}
	executable := app.hookFlusherExecutable
	if installed, err := install.InspectNativeInstallation(executable); err == nil {
		executable = installed.Launcher()
	}
	if err := app.serviceStarter(executable).Request(ctx, root, uint64(time.Now().UnixMilli())); err != nil {
		return tick.ServiceStatus{}, err
	}
	return readService(ctx, root, store)
}

func stopService(ctx context.Context, root home.Root, store *storage.Storage) (tick.ServiceStatus, error) {
	if err := tick.StopService(root, uint64(time.Now().UnixMilli())); err != nil {
		return tick.ServiceStatus{}, err
	}
	return readService(ctx, root, store)
}

func (app application) serviceActions(root home.Root) api.ServiceActions {
	return api.ServiceActions{
		Read: func(ctx context.Context, store *storage.Storage) (tick.ServiceStatus, error) {
			return readService(ctx, root, store)
		},
		Start: func(ctx context.Context, store *storage.Storage) (tick.ServiceStatus, error) {
			return app.startService(ctx, root, store)
		},
		Stop: func(ctx context.Context, store *storage.Storage) (tick.ServiceStatus, error) {
			return stopService(ctx, root, store)
		},
		Ensure: func(ctx context.Context, store *storage.Storage) (tick.ServiceStatus, error) {
			app.ensureClock(ctx, root, store)
			return readService(ctx, root, store)
		},
	}
}

// personPath is the PATH of a person's own terminal, or empty. An agent's PATH
// must not decide which programs an approved check runs.
func (app application) personPath(ctx context.Context, stdout, stderr io.Writer) string {
	if !app.interactiveTerminal(stdout, stderr) || app.caller.callerKind(ctx, os.Getpid(), time.Second) != callerHuman {
		return ""
	}
	return invoke.Getenv("PATH")
}

func (app application) runService(ctx context.Context, root home.Root, inv invocation, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		code, message := "SERVICE_UNAVAILABLE", "The background clock's state could not be read or changed: "+err.Error()
		var hung *tick.HungError
		switch {
		case errors.As(err, &hung):
			code, message = tick.ServiceClockHung, hung.Error()
		case errors.Is(err, tick.ErrServiceSandboxed):
			code, message = "SERVICE_SANDBOXED", err.Error()
		case errors.Is(err, tick.ErrServiceRecord):
			code, message = "SERVICE_RECORD_DAMAGED", err.Error()
		}
		return publish(stdout, stderr, updateFailure(err, bindingFailure(code, message, 1)), inv.json)
	}
	store, err := storage.Open(ctx, root)
	if err != nil {
		return fail(err)
	}
	defer store.Close()
	var status tick.ServiceStatus
	switch inv.path[1] {
	case "start":
		if path := app.personPath(ctx, stdout, stderr); path != "" && !sandboxed() {
			if failed := tick.RecordClockPath(root, path); failed != nil {
				// The clock works without the record, so the start goes on.
				_, _ = fmt.Fprintf(stderr, "Your PATH was not recorded for the clock: %v. The clock starts without it; `%s service status` shows which PATH it has.\n", failed, flavor.Binary)
			}
		}
		status, err = app.startService(ctx, root, store)
	case "stop":
		status, err = stopService(ctx, root, store)
	default:
		status, err = readService(ctx, root, store)
	}
	if err != nil {
		return fail(err)
	}
	if err := (clockReport{value: status, title: "Background clock", fields: serviceFields(status)}).write(stdout, inv.json); err != nil {
		return publishTickFailure(stdout, stderr, inv.json, err)
	}
	if inv.path[1] == "start" && status.State != "running" && status.State != "starting" {
		return 1
	}
	return 0
}

func serviceFields(status tick.ServiceStatus) []clistyle.DetailField {
	at := func(ms uint64) string { return time.UnixMilli(int64(ms)).Format(time.DateTime) }
	state := map[string]string{
		"stopped_by_user": "stopped by a person",
		"unconfirmed":     "unconfirmed: a clock holds the lock but does not report",
		"starting":        "starting",
	}[status.State]
	if state == "" {
		state = status.State
	}
	if status.State == "stopped" && !status.Scheduled {
		state = "stopped: nothing is scheduled"
	}
	fields := []clistyle.DetailField{{Label: "state", Value: state}, {Label: "mode", Value: status.Mode},
		{Label: "scheduled", Value: strconv.FormatBool(status.Scheduled)}}
	if holder := status.Holder; holder != nil {
		fields = append(fields,
			clistyle.DetailField{Label: "started by", Value: map[string]string{"background": "TMT", "foreground": "an open program", "once": "one tmt tick"}[holder.Kind]},
			clistyle.DetailField{Label: "process", Value: strconv.FormatUint(uint64(holder.PID), 10)},
			clistyle.DetailField{Label: "build", Value: holder.Build},
			clistyle.DetailField{Label: "since", Value: at(holder.StartedAtMs)},
			clistyle.DetailField{Label: "last beat", Value: at(holder.HeartbeatAtMs)})
	}
	if status.Holder != nil && status.Holder.LeaseExpired {
		fields = append(fields, clistyle.DetailField{Label: "next step", Value: "`" + flavor.Binary + " service start` ends the hung clock and starts another"})
	}
	if status.EndedAtMs != nil {
		fields = append(fields, clistyle.DetailField{Label: "last ended", Value: at(*status.EndedAtMs)})
	}
	if status.StoppedAtMs != nil {
		fields = append(fields, clistyle.DetailField{Label: "stopped", Value: at(*status.StoppedAtMs)})
	}
	if fault := status.LastError; fault != nil {
		fields = append(fields, clistyle.DetailField{Label: "last error", Value: fault.Message + " (" + fault.Code + ", " + at(fault.AtMs) + ")"})
	}
	path := "the one of the terminal where a person last ran `" + flavor.Binary + " service start`"
	if !status.PathRecorded {
		path = "the standard folders only; run `" + flavor.Binary + " service start` in your own terminal to record yours"
		if status.PathError != "" {
			path += " (the record is unused: " + status.PathError + ")"
		}
	}
	fields = append(fields, clistyle.DetailField{Label: "PATH", Value: path})
	if status.Hint != "" {
		fields = append(fields, clistyle.DetailField{Label: "note", Value: status.Hint})
	}
	return fields
}

// runBackgroundClock is the hidden command that a start spawns.
func (app application) runBackgroundClock(ctx context.Context, root home.Root) int {
	executable, err := os.Executable()
	if err != nil {
		return 1
	}
	ctx, stop := interrupt.NotifyTermination(ctx)
	defer stop()
	if tick.RunBackground(ctx, root, app.clockOptions(root, executable)) != nil {
		return 1
	}
	return 0
}
