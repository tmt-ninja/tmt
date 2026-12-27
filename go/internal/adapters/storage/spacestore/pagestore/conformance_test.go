package pagestore

import (
	"fmt"
	"runtime"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pagerecord"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/spacestore"
	"github.com/tmt-ninja/tmt/go/test/colabpages/storetest"
)

func TestStore(t *testing.T)               { storetest.Run(t, storeFixture) }
func TestWhatIsBesideTheText(t *testing.T) { storetest.RunBeside(t, storeFixture) }

func storeFixture(t *testing.T) storetest.Fixture {
	root := newRoot(t)
	s := openAt(t, root)
	return storetest.Fixture{
		Store:  s,
		Reopen: func() pageowner.Store { return openAt(t, root) },
		Full: func() func() {
			max := pragma(t, s, "max_page_count")
			pragma(t, s, "max_page_count="+pragma(t, s, "page_count"))
			return func() { pragma(t, s, "max_page_count="+max) }
		},
		IsFull: spacestore.DiskRefuses,
		Older: func() {
			_, err := s.db.ExecContext(t.Context(), "DROP TABLE standing")
			must(t, err)
			must(t, s.AllowAddresses(t.Context())) // as a share service starts
		},
		Invite: func(id string) (string, string) {
			must(t, s.AllowAddresses(t.Context()))
			if id == "" { // only makes the store able to share
				return "none", "none"
			}
			address := threeAddresses()[0]
			address.Page = id
			must(t, s.MakeAddresses(t.Context(), [][32]byte{secretOf(1)}, []pagerecord.Address{address}))
			return address.ID, address.ID
		},
		End: func(guest string, writes ...func() error) []error {
			release := holdSaves(s)
			ended := make(chan error, 1)
			go func() {
				ids, err := s.EndAddresses(t.Context(), guest, "", now)
				if err == nil && (len(ids) != 1 || ids[0] != guest) {
					err = fmt.Errorf("ended %v", ids)
				}
				ended <- err
			}()
			waitForSaves(t, s, 1)
			results := make(chan error, len(writes))
			for _, write := range writes {
				go func() { results <- write() }()
			}
			waitForSaves(t, s, 1+len(writes))
			release()
			must(t, <-ended)
			var errs []error
			for range writes {
				errs = append(errs, <-results)
			}
			return errs
		},
	}
}

func holdSaves(s *Store) func() {
	started, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		s.saves.Do(&save{}, func([]*save) { close(started); <-release })
	}()
	<-started
	return func() { close(release); <-done }
}

func waitForSaves(t *testing.T, s *Store, n int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for s.saves.Waiting() != n {
		if time.Now().After(deadline) {
			t.Error("saves did not queue together")
			break
		}
		runtime.Gosched()
	}
}
