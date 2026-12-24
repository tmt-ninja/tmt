package ops

import (
	"time"
)

// The clock commands' loop (cron_clock.rs serve). Job and actor admission
// stays in the cron service; Core owns the clock and its durable run
// evidence. This file starts no goroutine: internal/ops/run owns the Core
// clock child's reader, the worker and signals, and hands them in.

// Clock runs the clock until it ends or is stopped; continuous is `cron run`,
// otherwise one `cron tick` pass.
type Clock func(core *Core, config *Config, continuous bool) (*Object, *SquadError)

// ClockFeed is one Core clock child read elsewhere. Take returns the latest
// report and, once, how the child ended; Stop joins its cleanup.
type ClockFeed interface {
	Take() (report *Object, ended bool, err *SquadError)
	Stop() *SquadError
}

// ClockLoop is everything one serve needs from its owner.
type ClockLoop struct {
	Foreground, Continuous bool
	// Cancelled reports a requested stop.
	Cancelled func() bool
	// Now is the wall clock in Unix milliseconds.
	Now func() int64
	// Wait sleeps one beat; false means stop now.
	Wait func() bool
	// Spawn starts the Core clock child.
	Spawn func(core *Core, continuous bool) (ClockFeed, *SquadError)
	// Zone is the local zone idle alerts read.
	Zone *time.Location
	// Ready, when set, holds a beat's Core work back while it reports
	// false: no clock child starts and the idle duty waits. A board keeps
	// it closed until its first fresh frame and while keys arrive.
	Ready func() bool
	// Allowed, when set, ends the clock child and the idle duty while it
	// reports false: Core's background clock has the work, or a person
	// stopped it.
	Allowed func() bool
}

// clockUpgraded is how Core's clock ends when a newer build changed the store:
// not a failure, but a request for a clock of the current build.
const clockUpgraded = "TICK_SCHEMA_CHANGED"

// ClockFailed is SQUAD_CRON_CLOCK_FAILED.
func ClockFailed(message string) *SquadError {
	return newError("SQUAD_CRON_CLOCK_FAILED", message)
}

// ClockCleanupUnconfirmed is SQUAD_CRON_CLOCK_CLEANUP_UNCONFIRMED.
func ClockCleanupUnconfirmed(message string) *SquadError {
	return newError("SQUAD_CRON_CLOCK_CLEANUP_UNCONFIRMED", message)
}

// ClockProjection is a Core tick report as the clock's last report, or the
// error the report carries.
func ClockProjection(value any) (*Object, *SquadError) {
	code, codeOK := Str(Path(value, "error", "code"))
	message, messageOK := Str(Path(value, "error", "message"))
	if codeOK && messageOK {
		return nil, newError(code, message)
	}
	accepted, acceptedOK := U64(Path(value, "jobs", "accepted"))
	_, completeOK := Path(value, "complete").(bool)
	failures, failuresOK := Path(value, "jobs", "failures").([]any)
	if Encode(Path(value, "schemaVersion")) != "1" || !completeOK || !acceptedOK || !failuresOK {
		return nil, ClockFailed("Core clock could not be confirmed: invalid tick report")
	}
	warnings := make([]any, 0, len(failures))
	for _, failure := range failures {
		code, ok := Str(Path(failure, "code"))
		if !ok {
			code = "SQUAD_CRON_CLOCK_FAILED"
		}
		message := "Job " + Encode(Path(failure, "jobId")) + " at slot " + Encode(Path(failure, "slotMs")) + " was not confirmed (operation " +
			Encode(Path(failure, "operationId")) + "). Inspect its retained evidence before another send."
		warnings = append(warnings, newError(code, message).document())
	}
	return Obj("action", "tick", "accepted", Num(accepted), "complete", Path(value, "complete"), "warnings", warnings), nil
}

