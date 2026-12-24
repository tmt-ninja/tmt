package colabstore

import (
	"errors"
	"testing"
)

// An earlier release knows its own number and, with pages listed as unwritten,
// the next one. Every other number is a newer Colab's.
func TestAShareServicesSpaceIsOnlyForIt(t *testing.T) {
	root := t.TempDir()
	s, err := OpenShared(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	var number int
	if err := s.db.QueryRowContext(t.Context(), "PRAGMA user_version").Scan(&number); err != nil || number != sharedFormat+SchemaVersion || number <= unwrittenVersion {
		t.Fatal(number, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if s, err := Open(t.Context(), root, nil); !errors.Is(err, ErrShared) {
		t.Fatal(s, err)
	}
	if s, err := Read(t.Context(), root); !errors.Is(err, ErrShared) {
		t.Fatal(s, err)
	}
	if s, err = OpenShared(t.Context(), root); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestAShareServiceLeavesOtherSpacesAlone(t *testing.T) {
	root, _ := previousStore(t)
	if s, err := OpenShared(t.Context(), root); !errors.Is(err, ErrNotShared) {
		t.Fatal(s, err)
	}
	s, err := Open(t.Context(), root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if s, err := OpenShared(t.Context(), root); !errors.Is(err, ErrNotShared) {
		t.Fatal(s, err)
	}
}
