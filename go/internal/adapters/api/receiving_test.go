package api

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestReceivingSyncRejectsInvalidInputBeforeOpeningStorage(t *testing.T) {
	root := filepath.Join(t.TempDir(), "absent")
	session := requestSession{root: home.Root{Dir: root, Database: filepath.Join(root, home.DatabaseName)}}
	for _, input := range []string{
		`{"expectedRevision":0,"defaultReceiving":{"mode":"auto"},"members":[]}`,
		`{"expectedRevision":0,"enabled":true,"defaultReceiving":{"mode":"direct","intervalMs":null},"members":[]}`,
		`{"expectedRevision":0,"enabled":true,"defaultReceiving":{"mode":"batch","intervalMs":0},"members":[]}`,
		`{"expectedRevision":0,"enabled":true,"defaultReceiving":{"mode":"urgent"},"members":[]}`,
		`{"expectedRevision":0,"enabled":true,"defaultReceiving":{"mode":"auto"},"members":null}`,
		`{"expectedRevision":0,"enabled":true,"defaultReceiving":{"mode":"auto"},"members":[{"identityId":"00000000-0000-0000-0000-000000000000","receiving":{"mode":"direct"}}]}`,
	} {
		result, err := session.respond([]byte(`{"version":1,"operation":"digest.receiving.sync","input":` + input + `}`))
		if err != nil || result.Status != 1 || !bytes.Contains(result.Body, []byte(`"code":"API_INPUT_INVALID"`)) {
			t.Fatalf("admitted %s: %d %s, %v", input, result.Status, result.Body, err)
		}
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("invalid publication touched storage: %v", err)
	}
}

func TestReceivingSyncCASAndIdenticalPublicationDoesNotAdvanceCursor(t *testing.T) {
	t.Setenv("TZ", "UTC")
	root := t.TempDir()
	dbPath := filepath.Join(root, home.DatabaseName)
	session := requestSession{root: home.Root{Dir: root, Database: dbPath}}
	defer session.close()
	publish := func(revision int) SessionResponse {
		t.Helper()
		result, err := session.respond([]byte(fmt.Sprintf(`{"version":1,"operation":"digest.receiving.sync","input":{"expectedRevision":%d,"enabled":true,"defaultReceiving":{"mode":"batch","intervalMs":1501},"members":[]}}`, revision)))
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	observe := func(response SessionResponse) {
		t.Helper()
		var published receivingPublication
		if response.Status != 0 || json.Unmarshal(response.Body, &published) != nil ||
			published.Revision != 1 || published.Projection.ReceivingRevision != 1 {
			t.Fatalf("publication = %d %s", response.Status, response.Body)
		}
	}
	observe(publish(0))
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cursor := func() uint64 {
		t.Helper()
		var value uint64
		if err := db.QueryRowContext(t.Context(), "SELECT value FROM change_cursor WHERE id=1").Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	before := cursor()
	observe(publish(1))
	stale := publish(0)
	if stale.Status != 1 || !bytes.Contains(stale.Body, []byte(`"code":"ORCH_CONFLICT"`)) || cursor() != before {
		t.Fatalf("stale publication = %d %s; cursor=%d want=%d", stale.Status, stale.Body, cursor(), before)
	}
}

// Check that Rust can read a published Go row and separately produces the
// same bytes through its own digest.receiving.sync writer.
func TestReceivingSyncFieldlessRowsMatchNative(t *testing.T) {
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "go"))
	session := requestSession{root: root}
	defer session.close()
	frame := func(revision uint64) []byte {
		return []byte(fmt.Sprintf(`{"version":1,"operation":"digest.receiving.sync","input":{"expectedRevision":%d,
   "enabled":false,"defaultReceiving":{"mode":"direct"},"members":[
   {"identityId":"22222222-2222-4222-8222-222222222222","receiving":{"mode":"auto"}},
   {"identityId":"11111111-1111-4111-8111-111111111111","receiving":{"mode":"direct"}}]}}`, revision))
	}
	result, err := session.respond(frame(0))
	if err != nil || result.Status != 0 {
		t.Fatalf("Go publication = %d %s (%v)", result.Status, result.Body, err)
	}
	if err := session.close(); err != nil {
		t.Fatal(err)
	}
	read := func(path string) string {
		t.Helper()
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var revision uint64
		var settings string
		if err := db.QueryRowContext(t.Context(), "SELECT revision,settings FROM digest_receiving_settings WHERE id=1").
			Scan(&revision, &settings); err != nil || revision != 1 {
			t.Fatalf("publication in %s = revision %d, settings %q (%v)", path, revision, settings, err)
		}
		return settings
	}
	const want = `{"enabled":false,"defaultReceiving":{"mode":"direct"},"members":[{"identityId":"11111111-1111-4111-8111-111111111111","receiving":{"mode":"direct"}},{"identityId":"22222222-2222-4222-8222-222222222222","receiving":{"mode":"auto"}}]}`
	goRow := read(root.Database)
	if goRow != want {
		t.Fatalf("Go stored %s, want %s", goRow, want)
	}
	t.Run("native", func(t *testing.T) {
		binary := os.Getenv("TMT_GO_PARITY_NATIVE")
		if binary == "" {
			t.Skip("set TMT_GO_PARITY_NATIVE to a rebuilt native tmt")
		}
		goCopy, native := filepath.Join(world, "go-copy"), filepath.Join(world, "native")
		for _, dir := range []string{goCopy, native} {
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
		}
		fixture, err := os.ReadFile(root.Database)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(goCopy, "tmt.db"), fixture, 0600); err != nil {
			t.Fatal(err)
		}
		publish := func(dir string, expectedRevision uint64) {
			t.Helper()
			result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
				Path: binary, Args: []string{"api"}, Stdin: frame(expectedRevision), Timeout: 10 * time.Second, MaxOut: 64 << 10,
				Env: append(tmuxtest.GuardEnv(), "HOME="+world, "XDG_CONFIG_HOME="+filepath.Join(world, "config"), "TMT_HOME="+dir, "PATH=/usr/bin:/bin", "TZ=UTC"),
			})
			var body struct{ Revision uint64 }
			if err != nil || result.ExitCode != 0 || json.Unmarshal(result.Stdout, &body) != nil || body.Revision != 1 {
				t.Fatalf("native %s: exit %d stdout %s stderr %s (%v)", dir, result.ExitCode, result.Stdout, result.Stderr, err)
			}
			if row := read(filepath.Join(dir, "tmt.db")); row != goRow {
				t.Fatalf("native %s stored %s, Go %s", dir, row, goRow)
			}
		}
		publish(goCopy, 1)
		publish(native, 0)
	})
}