// clockResult: a natural end and a requested stop share one disposition. A
// UI clock refusal is a warning, never a reason to lose the idle-alert duty;
// unconfirmed cleanup is never a success.
func clockResult(last *Object, err *SquadError, foreground bool) *SquadError {
	if err == nil {
		return nil
	}
	if foreground || err.Code == "SQUAD_CRON_CLOCK_CLEANUP_UNCONFIRMED" {
		return err
	}
	last.Set("complete", false)
	warnings, _ := last.Get("warnings").([]any)
	if len(warnings) < 32 {
		last.Set("warnings", append(warnings, err.document()))
	}
	return nil
}

// clockRestart: continuous UIs compete again at a minute boundary after
// joined cleanup; repeated failures back off to one attempt per five minutes.
type clockRestart struct {
	failures uint32
	afterMS  int64
}

func (r *clockRestart) ended(nowMS int64) {
	minutes := [4]int64{1, 2, 4, 5}[min(r.failures, 3)]
	if r.failures < ^uint32(0) {
		r.failures++
	}
	r.afterMS = (floorDiv(nowMS, 60_000) + minutes) * 60_000
}

func floorDiv(a, b int64) int64 {
	q := a / b
	if a%b != 0 && (a < 0) != (b < 0) {
		q--
	}
	return q
}

// ServeClock runs the clock loop: it keeps one Core clock child, restarts a
// continuous one after it ends, and runs the idle-alert duty each beat.
func ServeClock(core *Core, config *Config, loop ClockLoop) (*Object, *SquadError) {
	var feed ClockFeed
	restart := clockRestart{}
	// upgraded: a clock was replaced at once and the next has not reported.
	upgraded := false
	idle := NewIdleWatch()
	last := Obj("action", "tick", "accepted", Num(0), "warnings", []any{}, "complete", true)
	result := func() *SquadError {
		for !loop.Cancelled() {
			if loop.Allowed != nil && !loop.Allowed() {
				if feed != nil {
					cleaned := feed.Stop()
					feed = nil
					if err := clockResult(last, cleaned, loop.Foreground); err != nil {
						return err
					}
				}
				if !loop.Wait() {
					break
				}
				continue
			}
			now := loop.Now()
			ready := loop.Ready == nil || loop.Ready()
			if ready && feed == nil && now >= restart.afterMS {
				started, err := loop.Spawn(core, loop.Continuous)
				if err == nil {
					feed = started
				} else {
					if err := clockResult(last, err, loop.Foreground); err != nil {
						return err
					}
					if !loop.Continuous {
						break
					}
					restart.ended(now)
				}
			}
			if feed != nil {
				report, ended, endErr := feed.Take()
				if report != nil {
					last, restart.failures, upgraded = report, 0, false
				}
				if ended {
					cleaned := feed.Stop()
					feed = nil
					if cleaned == nil {
						cleaned = endErr
					}
					if !loop.Foreground && cleaned != nil && cleaned.Code == clockUpgraded && !upgraded {
						upgraded = true
						// The build that upgraded the store is the one that starts now.
						continue
					}
					if cleaned != nil && loop.Continuous && !loop.Foreground {
						// A crashed clock can leave a child behind. Core's lock
						// refuses a second clock, so a board may offer one again.
						cleaned = ClockFailed(cleaned.Message)
					}
					if err := clockResult(last, cleaned, loop.Foreground); err != nil {
						return err
					}
					if loop.Foreground || !loop.Continuous {
						break
					}
					// Slot receipts fence uncertain work from this lifetime.
					restart.ended(now)
				}
			}
			if ready && loop.Continuous {
				warnings := idle.Advance(core, config.Path(), now, loop.Zone, func() bool { return !loop.Cancelled() })
				if len(warnings) > 0 {
					existing, _ := last.Get("warnings").([]any)
					last.Set("complete", false)
					last.Set("warnings", append(existing, warningsDocument(warnings)...))
				}
			}
			if !loop.Wait() {
				break
			}
		}
		return nil
	}()
	if feed != nil {
		if err := clockResult(last, feed.Stop(), loop.Foreground); err != nil {
			return nil, err
		}
	}
	if result != nil {
		return nil, result
	}
	if loop.Continuous {
		last.Set("action", "run")
	} else {
		last.Set("action", "tick")
	}
	return last, nil
}
