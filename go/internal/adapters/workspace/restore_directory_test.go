package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// settleDirectory is native settle_cwd (#7162): any early mismatch, including
// the empty path a pane still in tmux's fork reports, is re-read every 10 ms;
// only a mismatch that outlasts the settle bound refuses, with the last path.
func TestSettleDirectoryRereadsAnyMismatchUntilTheSettleBound(t *testing.T) {
	saved, server, other := t.TempDir(), t.TempDir(), t.TempDir()
	native := func(actual, want string) string {
		return "A restored pane opened in " + actual + " instead of " + want + ", so look before you use it. " +
			"Check that the directory is reachable and is not a link that moved"
	}
	for _, row := range []struct {
		name     string
		reads    []string
		settle   time.Duration
		want     string // "" passes
		minReads int
		maxReads int
	}{
		{"an empty path, then the saved path", []string{"", "", saved}, 5 * time.Second, "", 3, 3},
		{"the server cwd, then the saved path", []string{server, saved}, 5 * time.Second, "", 2, 2},
		{"another path, then the saved path", []string{other, other, saved}, 5 * time.Second, "", 3, 3},
		{"the saved path at once", []string{saved}, 5 * time.Second, "", 1, 1},
		{"a never-settling pane refuses with its last path", []string{"", other}, 60 * time.Millisecond,
			native(other, saved), 2, 1 << 30},
		// A stalled runner may read a never-settling pane only once.
		{"a passed bound refuses after one read", []string{other}, -time.Second, native(other, saved), 1, 1},
	} {
		t.Run(row.name, func(t *testing.T) {
			reads := 0
			read := func() (string, error) {
				value := row.reads[min(reads, len(row.reads)-1)]
				reads++
				return value, nil
			}
			err := settleDirectory(context.Background(), saved, time.Now().Add(row.settle), read)
			if row.want == "" && err != nil || row.want != "" && (err == nil || err.Error() != row.want) {
				t.Fatalf("err = %v, want %q", err, row.want)
			}
			if reads < row.minReads || reads > row.maxReads {
				t.Fatalf("reads = %d, want %d..%d", reads, row.minReads, row.maxReads)
			}
		})
	}
	// A read error, such as the restore deadline, is returned as is.
	failure := errors.New("restore deadline")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	reads := 0
	err := settleDirectory(ctx, saved, time.Now().Add(5*time.Second), func() (string, error) {
		if reads++; reads > 1 {
			return "", failure
		}
		return "", nil
	})
	if !errors.Is(err, failure) || reads != 2 {
		t.Fatalf("deadline read = %v after %d reads", err, reads)
	}
}

func TestRestoreSessionFailureNamesEachReasonOnceAndTheNextStep(t *testing.T) {
	native, alternate := "$4", "work-restored"
	late := errors.New("window \"a\": tmux did not answer new-window within 10 seconds")
	for _, test := range []struct {
		name           string
		id, restoredAs *string
		failed         []error
		want           string
	}{
		{"nothing opened", nil, nil, []error{late}, `Session "work": window "a": tmux did not answer new-window within 10 seconds. Run the restore again to open it`},
		{"part opened", &native, nil, []error{late, errors.New("it stopped."), late},
			`Session "work": window "a": tmux did not answer new-window within 10 seconds; it stopped. The rest of session work ($4) is open. Run the restore again; it completes the same session`},
		{"beside another name", &native, &alternate, []error{errors.New("it stopped")},
			`Session "work": it stopped. The rest of session work-restored ($4) is open. Run the restore again; it completes the same session`},
	} {
		t.Run(test.name, func(t *testing.T) {
			row := RestoreSessionResult{Name: "work", Native: test.id, RestoredAs: test.restoredAs}
			if got := restoreSessionFailure(row, test.failed); got != test.want {
				t.Fatalf("message = %q, want %q", got, test.want)
			}
		})
	}
}

