package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestExtensionHookDeliverySeesCommittedWriteAndSuppressesNestedWrite(t *testing.T) {
	forEachHookDeliveryRuntime(t, func(t *testing.T, executable, rootEnv string) {
		verifyCommittedHookDelivery(t, executable, rootEnv, false)
	})
}

func TestExtensionHookDeliveryFollowsFramedRoomResponse(t *testing.T) {
	forEachHookDeliveryRuntime(t, func(t *testing.T, executable, rootEnv string) {
		verifyCommittedHookDelivery(t, executable, rootEnv, true)
	})
}

func forEachHookDeliveryRuntime(t *testing.T, verify func(*testing.T, string, string)) {
	t.Helper()
	build := cachedFixtureBuild(t.Context(), "../../cmd/tmt")
	if build.err != nil {
		t.Fatal(build.err)
	}
	t.Run("go", func(t *testing.T) { verify(t, build.path, flavor.EnvHome) })
}

func verifyCommittedHookDelivery(t *testing.T, executable, rootEnv string, framed bool) {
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
  # Preserve the full batch, including a final line without LF, without
  # scheduling helper processes inside the shared delivery deadline.
  {
    while IFS= read -r line; do printf '%s\n' "$line"; done
    printf '%s' "$line"
  } > "$PROOF/event.json"
  if [ -n "${ROOM_ID:-}" ]; then
    IFS= read -r frame < "$PROOF/outer.stdout"
    printf '%s\n' "$frame" > "$PROOF/observer-response"
    status=0
    "$TMT_EXECUTABLE" room show "$ROOM_ID" --json > "$PROOF/committed.json" 2> "$PROOF/room.stderr" || status=$?
    printf '%s\n' "$status" > "$PROOF/room.status"
  else
    "$TMT_EXECUTABLE" identity show Outer --json > "$PROOF/committed.json"
    "$TMT_EXECUTABLE" identity create Nested --json > "$PROOF/nested.json"
  fi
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
	const roomID = "7d58a8f0-2f09-4ab3-8403-20bb0a4f8b59"
	if framed {
		env = append(env, "ROOM_ID="+roomID)
	}
	run := func(input string, out *os.File, args ...string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, executable, args...)
		cmd.Env, cmd.Dir, cmd.Stdout = env, world, out
		cmd.Stdin = strings.NewReader(input)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := clitest.Run(cmd); err != nil || stderr.Len() != 0 {
			t.Fatalf("%s %q: %v, stderr=%q", executable, args, err, stderr.String())
		}
	}
	run("", nil, "extension", "hooks", "enable", "fixture", "--json")
	outer, err := os.OpenFile(filepath.Join(world, "outer.stdout"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer outer.Close()
	if framed {
		const name = "Framed observation"
		input := fmt.Sprintf(`{"version":1,"operation":"rooms.write","originator":"anonymous","input":{"roomId":%q,"room":{"expectedRevision":0,"name":%q,"memberIds":[]}}}`+"\n", roomID, name)
		run(input, outer, "api", "--session")
		verifyFramedRoomObservation(t, world, roomID, name)
		return
	}
	run("", outer, "identity", "create", "Outer", "--json")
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

func verifyFramedRoomObservation(t *testing.T, world, roomID, name string) {
	t.Helper()
	read := func(file string) []byte {
		t.Helper()
		body, err := os.ReadFile(filepath.Join(world, file))
		if err != nil {
			t.Fatal(err)
		}
		return body
	}
	response := read("outer.stdout")
	if !bytes.HasSuffix(response, []byte("\n")) || bytes.Count(response, []byte("\n")) != 1 {
		t.Fatalf("expected exactly one response frame: %q", response)
	}
	var room roomDocument
	if err := json.Unmarshal(response, &room); err != nil || string(room.ID) != roomID ||
		room.Name != name || room.Revision != 1 || room.Retired || room.MemberIDs == nil || len(room.MemberIDs) != 0 {
		t.Fatalf("unexpected room response: %q (%v)", response, err)
	}
	if seen := read("observer-response"); !bytes.Equal(seen, response) {
		t.Fatalf("observer saw %q before the complete response %q", seen, response)
	}
	var committed struct{ Room roomDocument }
	status, statusErr := os.ReadFile(filepath.Join(world, "room.status"))
	stderr, stderrErr := os.ReadFile(filepath.Join(world, "room.stderr"))
	if statusErr != nil || string(status) != "0\n" || stderrErr != nil || len(stderr) != 0 {
		t.Fatalf("nested room show: status=%q (%v), stderr=%q (%v)", status, statusErr, stderr, stderrErr)
	}
	body := read("committed.json")
	if err := json.Unmarshal(body, &committed); err != nil || committed.Room.ID != room.ID ||
		committed.Room.Name != room.Name || committed.Room.Revision != room.Revision || committed.Room.Retired {
		t.Fatalf("observer could not read committed room: %q (%v)", body, err)
	}
	var observed struct {
		Version int
		Events  []struct {
			Kind, RoomID string
			Revision     uint64
			Retired      *bool
		}
	}
	event := read("event.json")
	if err := json.Unmarshal(event, &observed); err != nil || observed.Version != 1 || len(observed.Events) != 1 {
		t.Fatalf("expected one typed event: %q (%v)", event, err)
	}
	created := observed.Events[0]
	if created.Kind != "room.created" || created.RoomID != roomID || created.Revision != room.Revision ||
		created.Retired == nil || *created.Retired || string(read("hook.calls")) != "observe\n" {
		t.Fatalf("unexpected room observation: %q", event)
	}
}
