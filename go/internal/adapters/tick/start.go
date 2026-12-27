package tick

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/config"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

const (
	// BackgroundCommand is the hidden command of a background clock.
	BackgroundCommand = "__clock"
	// startReport is how long a requested start waits for the clock's report.
	// A hung clock ends first.
	startReport = 10 * time.Second
	// startTurn is how long it waits for a stopped clock to finish its work.
	startTurn = backgroundGrace + 5*time.Second
	// systemPath follows the installation's own folder when no person's PATH is
	// recorded.
	systemPath = "/usr/bin:/bin:/usr/sbin:/sbin"
	// packagePath follows it: package managers put tmux there.
	packagePath = ":/opt/homebrew/bin:/usr/local/bin"
)

// backgroundVariables is everything a background clock takes from its caller.
// The caller can be a hook inside a provider: its session, host and provider
// variables must not reach work that belongs to no session.
var backgroundVariables = []string{
	"HOME", "USER", "LOGNAME", "SHELL", "LANG", "LC_ALL", "LC_CTYPE", "TZ", "TMPDIR", "TMUX_TMPDIR",
	"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_RUNTIME_DIR",
	home.EnvHome, "TMT_HOME", home.EnvCompanionRoot,
}

// Starter starts a background clock.
type Starter struct {
	// Executable is the installation's launcher, so its folder also holds the
	// extensions that the clock runs.
	Executable string
	Environ    []string
	Spawn      func(path string, args, env []string) error
}

func (s Starter) environment(root home.Root, path string) []string {
	env := slices.DeleteFunc(home.ChildEnv(s.Environ, root), func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		return !slices.Contains(backgroundVariables, key)
	})
	if path == "" {
		path = systemPath
		if _, guarded := invoke.LookupEnv(invoke.TmuxGuardEnv); !guarded {
			path += packagePath // a test must not reach the programs of its host
		}
	}
	return append(env, "PATH="+filepath.Dir(s.Executable)+string(os.PathListSeparator)+path)
}

func (s Starter) spawn(root home.Root, now uint64) error {
	// A record that cannot be read leaves the system folders; status names it.
	path, _ := ReadClockPath(root)
	if s.Spawn(s.Executable, []string{BackgroundCommand}, s.environment(root, path)) != nil {
		return failService(root, ServiceFault{Code: "SERVICE_START_FAILED", Message: "The background clock could not be started.", AtMs: now})
	}
	return nil
}

// MayStart is the cheap part of an automatic start: it opens no store. False
// means that a clock runs, a person stopped it, one was just tried, a hang was
// just seen, or the mode is manual and no person started the clock.
func MayStart(root home.Root, at Moment) bool {
	now := at.WallMs
	record, err := ReadService(root)
	if err != nil || record.StoppedAtMs != nil || record.tooSoon(now) {
		return false
	}
	clock, err := Status(root, now)
	if err != nil || clock.State == "running" {
		return false
	}
	if clock.State == "unconfirmed" {
		hung := clock.hung(now)
		if hung == nil {
			return false
		}
		if since, seen := record.sighted(hung, at.AwakeMs); seen && since < hangConfirm {
			return false
		}
	}
	mode, err := config.ServiceMode(root)
	return err == nil && (mode == ServiceAuto || record.Kept)
}

// Ensure starts a clock when need asks for one and nothing forbids it. It does
// not wait for the clock.
func (s Starter) Ensure(root home.Root, need ServiceNeed, at Moment) error {
	begun, err := BeginAutomaticStart(root, need, at)
	if err != nil || !begun {
		return err
	}
	return s.spawn(root, at.WallMs)
}

