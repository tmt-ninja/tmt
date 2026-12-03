package install

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestNativeFormerReferenceAuditIsBoundedAndReadOnly(t *testing.T) {
	world := integrationPlanFixture(t)
	prefix := filepath.Join(world, "prefix")
	former := filepath.Join(prefix, "lib", "tmux-team")
	bin := filepath.Join(prefix, "bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{
		"relative": "../lib/other/../tmux-team/current/tmt",
		"absolute": filepath.Join(former, "missing", "tmt"),
		"sibling":  "../lib/tmux-team-other/current/tmt",
		"current":  nativeManagedLinkTarget(),
	} {
		if err := os.Symlink(target, filepath.Join(bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	writeIntegrationFixture(t, filepath.Join(former, "receipt-sentinel"), []byte("retained byte sentinel"))
	writeIntegrationFixture(t, filepath.Join(bin, "plain"), []byte(former))
	hooks := filepath.Join(world, "fake-claude", "settings.json")
	late := filepath.Join(world, "fake-codex", "hooks.json")
	invalid := filepath.Join(world, "fake-agy", "hooks.json")
	missing := filepath.Join(world, "absent.json")
	needle := []byte(former)
	writeIntegrationFixture(t, hooks, append(bytes.Repeat([]byte{'x'}, nativeFormerSettingsLimit-len(needle)), needle...))
	writeIntegrationFixture(t, late, append(bytes.Repeat([]byte{'x'}, nativeFormerSettingsLimit), needle...))
	// Hook syntax is immaterial to the native literal scan.
	writeIntegrationFixture(t, invalid, append([]byte{0xff}, needle...))
	before := snapshotNativeInspection(t, world)
	audit, err := auditNativeFormerReferences(prefix, former, []string{hooks, late, missing, invalid})
	if err != nil || audit.FormerRoot != former ||
		!slices.Equal(slices.Sorted(slices.Values(audit.CommandLinks)), []string{filepath.Join(bin, "absolute"), filepath.Join(bin, "relative")}) ||
		!slices.Equal(audit.HookSettings, []string{hooks, invalid}) {
		t.Fatalf("former reference audit = %+v (%v)", audit, err)
	}
	if !maps.Equal(before, snapshotNativeInspection(t, world)) {
		t.Fatal("audit changed fixture bytes, modes, links or inventory")
	}

	linked := filepath.Join(world, "linked-settings.json")
	if err := os.Symlink(hooks, linked); err != nil {
		t.Fatal(err)
	}
	before = snapshotNativeInspection(t, world)
	if audit, err := auditNativeFormerReferences(prefix, former, []string{linked}); err == nil || audit != nil {
		t.Fatalf("linked settings gave conclusive audit = %+v (%v)", audit, err)
	}
	if !maps.Equal(before, snapshotNativeInspection(t, world)) {
		t.Fatal("linked settings refusal changed the fixture")
	}
}

func testNativeFormerProviderInventory(t *testing.T, moved NativeInstallation, former string) {
	t.Helper()
	world := integrationPlanFixture(t)
	for _, key := range []string{"HOME", "CLAUDE_CONFIG_DIR", "CODEX_HOME", "XDG_CONFIG_HOME",
		"ANTIGRAVITY_APP_DATA_DIR", "PI_CODING_AGENT_DIR"} {
		t.Setenv(key, filepath.Join(world, key))
	}
	claude := filepath.Join(world, "CLAUDE_CONFIG_DIR", "settings.json")
	codex := filepath.Join(world, "CODEX_HOME", "hooks.json")
	agy := filepath.Join(world, "HOME", ".gemini", "config", "hooks.json")
	unrelated := filepath.Join(world, "ANTIGRAVITY_APP_DATA_DIR", "hooks.json")
	for _, path := range []string{claude, codex, agy, unrelated} {
		writeIntegrationFixture(t, path, []byte(former))
	}
	providerBefore := snapshotNativeInspection(t, world)
	prefixBefore := snapshotNativeInspection(t, moved.receipt.Prefix)
	audit, err := ReadNativeFormerReferences(moved.Executable())
	if err != nil || audit == nil || audit.FormerRoot != former ||
		len(audit.CommandLinks) != 0 || !slices.Equal(audit.HookSettings, []string{claude, codex, agy}) {
		t.Fatalf("provider reference audit = %+v (%v)", audit, err)
	}
	if !maps.Equal(providerBefore, snapshotNativeInspection(t, world)) ||
		!maps.Equal(prefixBefore, snapshotNativeInspection(t, moved.receipt.Prefix)) {
		t.Fatal("provider audit changed either fixture tree")
	}
}
