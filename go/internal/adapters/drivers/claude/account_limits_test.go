package claude

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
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
