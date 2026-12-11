package ops

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// testdata/limits_native.json is tmt-ops 0.1.0-alpha.382's `limits` and
// `limits --json` over each cache file shown, with a private HOME and cache.
func TestLimitsMatchesNative(t *testing.T) {
	raw, err := os.ReadFile("testdata/limits_native.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases map[string]struct {
		Cache  json.RawMessage `json:"cache"`
		Exit   int             `json:"exit"`
		Stdout string          `json:"stdout"`
		Stderr string          `json:"stderr"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NO_COLOR", "1")
	for name, want := range cases {
		t.Run(name, func(t *testing.T) {
			cache := t.TempDir()
			t.Setenv("XDG_CACHE_HOME", cache)
			if string(want.Cache) != "null" {
				dir := filepath.Join(cache, "tmt-ops", "limits")
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "samples.json"), want.Cache, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			argv := []string{"limits"}
			if strings.HasSuffix(name, " --json") {
				argv = append(argv, "--json")
			}
			status, stdout, stderr := run(t, argv...)
			if status != want.Exit || stdout != want.Stdout || stderr != want.Stderr {
				t.Errorf("got %d %q %q\nwant %d %q %q", status, stdout, stderr, want.Exit, want.Stdout, want.Stderr)
			}
		})
	}
}
