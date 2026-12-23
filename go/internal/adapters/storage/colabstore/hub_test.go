package colabstore

import (
	"errors"
	"path/filepath"
	"testing"
)

// What a release without guests does: it knows its own number and, with pages
// listed as unwritten, the next one. Every other number is a newer Colab's.
func TestAHubsStoreIsNotForAnEarlierColab(t *testing.T) {
	root, path := previousStore(t)
	s, err := Open(t.Context(), root, nil)
	if err != nil {
		t.Fatal(err)
	}
	number := func() (version int) {
		t.Helper()
		if err := s.db.QueryRowContext(t.Context(), "PRAGMA user_version").Scan(&version); err != nil {
			t.Fatal(err)
		}
		return version
	}
	plain := number()
	for _, hub := range []bool{true, true, false, true} {
		if err := s.MarkHub(t.Context(), hub); err != nil {
			t.Fatal(err)
		}
		if got, err := s.Hub(t.Context()); err != nil || got != hub {
			t.Fatal(got, err)
		}
		if got := number(); hub && got <= unwrittenVersion || !hub && got != plain {
			t.Fatal(hub, got)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	// This release opens it, and the mark stays.
	if s, err = Open(t.Context(), root, nil); err != nil {
		t.Fatal(err)
	}
	if hub, err := s.Hub(t.Context()); err != nil || !hub {
		t.Fatal(hub, err)
	}
	// A hub of a format that is newer than this one is refused as any other.
	if _, err := s.db.ExecContext(t.Context(), "PRAGMA user_version=1999"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	var refused *SchemaError
	if s, err = Open(t.Context(), root, nil); !errors.As(err, &refused) || s != nil {
		t.Fatal(filepath.Base(path), err)
	}
}
