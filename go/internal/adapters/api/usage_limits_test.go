package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestConsumptionLimitsMatchesNativeWithoutOpeningStorage(t *testing.T) {
	world := t.TempDir()
	root := home.Root{Dir: filepath.Join(world, "state"), Database: filepath.Join(world, "state", home.DatabaseName)}
	configDir := filepath.Join(world, ".claude-work")
	for _, path := range []string{configDir, filepath.Join(root.Dir, "claude")} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	sameObservation := now.Add(-time.Hour).UnixMilli()
	expiredReset := now.Add(-time.Minute).UnixMilli()
	activeReset := now.Add(2 * time.Hour).UnixMilli()
	config := fmt.Sprintf(`{
		"oauthAccount":{"accountUuid":"fixture-account-raw","unknownFakeField":"ignore"},
		"cachedUsageUtilization":{"accountUuid":"fixture-account-raw","fetchedAtMs":%d,
			"utilization":{"five_hour":{"utilization":17.5,"resets_at":%q}}}
	}`, sameObservation, now.Add(2*time.Hour).In(time.FixedZone("offset", 3600)).Format(time.RFC3339Nano))
	pushed := fmt.Sprintf(`{"version":1,"accounts":{
		"fixture-account-raw":{"provider":"claude","observedAtMs":%d,"windows":[
			{"windowMinutes":300,"usedPercent":1,"resetsAtMs":%d},
			{"windowMinutes":10080,"usedPercent":42,"resetsAtMs":%d}]},
		"expired-account-raw":{"provider":"claude","observedAtMs":%d,"windows":[
			{"windowMinutes":300,"usedPercent":3,"resetsAtMs":%d}]}
	}}`, sameObservation, activeReset, activeReset, sameObservation, expiredReset)
	if err := os.WriteFile(filepath.Join(configDir, ".claude.json"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root.Dir, "claude", "allowance.json"), []byte(pushed), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", world)
	t.Setenv("CLAUDE_CONFIG_DIR", configDir)
	session := requestSession{root: root}
	const request = `{"version":1,"operation":"consumption.limits","input":{}}`
	got, err := session.respond([]byte(request))
	if err != nil || got.Status != 0 || session.store != nil {
		t.Fatalf("limits = %+v (%v), store=%v", got, err, session.store)
	}
	var page struct {
		ObservedAtMs uint64
		Accounts     []struct {
			Driver     string
			Account    struct{ Key, Label string }
			RateLimits *struct {
				Windows []struct {
					UsedPercent  float64
					ObservedAtMs uint64
				}
			}
			Reason string
		}
	}
	if err := json.Unmarshal(got.Body, &page); err != nil || page.ObservedAtMs == 0 || len(page.Accounts) != 2 ||
		page.Accounts[0].Account.Key >= page.Accounts[1].Account.Key || bytes.Contains(got.Body, []byte("account-raw")) {
		t.Fatalf("unexpected account limits = %s (%v)", got.Body, err)
	}
	for _, entry := range page.Accounts {
		if entry.Driver != "claude" || len(entry.Account.Key) != 12 {
			t.Fatalf("unexpected driver or account key: %+v", entry)
		}
		if entry.Account.Label == "claude-work" {
			if entry.RateLimits == nil || len(entry.RateLimits.Windows) != 2 ||
				entry.RateLimits.Windows[0].UsedPercent != 17.5 || entry.RateLimits.Windows[1].UsedPercent != 42 ||
				entry.RateLimits.Windows[0].ObservedAtMs != uint64(sameObservation) || entry.Reason != "" {
				t.Fatalf("cache tie or second pushed window mismatched: %s", got.Body)
			}
		} else if entry.Account.Label != "claude" || entry.RateLimits != nil || entry.Reason != "expired" {
			t.Fatalf("expired account = %+v", entry)
		}
	}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); native != "" {
		nativeResult, err := (process.Runner{}).Run(t.Context(), ports.ProcessSpec{
			Path: native, Args: []string{"api"}, Stdin: []byte(request + "\n"),
			Env: append(tmuxtest.GuardEnv(), "HOME="+world, "PATH=/usr/bin:/bin", "TMT_HOME="+root.Dir,
				"CLAUDE_CONFIG_DIR="+configDir, "XDG_CONFIG_HOME="+filepath.Join(world, "xdg")),
			Timeout: 5 * time.Second, MaxOut: 64 << 10,
		})
		if err != nil || nativeResult.ExitCode != 0 {
			t.Fatalf("native limits: %v; stdout=%s stderr=%s", err, nativeResult.Stdout, nativeResult.Stderr)
		}
		var actual, expected map[string]any
		if err := json.Unmarshal(got.Body, &actual); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(nativeResult.Stdout, &expected); err != nil {
			t.Fatal(err)
		}
		delete(actual, "observedAtMs")
		delete(expected, "observedAtMs")
		if !reflect.DeepEqual(actual, expected) {
			t.Fatalf("limits projection differs\nGo: %s\nRust: %s", got.Body, nativeResult.Stdout)
		}
	}
	for _, invalid := range []string{
		strings.Replace(request, "\"input\":{}", "\"input\":{\"unknown\":true}", 1),
		strings.Replace(request, "\"input\":{}", "\"input\":null", 1),
		strings.Replace(request, "\"input\":{}", "\"input\":{},\"anonymous\":true", 1),
	} {
		response, err := session.respond([]byte(invalid))
		if err != nil || response.Status != 1 || !bytes.Contains(response.Body, []byte("API_INPUT_INVALID")) ||
			session.store != nil {
			t.Fatalf("invalid limits accepted or opened storage: %+v (%v)", response, err)
		}
	}
	for _, path := range []string{root.Database, filepath.Join(root.Dir, "tmt.db")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("limits opened SQLite %q: %v", path, err)
		}
	}
}
