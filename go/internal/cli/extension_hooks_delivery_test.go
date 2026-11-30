package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestExtensionHookDeliverySeesCommittedWriteAndSuppressesNestedWrite(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	executable := filepath.Join(t.TempDir(), flavor.Binary)
	buildPrivateFixture(t, ctx, executable, "../../cmd/tmt-go")
	t.Run("go", func(t *testing.T) {
		verifyCommittedHookDelivery(t, executable, flavor.EnvHome)
	})
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); native != "" {
		t.Run("native", func(t *testing.T) {
			verifyCommittedHookDelivery(t, native, "TMT_HOME")
		})
	}
}

func verifyCommittedHookDelivery(t *testing.T, executable, rootEnv string) {
	t.Helper()
	world := t.TempDir()
	bin := filepath.Join(world, "bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
set -eu
case "$3" in
capabilities)
  printf 'TMT-HOOKS/1\nlifecycle_observations_v1\n'
  ;;
observe)
  [ "$TMT_HOOK_DELIVERY" = 1 ]
  [ -s "$PROOF/outer.stdout" ]
  printf 'observe\n' >> "$PROOF/hook.calls"
  /bin/cat > "$PROOF/event.json"
  "$TMT_EXECUTABLE" identity show Outer --json > "$PROOF/committed.json"
  "$TMT_EXECUTABLE" identity create Nested --json > "$PROOF/nested.json"
  printf 'private hook stdout\n'
  printf 'private hook stderr\n' >&2
  exit 71
  ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "tmt-fixture"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	env := append(tmuxtest.GuardEnv(),
		"HOME="+world, "PATH="+bin+":/usr/bin:/bin",
		rootEnv+"="+filepath.Join(world, "state"),
		"PROOF="+world, "XDG_CONFIG_HOME="+filepath.Join(world, "config"),
	)
	run := func(out *os.File, args ...string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, executable, args...)
		cmd.Env, cmd.Dir, cmd.Stdout = env, world, out
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := clitest.Run(cmd); err != nil || stderr.Len() != 0 {
			t.Fatalf("%s %q: %v, stderr=%q", executable, args, err, stderr.String())
		}
	}
	run(nil, "extension", "hooks", "enable", "fixture", "--json")
	outer, err := os.OpenFile(filepath.Join(world, "outer.stdout"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer outer.Close()
	run(outer, "identity", "create", "Outer", "--json")
	read := func(name string) []byte {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(world, name))
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	var created struct {
		Created  bool
		Identity struct {
			ID, Name string
		}
	}
	if err := json.Unmarshal(read("outer.stdout"), &created); err != nil || !created.Created ||
		!core.IsCanonicalIdentityID(created.Identity.ID) || created.Identity.Name != "Outer" {
		t.Fatalf("unexpected outer result: %q (%v)", read("outer.stdout"), err)
	}
	var observed struct {
		Version uint8
		Events  []struct {
			Kind, IdentityID, Lifetime string
			Retired                    bool
		}
	}
	if err := json.Unmarshal(read("event.json"), &observed); err != nil || observed.Version != 1 || len(observed.Events) != 1 {
		t.Fatalf("unexpected observer batch: %q (%v)", read("event.json"), err)
	}
	event := observed.Events[0]
	if event.Kind != "identity.created" || event.IdentityID != created.Identity.ID || event.Lifetime != "saved" || event.Retired {
		t.Fatalf("unexpected committed event: %+v", event)
	}
	if calls := read("hook.calls"); string(calls) != "observe\n" {
		t.Fatalf("nested write re-fired the hook: %q", calls)
	}
	var committed, nested struct {
		Identity struct {
			ID, Name string
		}
	}
	for name, target := range map[string]any{"committed.json": &committed, "nested.json": &nested} {
		if err := json.Unmarshal(read(name), target); err != nil {
			t.Fatal(err)
		}
	}
	if committed.Identity.ID != created.Identity.ID || nested.Identity.Name != "Nested" ||
		!core.IsCanonicalIdentityID(nested.Identity.ID) {
		t.Fatalf("hook could not read the committed row or perform its nested write: %+v %+v", committed, nested)
	}
}
