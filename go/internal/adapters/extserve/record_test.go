package extserve

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTheFailureRecordIsClearedOnceWrittenAtMostOnceAndBounded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "failure.json")
	if err := os.WriteFile(path, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	// Clearing must also work when the caller has already read the stale record.
	if _, err := file.Read(make([]byte, 5)); err != nil {
		t.Fatal(err)
	}
	record, err := ClearErrorRecord(file, 128)
	if err != nil {
		t.Fatal(err)
	}
	if text, _ := os.ReadFile(path); len(text) != 0 {
		t.Fatalf("not cleared: %q", text)
	}
	record.Failure("serve", "X_TOO_BIG", strings.Repeat("m", 200))
	if text, _ := os.ReadFile(path); len(text) != 0 {
		t.Fatalf("an oversized record was written: %q", text)
	}
	record.Failure("serve", "X_FAILED", "a <b> & c")
	record.Failure("serve", "X_SECOND", "never")
	text, _ := os.ReadFile(path)
	if want := `{"code":"X_FAILED","message":"a <b> & c","phase":"serve","version":1}`; string(text) != want {
		t.Fatalf("record = %s, want %s", text, want)
	}
}
