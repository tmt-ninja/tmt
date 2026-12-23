package tick

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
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

func TestClockPathBelongsToOneDataFolder(t *testing.T) {
	root, world := pathWorld(t)
	other := home.Root{Dir: filepath.Join(world, "other")}
	read := func(root home.Root, want string) {
		t.Helper()
		if got, err := ReadClockPath(root); err != nil || got != want {
			t.Fatalf("PATH of %s = %q, %v; want %q", root.Dir, got, err, want)
		}
	}
	read(root, "")
	if _, err := os.Stat(filepath.Join(world, ".local")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a read created the state folder")
	}
	for path, of := range map[string]home.Root{"/one/bin:/usr/bin": root, "/two/bin": other} {
		if err := RecordClockPath(of, path); err != nil {
			t.Fatal(err)
		}
	}
	read(root, "/one/bin:/usr/bin")
	read(other, "/two/bin")
	link := filepath.Join(world, "link")
	if err := os.Symlink(root.Dir, link); err != nil {
		t.Fatal(err)
	}
	read(home.Root{Dir: link}, "/one/bin:/usr/bin")
	if err := RecordClockPath(root, "/new/bin"); err != nil {
		t.Fatal(err)
	}
	read(root, "/new/bin")
	entries, err := os.ReadDir(filepath.Join(world, ".local", "state", "tmt", clockPathFolder))
	if err != nil || len(entries) != 2 {
		t.Fatalf("records = %v, %v", entries, err)
	}
	for _, bad := range []string{"", "/bin\n", strings.Repeat("a", clockPathMax+1)} {
		if RecordClockPath(root, bad) == nil {
			t.Errorf("recorded %.20q", bad)
		}
	}
	long := strings.Repeat("\"", clockPathMax)
	if err := RecordClockPath(root, long); err != nil {
		t.Fatal(err)
	}
	read(root, long)

	t.Setenv("XDG_STATE_HOME", filepath.Join(world, "elsewhere"))
	read(root, "")
	t.Setenv("XDG_STATE_HOME", filepath.Join(link, "state"))
	if err := RecordClockPath(root, "/bin"); err == nil {
		t.Fatal("recorded inside the data folder")
	}
	if _, err := ReadClockPath(root); err == nil {
		t.Fatal("read inside the data folder")
	}
}

func TestClockPathNeedsAPrivateRecordOfItsFolder(t *testing.T) {
	root, world := pathWorld(t)
	other := home.Root{Dir: filepath.Join(world, "other")}
	for _, of := range []home.Root{root, other} {
		if err := RecordClockPath(of, "/bin"); err != nil {
			t.Fatal(err)
		}
	}
	file, _, err := clockPathFile(root)
	if err != nil {
		t.Fatal(err)
	}
	foreign, _, err := clockPathFile(other)
	if err != nil {
		t.Fatal(err)
	}
	good, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	copied, err := os.ReadFile(foreign)
	if err != nil {
		t.Fatal(err)
	}
	refused := func(step string) {
		t.Helper()
		if path, err := ReadClockPath(root); !errors.Is(err, ErrClockPath) || path != "" {
			t.Fatalf("%s = %q, %v", step, path, err)
		}
		status, err := ObserveService(root, needed, 100_000)
		if err != nil || status.PathRecorded || status.PathError == "" {
			t.Fatalf("%s: status = %+v, %v", step, status, err)
		}
	}
	for step, body := range map[string][]byte{"text": []byte("/bin"), "another folder's record": copied, "empty": nil} {
		if err := os.WriteFile(file, body, 0600); err != nil {
			t.Fatal(err)
		}
		refused(step)
	}
	if err := errors.Join(os.WriteFile(file, good, 0600), os.Chmod(file, 0640)); err != nil {
		t.Fatal(err)
	}
	refused("readable by others")
	if err := errors.Join(os.Chmod(file, 0600), os.Chmod(filepath.Dir(file), 0755)); err != nil {
		t.Fatal(err)
	}
	refused("open folder")
	if err := errors.Join(os.Chmod(filepath.Dir(file), 0700), os.Rename(file, file+".x"), os.Symlink(file+".x", file)); err != nil {
		t.Fatal(err)
	}
	refused("link")
	if err := RecordClockPath(root, "/usr/bin"); err != nil {
		t.Fatal(err)
	}
	if status, err := ObserveService(root, needed, 100_000); err != nil || !status.PathRecorded || status.PathError != "" {
		t.Fatalf("status after a new record = %+v, %v", status, err)
	}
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
