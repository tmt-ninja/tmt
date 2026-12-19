package tick

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest"
	"github.com/tmt-ninja/tmt/go/internal/adapters/digest/settings"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/digesthistory"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type TimerSend func(context.Context, *storage.Storage, storage.DigestTimer) (core.DispatchAcceptance, error)

func runTimers(ctx context.Context, root home.Root, store *storage.Storage, now uint64, runner ports.Process, within func() bool, verify func() error, send TimerSend) (err error) {
	timers, err := store.DigestTimers(ctx, now)
	if err != nil || len(timers) == 0 {
		return err
	}
	cfg, failure := settings.LoadForTick(filepath.Join(filepath.Dir(root.Config), "digest.toml"))
	if failure != nil {
		return errors.New(failure.Message)
	}
	if !cfg.Enabled {
		return nil
	}
	history, err := digesthistory.Open(ctx, root.Dir, true)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, history.Close()) }()
	minute := now - now%60000
	var dispatchErr error
	for _, timer := range timers {
		if ctx.Err() != nil || !within() {
			return context.DeadlineExceeded
		}
		if err := verify(); err != nil {
			return err
		}
		result := core.TimerResult{RuleID: timer.ID, TriggerID: strconv.FormatUint(minute, 10), Check: timer.Rule.Check.Kind}
		err = history.RunTimer(ctx, string(timer.Seat), string(timer.Team), minute, result, func() (core.TimerResult, error) {
			result.Reason = digest.CheckTimer(ctx, timer.Rule, runner, nil)
			if result.Reason != "" {
				return result, nil
			}
			if err := verify(); err != nil {
				result.Reason = "lease_lost"
				return result, err
			}
			if ctx.Err() != nil || !within() {
				result.Reason = "expired"
				return result, context.DeadlineExceeded
			}
			if send == nil {
				return result, errors.New("missing timer delivery")
			}
			acceptance, err := send(ctx, store, timer)
			if err != nil {
				result.Reason = "send_failed"
				// A stale seat or rule must not suppress unrelated occurrences.
				dispatchErr = errors.Join(dispatchErr, err)
				return result, nil
			}
			result.Sent = acceptance == core.DispatchQueued
			result.Reason = string(acceptance)
			return result, nil
		})
		if err != nil {
			return err
		}
	}
	return dispatchErr
}
