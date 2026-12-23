package tick

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

func TestServiceRecordReadCreatesNothing(t *testing.T) {
	root := home.Root{Dir: filepath.Join(t.TempDir(), "home")}
	record, err := ReadService(root)
	if err != nil || record.SchemaVersion != 1 || record.StoppedAtMs != nil {
		t.Fatalf("empty record = %+v, %v", record, err)
	}
	if _, err := os.Stat(root.Dir); !os.IsNotExist(err) {
		t.Fatalf("read created state: %v", err)
	}
}

func TestServiceRecordKeepsEveryConcurrentChange(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	var wg sync.WaitGroup
	errs := make([]error, 12)
	for i := range errs {
		wg.Go(func() {
			_, errs[i] = ChangeService(root, func(r *ServiceRecord) bool {
				r.Duties = append(r.Duties, fmt.Sprintf("duty-%d", i))
				return true
			})
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
	record, err := ReadService(root)
	if err != nil || len(record.Duties) != len(errs) {
		t.Fatalf("record = %+v, %v", record, err)
	}
	entries, err := os.ReadDir(filepath.Join(root.Dir, dirName))
	if err != nil || len(entries) != 2 {
		t.Fatalf("staged files were left: %v, %v", entries, err)
	}
}

func TestServiceRecordDamageNeverPermitsAStart(t *testing.T) {
	path := func(root home.Root) string { return filepath.Join(root.Dir, dirName, serviceName) }
	for name, body := range map[string]string{
		"text":        "not json",
		"empty":       "",
		"version":     `{"schemaVersion":2}`,
		"zero stop":   `{"schemaVersion":1,"stoppedAtMs":0}`,
		"token":       `{"schemaVersion":1,"endToken":"x"}`,
		"control":     `{"schemaVersion":1,"duties":["idle\u0007"]}`,
		"oversized":   `{"schemaVersion":1,"duties":["` + strings.Repeat("a", serviceLimit) + `"]}`,
		"many duties": `{"schemaVersion":1,"duties":[` + strings.Repeat(`"a",`, 16) + `"a"]}`,
	} {
		t.Run(name, func(t *testing.T) {
			root := home.Root{Dir: t.TempDir()}
			if _, err := ChangeService(root, func(*ServiceRecord) bool { return true }); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path(root), []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := ReadService(root); !errors.Is(err, ErrServiceRecord) {
				t.Fatalf("read = %v", err)
			}
			if _, err := ChangeService(root, func(*ServiceRecord) bool { t.Error("changed a damaged record"); return true }); !errors.Is(err, ErrServiceRecord) {
				t.Fatalf("change = %v", err)
			}
			if data, err := os.ReadFile(path(root)); err != nil || string(data) != body {
				t.Fatalf("a damaged record was rewritten: %v", err)
			}
			if record, err := ReplaceService(root, func(*ServiceRecord) bool { return true }); err != nil || record.StoppedAtMs != nil {
				t.Fatalf("explicit start = %+v, %v", record, err)
			}
			if _, err := ReadService(root); err != nil {
				t.Fatalf("replaced record = %v", err)
			}
		})
	}
}

func TestServiceRecordRefusesForeignFilesAndBadChanges(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	if _, err := ChangeService(root, func(r *ServiceRecord) bool { r.Duties = []string{DutyIdleScan}; return true }); err != nil {
		t.Fatal(err)
	}
	if _, err := ChangeService(root, func(r *ServiceRecord) bool { r.EndToken = "x"; return true }); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid change = %v", err)
	}
	if record, err := ReadService(root); err != nil || len(record.Duties) != 1 || record.EndToken != "" {
		t.Fatalf("record after a refused change = %+v, %v", record, err)
	}
	path := filepath.Join(root.Dir, dirName, serviceName)
	target := filepath.Join(t.TempDir(), "elsewhere")
	if err := errors.Join(os.Rename(path, target), os.Symlink(target, path)); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadService(root); err == nil {
		t.Fatal("followed a link")
	}
}

// An older build reads clock.json strictly and must not notice the new files.
func TestServiceRecordLeavesTheLeaseReadable(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	lease, err := Acquire(root, "run", "test", nil, 100_000)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lease.Close() })
	if _, err := ChangeService(root, func(r *ServiceRecord) bool { r.Background = lease.holder.Token; return true }); err != nil {
		t.Fatal(err)
	}
	if status := checkStatus(t, root, 100_001, "running"); status.Holder.Token != lease.holder.Token {
		t.Fatalf("holder = %+v", status.Holder)
	}
}
