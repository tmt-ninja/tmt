package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestUpgradeAliasAndSelectionMatchNativeParser(t *testing.T) {
	for _, alias := range []string{"upgrade", "update"} {
		t.Run(alias, func(t *testing.T) {
			inv, failure := parse([]string{alias, "--channel", "alpha", "--to", "5.0.0-alpha.3", "--json", "--yes"})
			if failure != nil {
				t.Fatal(failure)
			}
			channel, exact, unpin, failure := upgradeIntent(inv)
			if failure != nil || !reflect.DeepEqual(inv.path, []string{"upgrade"}) || !inv.json ||
				!inv.has("yes") || channel != release.NativeAlpha || exact != "5.0.0-alpha.3" || unpin {
				t.Fatalf("parsed upgrade = %+v, %q %q %t (%v)", inv, channel, exact, unpin, failure)
			}
			inv, failure = parse([]string{alias, "--unpin"})
			if failure != nil {
				t.Fatal(failure)
			}
			channel, exact, unpin, failure = upgradeIntent(inv)
			if failure != nil || channel != "" || exact != "" || !unpin {
				t.Fatalf("parsed unpin = %q %q %t (%v)", channel, exact, unpin, failure)
			}
		})
	}
	for _, args := range [][]string{{"run", "--channel", "codex"}, {"resume", "--channel", "Saved"}} {
		inv, failure := parse(args)
		if failure != nil || !inv.has("channel") || !reflect.DeepEqual(inv.operands, args[2:]) {
			t.Fatalf("existing run channel flag changed: %+v (%v)", inv, failure)
		}
	}
}

func TestUpgradeUnmanagedAndInvalidArgumentsMatchMainWithoutReleaseRequests(t *testing.T) {
	oracle := os.Getenv("TMT_GO_PARITY_NATIVE")
	if oracle == "" {
		t.Skip("main Rust executable not configured")
	}
	for _, argv := range [][]string{
		{"upgrade", "--json"},
		{"update", "--channel", "beta", "--json"},
		{"upgrade", "--to", "5.0.0", "--unpin", "--json"},
		{"upgrade", "--channel", "pr01", "--json"},
		{"upgrade", "--channel", "pr2147483648", "--json"},
		{"upgrade", "--channel", "PR2", "--json"},
	} {
		t.Run(argv[0]+"/"+argv[1], func(t *testing.T) {
			root := t.TempDir()
			// Unmanaged and syntactically invalid invocations stop before release
			// discovery. A loopback-only proxy also fences any regression.
			env := []string{
				"HOME=" + root, "PATH=" + root + ":/usr/bin:/bin", "TMUX_TMPDIR=" + root,
				"TMT_HOME=" + filepath.Join(root, "native"), "XDG_CONFIG_HOME=" + filepath.Join(root, "config"),
				"XDG_DATA_HOME=" + filepath.Join(root, "data"), "XDG_CACHE_HOME=" + filepath.Join(root, "cache"),
				"XDG_STATE_HOME=" + filepath.Join(root, "state"),
				"HTTPS_PROXY=http://127.0.0.1:1", "HTTP_PROXY=http://127.0.0.1:1",
			}
			expected, err := (process.Runner{}).Run(t.Context(), ports.ProcessSpec{
				Path: oracle, Args: argv, Dir: root, Env: env, Timeout: 8 * time.Second, MaxOut: 128 << 10,
			})
			if err != nil || expected.ExitCode != 1 || len(expected.Stderr) != 0 {
				t.Fatalf("native upgrade response = %+v (%v)", expected, err)
			}
			var out, diagnostics bytes.Buffer
			app := application{hookFlusherExecutable: filepath.Join(root, "unmanaged")}
			status := app.run(t.Context(), argv, &out, &diagnostics)
			if status != 1 || diagnostics.Len() != 0 {
				t.Fatalf("Go exit %d, stderr %q, stdout %q", status, diagnostics.String(), out.String())
			}
			var got, want map[string]any
			if err := json.Unmarshal(out.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(expected.Stdout, &want); err != nil {
				t.Fatal(err)
			}
			if native, ok := want["error"].(map[string]any); ok {
				if message, ok := native["message"].(string); ok {
					native["message"] = strings.Replace(message, "\nUsage: tmt upgrade ", "\nUsage: "+flavor.Binary+" upgrade ", 1)
				}
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("Go JSON: %s\nmain JSON: %s", out.String(), expected.Stdout)
			}
		})
	}
}
