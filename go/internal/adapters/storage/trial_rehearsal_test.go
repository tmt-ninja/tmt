package storage

import (
	"database/sql"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// TestTrialRehearsalOnNativeRootMatchesNative is the trial gate rehearsal
// (PORTING trial-switch storage), on private roots only: native seeds a root,
// the -tags nativecompat,trial binary reads it and writes after its daily
// online backup, the backup opens read-only at the native schema with only
// the native row, native still reads Go's write, and a root restored from the
// backup through SQLite's backup API in WAL mode lists exactly the pre-write
// rows to the trial binary.
func TestTrialRehearsalOnNativeRootMatchesNative(t *testing.T) {
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if native == "" {
		t.Skip("set TMT_GO_PARITY_NATIVE to a rebuilt native tmt")
	}
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	trial := filepath.Join(t.TempDir(), "tmt")
	if output, err := clitest.FixtureBuild(t.Context(), "-tags", "nativecompat,trial", "-o", trial, "../../../cmd/tmt-go").CombinedOutput(); err != nil {
		t.Fatalf("build the trial binary: %v\n%s", err, output)
	}
	homeDir := filepath.Join(world, "home")
	if err := os.Mkdir(homeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	run := func(executable, root string, args ...string) []byte {
		t.Helper()
		env := append(tmuxtest.GuardEnv(), "HOME="+homeDir, "XDG_CONFIG_HOME="+filepath.Join(world, "config"),
			"TMT_HOME="+root, "PATH="+clitest.ToolPath)
		res, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{Path: executable, Args: args, Dir: world,
			Env: clitest.RequireEnvironment(t, env), Timeout: 30 * time.Second, MaxOut: 1 << 20})
		if err != nil || res.ExitCode != 0 {
			t.Fatalf("%s %v = %d %s %s (%v)", filepath.Base(executable), args, res.ExitCode, res.Stdout, res.Stderr, err)
		}
		return res.Stdout
	}
	names := func(executable, root string) []string {
		t.Helper()
		var listed struct{ Identities []struct{ Name string } }
		if err := json.Unmarshal(run(executable, root, "identity", "ls", "--json"), &listed); err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, identity := range listed.Identities {
			got = append(got, identity.Name)
		}
		slices.Sort(got)
		return got
	}
	expect := func(step string, got []string, want ...string) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Fatalf("%s: identities %v, want %v", step, got, want)
		}
	}

	root := filepath.Join(world, "native-root")
	run(native, root, "identity", "create", "Alpha", "--json")
	expect("trial reads the native root", names(trial, root), "Alpha")
	run(trial, root, "identity", "create", "Beta", "--json")
	expect("native reads the trial write", names(native, root), "Alpha", "Beta")

	backups, err := filepath.Glob(filepath.Join(root, "tmt.db.pre-go-*.sqlite"))
	if err != nil || len(backups) != 1 || !regexp.MustCompile(`\.pre-go-\d{4}-\d{2}-\d{2}\.sqlite$`).MatchString(backups[0]) {
		t.Fatalf("daily backups = %v (%v)", backups, err)
	}
	if info, err := os.Stat(backups[0]); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("private backup file: %v, %v", info, err)
	}
	readOnly := url.URL{Scheme: "file", Path: backups[0], RawQuery: "mode=ro"}
	image, err := sql.Open("sqlite", readOnly.String())
	if err != nil {
		t.Fatal(err)
	}
	defer image.Close()
	var version int
	var rows string
	if err := image.QueryRowContext(t.Context(), "SELECT COALESCE(MAX(version), 0) FROM _migrations").Scan(&version); err != nil || version != SchemaVersion {
		t.Fatalf("backup schema = %d (%v), want %d", version, err, SchemaVersion)
	}
	if err := image.QueryRowContext(t.Context(), "SELECT COALESCE(group_concat(name, ','), '') FROM (SELECT name FROM identities ORDER BY name)").Scan(&rows); err != nil || rows != "Alpha" {
		t.Fatalf("backup identities = %q (%v), want only the native row", rows, err)
	}

	restored := filepath.Join(world, "restored-root")
	if err := os.Mkdir(restored, 0o700); err != nil {
		t.Fatal(err)
	}
	conn, err := image.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	database := filepath.Join(restored, "tmt.db")
	// copyTrialBackup opens its destination read-write without creating it.
	if err := os.WriteFile(database, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := copyTrialBackup(t.Context(), conn, database); err != nil {
		t.Fatalf("restore through the backup API: %v", err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	wal, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: database}).String())
	if err != nil {
		t.Fatal(err)
	}
	var mode string
	if err := wal.QueryRowContext(t.Context(), "PRAGMA journal_mode=WAL").Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("restored journal mode = %q (%v)", mode, err)
	}
	if err := wal.Close(); err != nil {
		t.Fatal(err)
	}
	expect("trial reads the restored root", names(trial, restored), "Alpha")
}
