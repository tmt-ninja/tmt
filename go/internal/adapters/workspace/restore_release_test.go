package workspace

import (
	"context"
	"errors"
	"testing"
	"time"
)

// The five window-size release rows of native tmux/workspace_restore/tests.rs
// (:658, :696, :712, :741, :752), on the one function that owns the release.
// Native scripts tmux; here the release itself is the scripted step. The
// command sent is pinned in adapters/tmux: Go's release also requires the
// window's `window-size` to still be `manual`, a recorded divergence (PORTING
// CLI-34), where native sends the unset with no condition of its own.
func TestRestoreReleasesTheWindowSizeOverrideOnEveryExitPath(t *testing.T) {
	layout := errors.New("the server no longer matches")
	resize := errors.New("resize-window failed")
	unset := errors.New("set-option -wu failed")
	for _, test := range []struct {
		name     string
		built    error
		released error
		want     error
	}{
		// :658 the override is released once after a clean layout and selection.
		{name: "clean restore", want: nil},
		// :696 a failed step after the override still releases it and keeps its own error.
		{name: "failed layout", built: layout, want: layout},
		// :712 a release that fails does not hide the original failure.
		{name: "failed layout and failed release", built: layout, released: unset, want: layout},
		// :712 a restore that only fails to release reports that failure.
		{name: "failed release alone", released: unset, want: unset},
		// :741 a failing resize still releases the override it may have set.
		{name: "failed resize", built: resize, want: resize},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			got := releaseHeldWindowSize(t.Context(), test.built, func(context.Context) error {
				calls++
				return test.released
			})
			if calls != 1 {
				t.Fatalf("release ran %d times, want once", calls)
			}
			// Identity, not errors.Is: native returns the one error and never joins the two.
			if got != test.want {
				t.Fatalf("error = %v, want %v", got, test.want)
			}
		})
	}
}

// :752 the_release_runs_after_the_restore_deadline_has_passed, and native's
// `deadline.max(now + RELEASE_GRACE)`: a spent or cancelled restore still gets
// the grace, and a restore with more time left keeps its own later deadline.
func TestRestoreReleaseRunsAfterTheRestoreDeadlineHasPassed(t *testing.T) {
	observed := func(ctx context.Context) (time.Time, error) {
		var deadline time.Time
		var alive error
		_ = releaseHeldWindowSize(ctx, nil, func(cleanup context.Context) error {
			deadline, _ = cleanup.Deadline()
			alive = cleanup.Err()
			return nil
		})
		return deadline, alive
	}
	within := func(t *testing.T, deadline, low, high time.Time) {
		t.Helper()
		if deadline.Before(low) || deadline.After(high) {
			t.Fatalf("release deadline %v is outside [%v, %v]", deadline, low, high)
		}
	}

	spent, cancelSpent := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelSpent()
	before := time.Now()
	deadline, alive := observed(spent)
	if alive != nil {
		t.Fatalf("release context after a spent restore deadline: %v", alive)
	}
	within(t, deadline, before.Add(releaseGrace), time.Now().Add(releaseGrace))
	if spent.Err() == nil {
		t.Fatal("the restore's own deadline changed")
	}

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	before = time.Now()
	deadline, alive = observed(cancelled)
	if alive != nil {
		t.Fatalf("release context after a cancelled restore: %v", alive)
	}
	within(t, deadline, before.Add(releaseGrace), time.Now().Add(releaseGrace))

	later := time.Now().Add(time.Minute)
	roomy, cancelRoomy := context.WithDeadline(context.Background(), later)
	defer cancelRoomy()
	deadline, alive = observed(roomy)
	if alive != nil || !deadline.Equal(later) {
		t.Fatalf("release deadline = %v (%v), want the restore's own later deadline %v", deadline, alive, later)
	}
}

// Native cli workspace_restore_command.rs
// a_large_workspace_gets_more_time_but_never_more_than_two_minutes.
func TestRestoreGivesALargeWorkspaceMoreTimeButNeverMoreThanTwoMinutes(t *testing.T) {
	for panes, want := range map[int]time.Duration{
		0:      20 * time.Second,
		1:      20*time.Second + 500*time.Millisecond,
		65:     52*time.Second + 500*time.Millisecond,
		200:    2 * time.Minute,
		10_000: 2 * time.Minute,
	} {
		if got := layoutBudget(panes); got != want {
			t.Errorf("budget for %d panes = %v, want %v", panes, got, want)
		}
	}
}