// Native tmux/workspace_restore/tests.rs
// a_missing_directory_falls_back_to_the_nearest_existing_parent: a recorded
// directory that exists is kept without a report, and one that is gone opens
// in its nearest existing parent and is reported once with what was wanted.
func TestRestoreDirectoryFallsBackToTheNearestExistingParent(t *testing.T) {
	existing := filepath.Join(t.TempDir(), "here")
	if err := os.Mkdir(existing, 0o700); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(existing, "gone", "deeper")
	if got := restoreDirectory(gone); got != existing {
		t.Fatalf("nearest directory = %q, want %q", got, existing)
	}
	restore := &restoreApplication{}
	if got := restore.chooseDirectory(SnapshotPane{ID: "%1", Cwd: existing}); got != existing {
		t.Fatalf("existing directory = %q, want %q", got, existing)
	}
	if got := restore.chooseDirectory(SnapshotPane{ID: "%2", Cwd: gone}); got != existing {
		t.Fatalf("missing directory = %q, want %q", got, existing)
	}
	want := []RestoreFallback{{Pane: "%2", Wanted: gone, Used: existing}}
	if !reflect.DeepEqual(restore.result.Fallbacks, want) {
		t.Fatalf("fallbacks = %+v, want %+v", restore.result.Fallbacks, want)
	}
	if got := restoreDirectory("/no/such/place"); got != "/" {
		t.Fatalf("directory with no existing parent = %q, want /", got)
	}
}

// Native nearest_directory (tmux/workspace_restore.rs:1245-1257) for records a
// live tmux never writes but a hand-edited or old file may hold: an empty or
// relative directory has no existing absolute parent, so HOME is next, then `/`.
func TestRestoreDirectoryWithoutAnExistingParentUsesHomeThenRoot(t *testing.T) {
	home, work := t.TempDir(), t.TempDir()
	t.Chdir(work)
	if err := os.Mkdir("here", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("file", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ name, home, recorded, want string }{
		{"empty", home, "", home},
		{"relative with no existing parent", home, "gone/deeper", home},
		{"single relative name", home, "gone", home},
		{"relative under an existing directory", home, "here/gone/deeper", "here"},
		{"existing relative directory", home, "here", "here"},
		{"empty with a missing HOME", filepath.Join(home, "absent"), "", "/"},
		{"relative with an empty HOME", "", "gone/deeper", "/"},
		{"relative with HOME naming a file", filepath.Join(work, "file"), "gone", "/"},
		{"the root", home, "/", "/"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("HOME", test.home)
			if got := restoreDirectory(test.recorded); got != test.want {
				t.Fatalf("restoreDirectory(%q) = %q, want %q", test.recorded, got, test.want)
			}
		})
	}
	t.Run("relative with HOME unset", func(t *testing.T) {
		t.Setenv("HOME", home)
		if err := os.Unsetenv("HOME"); err != nil {
			t.Fatal(err)
		}
		if got := restoreDirectory("gone"); got != "/" {
			t.Fatalf("restoreDirectory without HOME = %q, want /", got)
		}
	})
	for path, want := range map[string]string{"/a/b": "/a", "/a": "/", "/a/..": "/a", "a/b": "a", "/a//b/": "/a"} {
		if got, ok := parentPath(path); !ok || got != want {
			t.Errorf("parentPath(%q) = %q, %t, want %q", path, got, ok, want)
		}
	}
	for _, path := range []string{"", "/", "//"} {
		if got, ok := parentPath(path); ok {
			t.Errorf("parentPath(%q) = %q, want none", path, got)
		}
	}
	if got, ok := parentPath("a"); !ok || got != "" {
		t.Errorf("parentPath(a) = %q, %t, want the empty parent", got, ok)
	}
}

// Native tmux/workspace_restore/tests.rs:853
// a_directory_reached_through_a_link_is_the_same_directory: a pane that
// reports the saved directory through a link is where it was saved; a
// different real directory is not.
func TestRestoreDirectoryReachedThroughALinkIsTheSameDirectory(t *testing.T) {
	root := t.TempDir()
	real, link := filepath.Join(root, "real"), filepath.Join(root, "link")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if !sameDirectory(link, real) || !sameDirectory(real, link) {
		t.Fatalf("%s and %s are one directory", link, real)
	}
	if sameDirectory(root, real) {
		t.Fatalf("%s is not %s", root, real)
	}
}
