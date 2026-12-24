package workspace

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

func snapshotFixture(t *testing.T, socket string, captured, panes int) []byte {
	t.Helper()
	layout := "abc,80x24,0,0,1"
	link := []any{map[string]any{"index": 0, "window": "@1", "active": true}}
	var rows []any
	for i := 1; i <= panes; i++ {
		row := map[string]any{
			"id": fmt.Sprintf("%%%d", i), "window": "@1", "index": i - 1,
			"left": 0, "top": 0, "width": 80, "height": 24, "cwd": "/tmp",
			"identity": map[string]any{"id": fmt.Sprintf("worker-%d", i), "name": "worker", "lifetime": "saved",
				"binding": "binding", "harness": "claude", "session": "old-session", "mode": "default", "channel": nil},
			"command": map[string]any{"argv": []string{"tmt", "example", "ui", "--tabs=a,b", "$(never executed)"},
				"owner": map[string]any{"pid": 20, "start": "owner-start"}},
		}
		rows = append(rows, row)
	}
	body, err := json.Marshal(map[string]any{
		"version": 1, "capturedAtMs": captured,
		"server": map[string]any{"socket": socket, "process": map[string]any{"pid": 10, "start": "native-start"}, "id": nil},
		"sessions": []any{map[string]any{"id": "$1", "name": "workspace", "windows": link},
			map[string]any{"id": "$2", "name": "linked", "windows": link}},
		"windows": []any{map[string]any{"id": "@1", "name": "shell", "layout": layout, "visibleLayout": layout,
			"width": 80, "height": 24, "activePane": "%1"}},
		"panes": rows,
	})
	if err != nil {
		t.Fatal(err)
	}
	return append(body, '\n')
}

func TestSnapshotPreservesLiteralExternalArgumentsAndLinkedWindows(t *testing.T) {
	body := snapshotFixture(t, "/tmp/example/socket", 1, 1)
	snapshot, err := DecodeSnapshot(body)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.CapturedAtMs != 1 || len(snapshot.Sessions) != 2 ||
		snapshot.Sessions[0].Windows[0] != snapshot.Sessions[1].Windows[0] ||
		len(snapshot.Panes) != 1 || snapshot.Panes[0].Command == nil ||
		!reflect.DeepEqual(snapshot.Panes[0].Command.Argv, []string{"tmt", "example", "ui", "--tabs=a,b", "$(never executed)"}) ||
		snapshot.Panes[0].Command.Owner.StartIdentity != "owner-start" || snapshot.agentCount() != 1 {
		t.Fatalf("lost native snapshot evidence: %+v", snapshot)
	}
	// Serde preserves the v1 writer's field order, which differs from the
	// alphabetically ordered fixture. Its bytes are part of the generation ID.
	native := `{"version":1,"capturedAtMs":1,"server":{"socket":"/tmp/example/socket","process":{"pid":10,"start":"native-start"},"id":null},` +
		`"sessions":[{"id":"$1","name":"workspace","windows":[{"index":0,"window":"@1","active":true}]},{"id":"$2","name":"linked","windows":[{"index":0,"window":"@1","active":true}]}],` +
		`"windows":[{"id":"@1","name":"shell","layout":"abc,80x24,0,0,1","visibleLayout":"abc,80x24,0,0,1","width":80,"height":24,"activePane":"%1"}],` +
		`"panes":[{"id":"%1","window":"@1","index":0,"left":0,"top":0,"width":80,"height":24,"cwd":"/tmp",` +
		`"identity":{"id":"worker-1","name":"worker","lifetime":"saved","binding":"binding","harness":"claude","session":"old-session","mode":"default","channel":null},` +
		`"command":{"argv":["tmt","example","ui","--tabs=a,b","$(never executed)"],"owner":{"pid":20,"start":"owner-start"}}}]}`
	encoded, err := EncodeSnapshot(snapshot)
	if err != nil || string(encoded) != native {
		t.Fatalf("native compact round trip %s, %v", encoded, err)
	}
}

