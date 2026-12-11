package claude

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

func TestAccountLimitsOnlyReadBoundedSelectedMetadata(t *testing.T) {
	world := t.TempDir()
	userHome, configDir := filepath.Join(world, "home"), filepath.Join(world, "worker@example.invalid")
	root := home.Root{Dir: filepath.Join(world, "absent-state")}
	for _, path := range []string{userHome, configDir} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	fallback := filepath.Join(userHome, ".claude.json")
	if err := os.WriteFile(fallback, []byte(`{"oauthAccount":{"accountUuid":"fallback-account"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(configDir, ".claude.json")
	const now = 1793000000000
	if err := os.Symlink(fallback, target); err != nil {
		t.Fatal(err)
	}
	if got := ReadAccountLimits(root, userHome, &configDir, now); len(got) != 0 {
		t.Fatalf("followed the linked selected cache or fell back: %+v", got)
	}
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	config := []byte(`{"oauthAccount":{"accountUuid":"known-account"},"cachedUsageUtilization":{"accountUuid":"different"}}`)
	if err := os.WriteFile(target, append(bytes.Clone(config), bytes.Repeat([]byte{' '}, allowanceCacheLimit)...), 0600); err != nil {
		t.Fatal(err)
	}
	if got := ReadAccountLimits(root, userHome, &configDir, now); len(got) != 0 {
		t.Fatalf("admitted oversized config: %+v", got)
	}
	if err := os.WriteFile(target, config, 0600); err != nil {
		t.Fatal(err)
	}
	got := ReadAccountLimits(root, userHome, &configDir, now)
	_, account := allowanceAccount("known-account", "")
	if len(got) != 1 || got[0].Account != account || got[0].RateLimits != nil || got[0].Reason != "none_observed" {
		t.Fatalf("known account without valid cache = %+v", got)
	}
	if body, err := os.ReadFile(target); err != nil || !bytes.Equal(body, config) {
		t.Fatalf("read changed selected config: %q (%v)", body, err)
	}
	emptyOverride := ""
	_, expectedDefault := allowanceAccount("fallback-account", ".claude")
	defaultAccount := ReadAccountLimits(root, userHome, &emptyOverride, now)
	if len(defaultAccount) != 1 || defaultAccount[0].Account != expectedDefault {
		t.Fatalf("an empty provider environment override must use the default root: %+v", defaultAccount)
	}
	t.Chdir(world)
	relative := filepath.Base(configDir)
	got = ReadAccountLimits(root, userHome, &relative, now)
	if len(got) != 1 || got[0].Account != account {
		t.Fatalf("relative provider override selected the wrong file: %+v", got)
	}
	if _, err := os.Stat(root.Dir); !os.IsNotExist(err) {
		t.Fatalf("read created a state root: %v", err)
	}
}

func TestReceiveAllowanceOpensOnlyNativeFiles(t *testing.T) {
	const valid = `{"rateLimits":[{"kind":"five_hour","percentUsed":12,"resetsAt":"2026-12-02T00:00:00Z"}]}`
	const now = 1796083200000
	for _, scenario := range []string{"allowed", "opted-out", "expired", "linked-settings", "linked-account", "linked-store", "invalid-account"} {
		t.Run(scenario, func(t *testing.T) {
			world := t.TempDir()
			config := filepath.Join(world, "fake-claude")
			root := home.Root{Dir: filepath.Join(world, "core"), TrialNative: true}
			storePath := filepath.Join(root.Dir, "claude", allowanceStoreName)
			if err := os.Mkdir(config, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Dir(storePath), 0700); err != nil {
				t.Fatal(err)
			}
			write := func(path, body string) {
				t.Helper()
				if err := os.WriteFile(path, []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
			}
			const decoy = "fake-secret-that-must-never-be-read-or-echoed"
			for _, name := range []string{".credentials.json", "auth.json", "token.json"} {
				write(filepath.Join(config, name), decoy)
			}
			launcher := filepath.Join(world, flavor.Binary)
			settings := filepath.Join(config, "settings.json")
			record := filepath.Join(root.Dir, "setup-record.json")
			account := filepath.Join(config, ".claude.json")
			write(settings, fmt.Sprintf(`{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"'%s' __hook claude","timeout":3}]}]}}`, launcher))
			write(record, fmt.Sprintf(`{"version":1,"hooks":[{"driver":"claude","settings":%q,"launcher":%q,"usage":%t}]}`, settings, launcher, scenario != "opted-out"))
			write(account, `{"oauthAccount":{"accountUuid":"fake-account","accessToken":"`+decoy+`"},"credential":"`+decoy+`"}`)
			if scenario == "invalid-account" {
				write(account, `{"oauthAccount":{"accountUuid":`+decoy+`}}`)
			}

			links := map[string]string{"linked-settings": settings, "linked-account": account, "linked-store": storePath}
			if link := links[scenario]; link != "" {
				if link != storePath {
					if err := os.Remove(link); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.Symlink(filepath.Join(config, ".credentials.json"), link); err != nil {
					t.Fatal(err)
				}
			}
			allowed := []string{settings, record, account, storePath}
			var opened []string
			open := func(path string) (*os.File, error) {
				t.Helper()
				if !slices.Contains(allowed, path) {
					t.Fatalf("unexpected content open %s", path)
				}
				opened = append(opened, path)
				return sys.OpenReadOnlyNoFollow(path)
			}
			reads := 0
			input := func() ([]byte, error) {
				reads++
				if scenario == "expired" {
					return []byte(strings.Replace(valid, "2026-12-02", "2026-11-30", 1)), nil
				}
				return []byte(valid), nil
			}
			err := receiveAllowance(root, filepath.Join(world, "unused-home"), config, input, func() uint64 { return now }, open)
			wantOpens, wantReads := 4, 1
			switch scenario {
			case "linked-settings":
				wantOpens, wantReads = 1, 0
			case "opted-out":
				wantOpens, wantReads = 2, 0
			case "expired":
				wantOpens = 2
			case "linked-account", "invalid-account":
				wantOpens = 3
			}
			if !slices.Equal(opened, allowed[:wantOpens]) || reads != wantReads {
				t.Fatalf("opened %q, input reads %d; want %q and %d", opened, reads, allowed[:wantOpens], wantReads)
			}
			if err != nil && strings.Contains(err.Error(), decoy) {
				t.Fatal("account error echoed provider content")
			}
			if scenario == "invalid-account" && (err == nil || !strings.Contains(err.Error(), account)) {
				t.Fatal("expected path-only account error")
			}
			info, statErr := os.Lstat(storePath)
			switch scenario {
			case "allowed":
				if err != nil || statErr != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
					t.Fatalf("publication = %v, %v (%v)", info, statErr, err)
				}
				data, err := os.ReadFile(storePath)
				if err != nil || !bytes.Contains(data, []byte(`"usedPercent":12.0`)) || bytes.Contains(data, []byte(decoy)) {
					t.Fatal("unexpected allowance bytes")
				}
				entries, err := os.ReadDir(filepath.Dir(storePath))
				if err != nil || len(entries) != 1 {
					t.Fatalf("unexpected stage files: %v (%v)", entries, err)
				}
			case "linked-store":
				if statErr != nil || info.Mode()&os.ModeSymlink == 0 {
					t.Fatal("linked store changed")
				}
			default:
				if !os.IsNotExist(statErr) {
					t.Fatalf("refused intake published state: %v", statErr)
				}
			}
			if data, err := os.ReadFile(filepath.Join(config, ".credentials.json")); err != nil || string(data) != decoy {
				t.Fatal("credential decoy changed")
			}
		})
	}
}
