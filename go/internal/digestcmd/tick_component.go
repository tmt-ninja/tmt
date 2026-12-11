package digestcmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/digesthistory"
)

func (c coreClient) dataRoot(ctx context.Context) (string, *operationError) {
	data, failure := c.api(ctx, "storage.root", struct{}{})
	if failure != nil {
		return "", failure
	}
	var document struct {
		DataRoot string `json:"dataRoot"`
	}
	if json.Unmarshal(data, &document) != nil || !filepath.IsAbs(document.DataRoot) {
		return "", &operationError{"CORE_RESPONSE_INVALID", "Core reported no absolute data root"}
	}
	return document.DataRoot, nil
}

func runManagedDigestTick(ctx context.Context, client coreClient, token string, until uint64, stderr io.Writer) *operationError {
	if failure := client.verifyClock(ctx, token, os.Getppid()); failure != nil {
		return failure
	}
	now := time.Now().UnixMilli()
	if now < 0 {
		return &operationError{"DIGEST_CLOCK_INVALID", "Clock predates the Unix epoch"}
	}
	if uint64(now) >= until {
		return nil
	}
	dataRoot, failure := client.dataRoot(ctx)
	if failure != nil {
		return failure
	}
	tick, err := digest.AcquireComponentTick(dataRoot)
	switch {
	case errors.Is(err, digest.ErrTickDirectory):
		return &operationError{"DIGEST_HISTORY_INVALID", err.Error()}
	case errors.Is(err, digest.ErrTickLock):
		return &operationError{"DIGEST_TICK_LOCK", strings.TrimPrefix(err.Error(), digest.ErrTickLock.Error()+": ")}
	case err != nil:
		return &operationError{"DIGEST_SETTINGS_IO", process.NativeFileErrorText(err)}
	case tick == nil:
		return nil
	}
	defer tick.Close()
	start := time.Now()
	clock := minuteClock{
		now: func() tickMoment {
			now := time.Now()
			return tickMoment{wall: uint64(max(0, now.UnixMilli())), elapsed: uint64(max(0, now.Sub(start).Milliseconds()))}
		},
		wait: func(ctx context.Context, delay time.Duration) {
			timer := time.NewTimer(delay)
			defer timer.Stop()
			select {
			case <-ctx.Done():
			case <-timer.C:
			}
		},
	}
	entered := clock.now()
	minute := newTickMinute(entered, until)
	if !minute.active(clock.now()) {
		return nil
	}
	tick.Record(entered.wall)
	ctx, cancel := context.WithDeadline(ctx, start.Add(time.Duration(minute.elapsedEnd)*time.Millisecond+coreCallTimeout))
	defer cancel()
	path, failure := client.settingsPath(ctx)
	if failure != nil {
		return failure
	}
	port := &tickObserver{
		core: client, token: token, path: path, clock: clock, minute: minute,
		syncModes: map[string]receivingMode{}, offers: map[string]offeredBacklog{}, failed: map[string]bool{},
	}
	history, err := digesthistory.Open(ctx, dataRoot, true)
	if err == nil && history != nil {
		defer history.Close()
		err = history.Maintain(ctx, clock.now().wall)
		if err == nil {
			port.history = history
			port.decided = make(map[string]decisionKey)
		}
	}
	if err != nil {
		failure := historyFailure(err)
		port.errors = append(port.errors, fmt.Sprintf("%s (%s)", failure.Message, failure.Code))
	}
	outcome := runTickMinute(ctx, clock, minute, port)
	if port.receiving != nil && !*port.receiving {
		_, _ = fmt.Fprintln(stderr, "Update tmt to enable orchestration receiving. Existing Digest delivery continues.")
	}
	partial := port.finish()
	if outcome == nil {
		return partial
	}
	if partial != nil {
		outcome.Message += "; " + partial.Message
	}
	return outcome
}