func TestSnapshotRequiresNativeWireAndConsistentTopology(t *testing.T) {
	body := string(snapshotFixture(t, "/tmp/example/socket", 1, 1))
	for _, mutation := range [][2]string{
		{`"channel":null,`, ""},
		{`"version":1`, `"version":1,"version":1`},
		{`"id":"$2"`, `"id":"$1"`},
		{`"activePane":"%1"`, `"activePane":"%2"`},
		{`"cwd":"/tmp"`, `"cwd":""`},
		{`"pid":20`, `"pid":0`},
		{`"start":"native-start"`, `"start":"\n"`},
		{`"width":80`, `"width":9007199254740992`},
		{`"argv":["tmt","example"`, `"argv":["tmt","-x"`},
	} {
		changed := strings.Replace(body, mutation[0], mutation[1], 1)
		if changed == body {
			t.Fatalf("mutation did not touch the fixture: %q", mutation)
		}
		if _, err := DecodeSnapshot([]byte(changed)); !errors.Is(err, errSnapshot) {
			t.Errorf("accepted invalid mutation %q: %v", mutation, err)
		}
	}
}

func TestSnapshotByteLimitIncludesWhitespace(t *testing.T) {
	body := snapshotFixture(t, "/tmp/example/socket", 1, 1)
	body = append(body, bytes.Repeat([]byte{' '}, maxDocumentBytes-len(body))...)
	if _, err := DecodeSnapshot(body); err != nil {
		t.Fatalf("valid snapshot at the byte limit: %v", err)
	}
	if _, err := DecodeSnapshot(append(body, ' ')); !errors.Is(err, errSnapshot) {
		t.Fatalf("oversized snapshot: %v", err)
	}
}

