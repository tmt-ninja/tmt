package tick

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/userstate"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

func pathWorld(t *testing.T) (home.Root, string) {
	t.Helper()
	world := t.TempDir()
	t.Setenv("HOME", world)
	t.Setenv("XDG_STATE_HOME", "")
	root := home.Root{Dir: filepath.Join(world, "data")}
	if err := os.Mkdir(root.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	return root, world
}

func TestClockPathRecord(t *testing.T) {
	root, _ := pathWorld(t)
	for _, bad := range []string{"", "/bin\n", strings.Repeat("a", clockPathMax+1)} {
		if RecordClockPath(root, bad) == nil {
			t.Errorf("recorded %.20q", bad)
		}
	}
	status := func(recorded bool, problem string) {
		t.Helper()
		if got, err := ObserveService(root, needed, 100_000); err != nil || got.PathRecorded != recorded || got.PathError != problem {
			t.Fatalf("status = %+v, %v", got, err)
		}
	}
	status(false, "")
	long := strings.Repeat("\"", clockPathMax)
	if err := RecordClockPath(root, long); err != nil {
		t.Fatal(err)
	}
	if path, err := ReadClockPath(root); err != nil || path != long {
		t.Fatalf("PATH = %.20q, %v", path, err)
	}
	status(true, "")
	if err := userstate.Write(root, clockPathName, clockPath{"/bin\n"}); err != nil {
		t.Fatal(err)
	}
	status(false, userstate.ErrRecord.Error())
}

func TestClockStartTakesOnlyTheRecordedPath(t *testing.T) {
	root, _ := pathWorld(t)
	var env []string
	starter := Starter{Executable: "/prefix/bin/tmt", Environ: []string{"HOME=/h", "PATH=/agent/bin", "TOKEN=x"},
		Spawn: func(_ string, _, given []string) error { env = given; return nil }}
	requirePath := func(want string) {
		t.Helper()
		if err := starter.spawn(root, 100_000); err != nil || !slices.Contains(env, "PATH="+want) || slices.Contains(env, "TOKEN=x") {
			t.Fatalf("clock environment = %q, %v; want PATH %s", env, err, want)
		}
	}
	// A record of an earlier build named a path in the data folder.
	if err := errors.Join(os.Mkdir(filepath.Join(root.Dir, dirName), 0700),
		os.WriteFile(filepath.Join(root.Dir, dirName, serviceName), []byte(`{"schemaVersion":1,"path":"/old/bin"}`), 0600)); err != nil {
		t.Fatal(err)
	}
	requirePath("/prefix/bin:" + systemPath)
	guard, set := os.LookupEnv(invoke.TmuxGuardEnv)
	if !set {
		t.Fatal("the test runs without its guard")
	}
	t.Setenv(invoke.TmuxGuardEnv, guard) // Puts the guard back also after a failure.
	if err := os.Unsetenv(invoke.TmuxGuardEnv); err != nil {
		t.Fatal(err)
	}
	requirePath("/prefix/bin:" + systemPath + packagePath)
	if err := os.Setenv(invoke.TmuxGuardEnv, guard); err != nil {
		t.Fatal(err)
	}
	if path, err := ReadClockPath(root); err != nil || path != "" {
		t.Fatalf("the old path was copied: %q, %v", path, err)
	}
	if err := RecordClockPath(root, "/own/bin:/usr/bin"); err != nil {
		t.Fatal(err)
	}
	requirePath("/prefix/bin:/own/bin:/usr/bin")
	if _, err := ChangeService(root, func(r *ServiceRecord) bool { r.Duties = []string{DutyIdleScan}; return true }); err != nil {
		t.Fatal(err)
	}
	if body, err := os.ReadFile(filepath.Join(root.Dir, dirName, serviceName)); err != nil || strings.Contains(string(body), "/old/bin") {
		t.Fatalf("record = %s, %v", body, err)
	}
}
