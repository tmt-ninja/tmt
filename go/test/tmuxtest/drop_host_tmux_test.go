package tmuxtest

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

// dropHostPane reads only the socket field of TMUX (before the first comma)
// and drops TMUX and TMUX_PANE for any alias of a host directory, whether or
// not TMUX_TMPDIR is set, while a private test pane keeps both.
func TestDropHostTmuxHandlesAliasesAndCommaFields(t *testing.T) {
	physicalTmp, err := filepath.EvalSymlinks("/tmp")
	if err != nil {
		t.Fatal(err)
	}
	uidDir := "tmux-" + strconv.Itoa(os.Getuid())
	private := filepath.Join(t.TempDir(), "s")
	for _, tc := range []struct {
		name, tmux, tmpdir string
		dropped            bool
	}{
		{"host default via /tmp", filepath.Join("/tmp", uidDir, "default") + ",123,0", "", true},
		{"host default via physical tmp", filepath.Join(physicalTmp, uidDir, "default") + ",123,0", "", true},
		{"host with TMUX_TMPDIR set", filepath.Join("/tmp", uidDir, "default") + ",123,0", t.TempDir(), true},
		{"empty socket field", ",123,0", "", true},
		{"private pane", private + ",456,2", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			marker := filepath.Join(t.TempDir(), "marker")
			if err := invoke.InitTmuxGuard(marker, []string{filepath.Join("/tmp", uidDir)}); err != nil {
				t.Fatal(err)
			}
			t.Setenv("TMUX", tc.tmux)
			t.Setenv("TMUX_PANE", "%3")
			t.Setenv("TMUX_TMPDIR", tc.tmpdir)
			if err := dropHostPane(marker); err != nil {
				t.Fatal(err)
			}
			_, keptTmux := os.LookupEnv("TMUX")
			_, keptPane := os.LookupEnv("TMUX_PANE")
			if keptTmux == tc.dropped || keptPane == tc.dropped {
				t.Fatalf("TMUX kept=%v TMUX_PANE kept=%v; want dropped=%v", keptTmux, keptPane, tc.dropped)
			}
		})
	}
}

func TestDropHostPaneLeavesNoRexPane(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "marker")
	if err := invoke.InitTmuxGuard(marker, []string{"/tmp/tmux-" + strconv.Itoa(os.Getuid())}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("REX_SERVER", "unix:///unused")
	t.Setenv("REX_BLOCK", "block:unused")
	if err := dropHostPane(marker); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"REX_SERVER", "REX_BLOCK"} {
		if _, kept := os.LookupEnv(name); kept {
			t.Errorf("%s reached the tests", name)
		}
	}
}
