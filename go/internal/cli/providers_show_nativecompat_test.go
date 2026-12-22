//go:build nativecompat

package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/providerconfig"
)

// TestProvidersShowReportsMissingPathForAllLookupPlaces checks that `tmt
// providers show` (human and --json) reports the exact providers.toml path it
// would read across all three native lookup locations when neither the file
// nor its parent directory exists, and creates nothing.
func TestProvidersShowReportsMissingPathForAllLookupPlaces(t *testing.T) {
	scratch := t.TempDir()
	userHome := filepath.Join(scratch, "user")
	xdgHome := filepath.Join(scratch, "xdg")
	explicitHome := filepath.Join(scratch, "explicit")

	cases := []struct {
		name     string
		tmtHome  string
		xdgHome  string
		wantRoot string
	}{
		{
			name:     "TMT_HOME",
			tmtHome:  explicitHome,
			xdgHome:  xdgHome,
			wantRoot: explicitHome,
		},
		{
			name:     "XDG_CONFIG_HOME",
			tmtHome:  "",
			xdgHome:  xdgHome,
			wantRoot: filepath.Join(xdgHome, "tmt"),
		},
		{
			name:     "default",
			tmtHome:  "",
			xdgHome:  "",
			wantRoot: filepath.Join(userHome, ".config", "tmt"),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", userHome)
			t.Setenv("TMT_HOME", tc.tmtHome)
			t.Setenv("XDG_CONFIG_HOME", tc.xdgHome)

			wantPath := filepath.Join(tc.wantRoot, providerconfig.FileName)

			var humanOut, humanErr bytes.Buffer
			app := application{hookFlusherExecutable: filepath.Join(scratch, "unmanaged")}
			if status := app.run(t.Context(), []string{"providers", "show"}, &humanOut, &humanErr); status != 0 || humanErr.Len() != 0 {
				t.Fatalf("human status=%d stderr=%q stdout=%q", status, humanErr.String(), humanOut.String())
			}
			wantHeader := "path: " + wantPath + " (not found)\n"
			if !strings.HasPrefix(humanOut.String(), wantHeader) {
				t.Fatalf("human output missing header %q:\n%s", wantHeader, humanOut.String())
			}

			var jsonOut, jsonErr bytes.Buffer
			if status := app.run(t.Context(), []string{"providers", "show", "--json"}, &jsonOut, &jsonErr); status != 0 || jsonErr.Len() != 0 {
				t.Fatalf("json status=%d stderr=%q stdout=%q", status, jsonErr.String(), jsonOut.String())
			}
			var decoded struct {
				Path      string                    `json:"path"`
				Providers []providerconfig.Defaults `json:"providers"`
			}
			if err := json.Unmarshal(jsonOut.Bytes(), &decoded); err != nil {
				t.Fatalf("json decode: %v (%s)", err, jsonOut.String())
			}
			if decoded.Path != wantPath {
				t.Fatalf("json path = %q; want %q", decoded.Path, wantPath)
			}
			if len(decoded.Providers) != 8 {
				t.Fatalf("json providers count = %d; want 8", len(decoded.Providers))
			}
			for _, p := range decoded.Providers {
				if p.Command.Source != providerconfig.Detected || len(p.Env) != 0 {
					t.Fatalf("unexpected override for absent file: %+v", p)
				}
			}

			if _, err := os.Lstat(tc.wantRoot); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("providers show created or touched %s: %v", tc.wantRoot, err)
			}
		})
	}
}
