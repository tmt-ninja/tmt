//go:build nativecompat

package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// TestProvidersShowReportsAbsentPathForAllThreeLookupPlaces verifies that
// `tmt providers show` (text and --json) reports the exact providers.toml path
// it would read when no file exists, for TMT_HOME, XDG_CONFIG_HOME, and the
// default ~/.config/tmt location, without creating anything or printing
// inherited environment variables.
func TestProvidersShowReportsAbsentPathForAllThreeLookupPlaces(t *testing.T) {
	scratch := t.TempDir()
	userHome := filepath.Join(scratch, "home")
	xdgDir := filepath.Join(scratch, "xdg")
	tmtHome := filepath.Join(scratch, "custom-tmt-home")

	cases := []struct {
		name     string
		tmtHome  string
		xdgHome  string
		wantPath string
		watchDir string
	}{
		{
			name:     "TMT_HOME",
			tmtHome:  tmtHome,
			xdgHome:  xdgDir,
			wantPath: filepath.Join(tmtHome, "providers.toml"),
			watchDir: tmtHome,
		},
		{
			name:     "XDG_CONFIG_HOME",
			tmtHome:  "",
			xdgHome:  xdgDir,
			wantPath: filepath.Join(xdgDir, "tmt", "providers.toml"),
			watchDir: xdgDir,
		},
		{
			name:     "default ~/.config/tmt",
			tmtHome:  "",
			xdgHome:  "",
			wantPath: filepath.Join(userHome, ".config", "tmt", "providers.toml"),
			watchDir: userHome,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", userHome)
			t.Setenv("TMT_HOME", tc.tmtHome)
			t.Setenv("XDG_CONFIG_HOME", tc.xdgHome)
			t.Setenv("TEST_INHERITED_SECRET", "must-not-appear")

			for _, args := range [][]string{{"providers", "show"}, {"providers", "show", "--json"}} {
				var stdout, stderr bytes.Buffer
				app := application{hookFlusherExecutable: filepath.Join(scratch, "unmanaged")}
				status := app.run(t.Context(), args, &stdout, &stderr)
				if status != 0 || stderr.Len() != 0 {
					t.Fatalf("%v: status=%d stderr=%q stdout=%q", args, status, stderr.String(), stdout.String())
				}
				if strings.Contains(stdout.String(), "must-not-appear") || strings.Contains(stderr.String(), "must-not-appear") {
					t.Fatalf("%v leaked inherited env var:\n%s", args, stdout.String())
				}
				if _, err := filepath.EvalSymlinks(tc.watchDir); !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("%v created %s (err=%v)", args, tc.watchDir, err)
				}
				if len(args) == 2 {
					wantHeader := "file: " + tc.wantPath + " (not found)\n"
					if !strings.HasPrefix(stdout.String(), wantHeader) {
						t.Fatalf("text output missing header %q:\n%s", wantHeader, stdout.String())
					}
				} else {
					var doc struct {
						Path      string `json:"path"`
						Providers []struct {
							Provider string         `json:"provider"`
							Command  map[string]any `json:"command"`
							Env      map[string]any `json:"env"`
						} `json:"providers"`
					}
					if err := json.Unmarshal(stdout.Bytes(), &doc); err != nil {
						t.Fatalf("json unmarshal: %v\n%s", err, stdout.String())
					}
					if doc.Path != tc.wantPath {
						t.Fatalf("json path = %q; want %q", doc.Path, tc.wantPath)
					}
					if len(doc.Providers) != 8 {
						t.Fatalf("json providers count = %d; want 8", len(doc.Providers))
					}
					for _, p := range doc.Providers {
						if p.Command["source"] != "detected" || len(p.Env) != 0 {
							t.Fatalf("provider %s = %+v; want detected with empty env", p.Provider, p)
						}
					}
				}
			}
		})
	}
}