// Request starts a clock because a person asked, and waits for its report.
func (s Starter) Request(ctx context.Context, root home.Root, now uint64) error {
	mode, err := config.ServiceMode(root)
	if err != nil {
		return err
	}
	began := time.Now()
	for {
		at := now + uint64(time.Since(began).Milliseconds())
		// A clock that hangs while it holds the lock of the record keeps every
		// start from claiming its place, so it ends before the claim.
		seen, _ := Status(root, at)
		begun, wait, err := BeginRequestedStart(root, mode, at)
		if hung := seen.hung(at); hung != nil && errors.Is(err, errServiceBusy) {
			var busy *BusyError
			if err := endHung(ctx, root, hung.Token); err != nil && !errors.As(err, &busy) {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if begun {
			if err := s.spawn(root, at); err != nil {
				return err
			}
			break
		}
		if !wait {
			return nil
		}
		if time.Since(began) >= startTurn {
			return errClockEnding
		}
		time.Sleep(50 * time.Millisecond)
	}
	for deadline := time.Now().Add(startReport); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		record, err := ReadService(root)
		if err != nil {
			return err
		}
		if record.Background != "" || record.LastError != nil || record.StoppedAtMs != nil {
			break
		}
	}
	return nil
}

var errClockEnding = errors.New("The stop was taken back, but no new clock was started yet, because the stopped one still finishes its last work. Run `" + flavor.Binary + " service start` again in a minute.")

// ErrServiceSandboxed refuses a start from a provider's sandbox.
var ErrServiceSandboxed = errors.New("The background clock was not started, because this command runs in a provider's sandbox, where the clock could not work. Run `" + flavor.Binary + " service start` in your own terminal.")

// DutyIdleScan is the one extension duty: Ops looks for idle members.
const DutyIdleScan = "idle-scan"

// SetServiceDuty records whether an extension needs the clock for a duty.
func SetServiceDuty(root home.Root, name string, active bool) error {
	if name != DutyIdleScan {
		return ErrInvalid
	}
	_, err := ChangeService(root, func(r *ServiceRecord) bool {
		if slices.Contains(r.Duties, name) == active {
			return false
		}
		if active {
			r.AtRest = false
			r.Duties = append(r.Duties, name)
		} else {
			r.Duties = slices.DeleteFunc(r.Duties, func(duty string) bool { return duty == name })
		}
		return true
	})
	return err
}

// ReplaceOlder hands a running background lease to the upgraded launcher.
// Neither a foreground clock nor a person's stop is an invitation to start.
// The token fences both the request to drain and the subsequent start.
func (s Starter) ReplaceOlder(root home.Root, build string) error {
	status, err := Status(root, Now().WallMs)
	old := status.Holder
	if err != nil || old == nil || old.Build == build || status.State != "running" {
		return err
	}
	record, err := ChangeService(root, func(r *ServiceRecord) bool {
		if r.StoppedAtMs != nil || r.Background != old.Token || r.EndToken == old.Token {
			return false
		}
		r.EndToken = old.Token
		return true
	})
	if err != nil || record.Background != old.Token || record.StoppedAtMs != nil {
		return err
	}
	if s.Executable == "" || s.Spawn == nil {
		return errors.New("the installed launcher is unavailable")
	}
	// Wait for the lease to be released before admitting a new clock.
	for until := time.Now().Add(startTurn); time.Now().Before(until); time.Sleep(50 * time.Millisecond) {
		now := Now().WallMs
		current, err := Status(root, now)
		if err != nil {
			return err
		}
		if current.Holder != nil && current.Holder.Token != old.Token {
			return nil
		}
		if current.State != "stopped" && current.State != "stale" {
			continue
		}
		begun, err := beginStart(root, current, now, ChangeService, func(r *ServiceRecord, _ *Holder) (bool, bool) {
			if r.LastError != nil && r.LastError.Code == componentUnconfirmed && r.tooSoon(now) {
				return false, false
			}
			if r.StoppedAtMs != nil || r.Background != old.Token || r.EndToken != old.Token {
				return false, false
			}
			return true, true
		})
		if err != nil || !begun {
			return err
		}
		if err := s.spawn(root, now); err != nil {
			return err
		}
		return waitForReplacement(root, build)
	}
	return errors.New("the old clock has not released its lease")
}

func waitForReplacement(root home.Root, build string) error {
	for until := time.Now().Add(5 * time.Second); time.Now().Before(until); time.Sleep(25 * time.Millisecond) {
		r, err := ReadService(root)
		if err != nil || r.StoppedAtMs != nil {
			return err
		}
		if r.LastError != nil {
			return errors.New(r.LastError.Message)
		}
		if r.Background != "" {
			status, err := Status(root, Now().WallMs)
			if err != nil {
				return err
			}
			if status.State == "running" && status.Holder != nil && status.Holder.Token == r.Background && status.Holder.Build == build {
				return nil
			}
		}
	}
	return errors.New("the new clock has not confirmed its start")
}