func TestAcquirePinsNativeBytesAndProtectedShrinkSelection(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	socket := filepath.Join(root.Dir, "private.sock")
	store := filepath.Join(root.Dir, "workspace", digestHex([]byte(socket)))
	if err := os.MkdirAll(store, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name string, body []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(store, name), body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	rich, small := snapshotFixture(t, socket, 9, 2), snapshotFixture(t, socket, 2, 1)
	// The computer restarted between the two.
	small = bytes.Replace(small, []byte(`"start":"native-start"`), []byte(`"start":"later-start"`), 1)
	richID, smallID := fmt.Sprintf("g:%x", sha256.Sum256(rich)), fmt.Sprintf("g:%x", sha256.Sum256(small))
	richEntry, smallEntry := catalogueEntry(1, 9, 2, 2, false), catalogueEntry(2, 2, 1, 1, true)
	richEntry["id"], smallEntry["id"] = richID, smallID
	write("latest.json", snapshotFixture(t, socket+"-wrong", 2, 1))
	if _, err := Acquire(root, socket, "", ""); !errors.Is(err, errSnapshot) {
		t.Fatalf("accepted snapshot for a different socket: %v", err)
	}
	write("latest.json", small)
	legacy, err := Acquire(root, socket, "", "")
	if err != nil || legacy.Generation != nil || !bytes.Equal(legacy.Bytes, small) {
		t.Fatalf("legacy acquisition: %+v, %v", legacy, err)
	}
	write("auto-"+richID[2:]+".json", rich)
	write("auto-"+smallID[2:]+".json", small)
	write("saved-before_change.json", small)
	if err := os.Symlink(filepath.Join(store, "latest.json"), filepath.Join(store, "saved-linked.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := Acquire(root, socket, "linked", ""); err == nil {
		t.Fatal("followed a symlinked snapshot")
	}
	write("generations.json", catalogueBytes(t, richID, richEntry, smallEntry))
	preferred, err := Acquire(root, socket, "", "")
	if err != nil || preferred.Generation == nil || preferred.Generation.ID != richID || !preferred.Protected ||
		preferred.RequiresConfirmation || !bytes.Equal(preferred.Bytes, rich) {
		t.Fatalf("protected acquisition: %+v, %v", preferred, err)
	}
	for _, selector := range []string{smallID, "before_change"} {
		selected, err := Acquire(root, socket, selector, "")
		if err != nil || !selected.RequiresConfirmation || selected.Baseline == nil || selected.Baseline.ID != richID ||
			selected.Digest != smallID[2:] || !bytes.Equal(selected.Bytes, small) {
			t.Fatalf("explicit smaller snapshot: %+v, %v", selected, err)
		}
		if _, err := Acquire(root, socket, selector, richID[2:]); !errors.Is(err, ErrSnapshotChanged) {
			t.Fatalf("wrong expected digest: %v", err)
		}
		pinned, err := Acquire(root, socket, selector, smallID[2:])
		if err != nil || pinned.RequiresConfirmation || !bytes.Equal(pinned.Bytes, small) {
			t.Fatalf("exact smaller consent: %+v, %v", pinned, err)
		}
	}
	if _, err := Acquire(root, socket, fmt.Sprintf("g:%064x", 4), ""); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing committed generation fell back: %v", err)
	}
	smallEntry["agents"] = 0
	write("generations.json", catalogueBytes(t, richID, richEntry, smallEntry))
	if _, err := Acquire(root, socket, smallID, ""); !errors.Is(err, errCatalogue) {
		t.Fatalf("mismatched generation metadata: %v", err)
	}
	smallEntry["agents"] = 1
	write("generations.json", catalogueBytes(t, richID, richEntry, smallEntry))
	write("auto-"+smallID[2:]+".json", append(bytes.Clone(small), ' '))
	if _, err := Acquire(root, socket, smallID, ""); !errors.Is(err, errCatalogue) {
		t.Fatalf("changed exact generation bytes: %v", err)
	}
	write("generations.json", []byte(`{"version":1,"protected":null,"entries":[]}`))
	found, err := Acquire(root, socket, "", "")
	if err != nil || !found.IndexRebuilt || found.Digest != richID[2:] {
		t.Fatalf("an invalid index hid the good file: %+v, %v", found, err)
	}
	if err := os.Remove(filepath.Join(store, "auto-"+richID[2:]+".json")); err != nil {
		t.Fatal(err)
	}
	if _, err := Acquire(root, socket, "", ""); !errors.Is(err, errCatalogue) {
		t.Fatalf("without a good file the invalid index fell back to legacy bytes: %v", err)
	}
}

func TestWorkspaceInventoryBoundsManualNamesAndForeignFiles(t *testing.T) {
	for _, fixture := range []struct {
		name, pattern string
		count         int
		want          string
	}{
		{"manual", "saved-%03d.json", 17, ErrSnapshotLimit.Error()},
		{"foreign", "foreign-%03d", 257, "Workspace directory exceeds the inventory bound."},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			root := home.Root{Dir: t.TempDir()}
			socket := filepath.Join(root.Dir, "unstarted.sock")
			store := filepath.Join(root.Dir, "workspace", digestHex([]byte(socket)))
			if err := os.MkdirAll(store, 0700); err != nil {
				t.Fatal(err)
			}
			for index := range fixture.count {
				if err := os.WriteFile(filepath.Join(store, fmt.Sprintf(fixture.pattern, index)), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := Inventory(root, socket); err == nil || err.Error() != fixture.want {
				t.Fatalf("unbounded workspace inventory: %v", err)
			}
		})
	}
}

// Native workspace/wire.rs:137 reads a snapshot through json_document::parse:
// a whole number written as a float or with an exponent is that integer, and a
// fraction or a value outside binary64 is still refused.
func TestSnapshotReadsNumbersAsJavaScriptDoesLikeNative(t *testing.T) {
	body := string(snapshotFixture(t, "/tmp/example/socket", 1, 1))
	plain, err := DecodeSnapshot([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	replace := func(pairs ...string) string {
		t.Helper()
		text := body
		for i := 0; i < len(pairs); i += 2 {
			if !strings.Contains(text, pairs[i]) {
				t.Fatalf("fixture has no %s", pairs[i])
			}
			text = strings.Replace(text, pairs[i], pairs[i+1], 1)
		}
		return text
	}
	whole := replace(`"version":1`, `"version":1.0`, `"capturedAtMs":1`, `"capturedAtMs":1e0`,
		`"pid":20`, `"pid":2e1`, `"width":80`, `"width":8.0e1`)
	got, err := DecodeSnapshot([]byte(whole))
	if err != nil || !reflect.DeepEqual(got, plain) {
		t.Fatalf("float-form integers = %+v, %v; want %+v", got, err, plain)
	}
	for _, refused := range []string{
		replace(`"version":1`, `"version":1.5`),
		replace(`"capturedAtMs":1`, `"capturedAtMs":1e400`),
		replace(`"pid":20`, `"pid":2.5e0`),
		replace(`"width":80`, `"width":-8.0e1`),
		replace(`"capturedAtMs":1`, `"capturedAtMs":9007199254740993`),
		// Trailing text after the document is not hidden by the number pass.
		body + "!",
		body + " tru",
		body + "{}",
	} {
		if _, err := DecodeSnapshot([]byte(refused)); err == nil {
			t.Errorf("accepted %s", refused)
		}
	}
}
