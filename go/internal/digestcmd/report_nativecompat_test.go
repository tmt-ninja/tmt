//go:build nativecompat && digestparity

package digestcmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
	"time"
)

func TestDigestUsageExecutableMatchesNative(t *testing.T) {
	var previous struct {
		Document map[string]any
		CSV      [3]executableResult
	}
	for arm, binary := range []string{os.Getenv("TMT_GO_PARITY_DIGEST_NATIVE"), os.Getenv("TMT_GO_PARITY_DIGEST_GO")} {
		if !filepath.IsAbs(binary) {
			t.Fatal("Digest parity requires both verified absolute executable paths")
		}
		root := usageExecutableFixture(t)
		env := []string{"HOME=" + root, "TMT_HOME=" + filepath.Join(root, "native"), "TMT_GO_HOME=" + filepath.Join(root, "go"),
			"TMT_EXECUTABLE=" + filepath.Join(root, "core"), "TMT_DIGEST_PRICING_URL=off", "NO_COLOR=1", "LC_ALL=C"}
		fixtureBefore := usageFixtureBytes(t, root)
		before := time.Now().UnixMilli()
		got := runDigestExecutable(t, root, env, binary, "usage", "report", "--json")
		if got.code != 0 || got.stderr != "" {
			t.Fatalf("arm %d usage report = %+v", arm, got)
		}
		var document map[string]any
		if err := json.Unmarshal([]byte(got.stdout), &document); err != nil {
			t.Fatal(err)
		}
		stamp, ok := document["observedAtMs"].(float64)
		if !ok || int64(stamp) < before || int64(stamp) > time.Now().UnixMilli() {
			t.Fatalf("arm %d usage report clock = %v", arm, document["observedAtMs"])
		}
		delete(document, "observedAtMs")
		var tables [3]executableResult
		for i, mode := range []string{"usage", "credits", "exchange"} {
			tables[i] = runDigestExecutable(t, root, env, binary, "usage", "report", "--csv", mode)
			if tables[i].code != 0 || tables[i].stderr != "" {
				t.Fatalf("arm %d, %s report = %+v", arm, mode, tables[i])
			}
		}
		if after := usageFixtureBytes(t, root); !reflect.DeepEqual(fixtureBefore, after) {
			t.Fatalf("arm %d usage report changed the fixture", arm)
		}
		if arm == 0 {
			previous.Document, previous.CSV = document, tables
			continue
		}
		assertUsageJSON(t, document, mustFixtureJSON(t, previous.Document))
		if previous.CSV != tables {
			t.Fatalf("Go CSV = %+v, native = %+v", tables, previous.CSV)
		}
	}
}

func usageExecutableFixture(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("../../../extensions/tmt-digest/contracts/vectors/usage-report-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Cases []struct {
			Labels []UsageLabel    `json:"labels"`
			Totals json.RawMessage `json:"totals"`
			Series json.RawMessage `json:"series"`
			Flow   json.RawMessage `json:"flow"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(data, &document); err != nil || len(document.Cases) < 3 {
		t.Fatalf("cannot read frozen vector: %v", err)
	}
	vector := document.Cases[2]
	roster := mustFixtureJSON(t, map[string]any{"identities": vector.Labels})
	dataRoot := []byte("{\"dataRoot\":" + strconv.Quote(root) + "}")
	for name, body := range map[string][]byte{"roster": roster, "storage": dataRoot, "totals": vector.Totals,
		"series": vector.Series, "flow": vector.Flow} {
		if err := os.WriteFile(filepath.Join(root, name), body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	script := `#!/bin/sh
case "$*" in
  'identity ls --json') /bin/cat "$HOME/roster";;
  'x flow --since 24h --bucket 24h --json') /bin/cat "$HOME/flow";;
  api)
    read -r request || :
    case "$request" in
      *'"operation":"storage.root"'*) /bin/cat "$HOME/storage";;
      *'"operation":"consumption.limits"'*) printf '%s\n' '{"accounts":[]}';;
      *'"operation":"consumption.history"'*'"maxBuckets":1'*) /bin/cat "$HOME/totals";;
      *'"operation":"consumption.history"'*'"maxBuckets":24'*) /bin/cat "$HOME/series";;
      *) exit 9;;
    esac;;
  *) exit 9;;
esac
`
	if err := os.WriteFile(filepath.Join(root, "core"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return root
}

func mustFixtureJSON(t *testing.T, value any) []byte {
	t.Helper()
	body, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func usageFixtureBytes(t *testing.T, root string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	files := make(map[string]string, len(entries))
	for _, entry := range entries {
		body, err := os.ReadFile(filepath.Join(root, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		files[entry.Name()] = string(body)
	}
	return files
}
