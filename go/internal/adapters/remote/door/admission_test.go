package door

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

func TestNoListenerWithoutAdmission(t *testing.T) {
	if d, err := (Admission{}).Loopback(0); err == nil {
		_ = d.Close()
		t.Fatal("zero admission bound loopback")
	}
	if _, err := (Admission{}).Network(NetworkBinding{}); err != errNotAdmitted {
		t.Fatalf("zero admission reached the network binding: %v", err)
	}
	root := t.TempDir()
	if err := remotestore.SetAccess(root, false); err != nil {
		t.Fatal(err)
	}
	if _, err := Admit(root); !remoteRefusal(err, remotestore.AccessOff) {
		t.Fatalf("admitted while off: %v", err)
	}
}

func remoteRefusal(err error, code string) bool {
	refusal, ok := err.(*remoteprotocol.Error)
	return ok && refusal.Code == code
}

func TestARunningDoorEndsWhenRemoteIsNoLongerOn(t *testing.T) {
	for name, test := range map[string]struct {
		turn func(root string) error
		code string
	}{
		"off": {func(root string) error { return remotestore.SetAccess(root, false) }, remotestore.AccessOff},
		"damaged": {func(root string) error {
			return os.WriteFile(filepath.Join(root, "remote", "settings.json"), []byte("{"), 0600)
		}, remotestore.AccessDamaged},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			if err := remotestore.SetAccess(root, true); err != nil {
				t.Fatal(err)
			}
			admission, err := Admit(root)
			if err != nil {
				t.Fatal(err)
			}
			var stop atomic.Bool
			var turned time.Time
			err = admission.WhileOn(&stop, func(ctx context.Context) error {
				if err := test.turn(root); err != nil {
					return err
				}
				turned = time.Now()
				select {
				case <-ctx.Done():
				case <-time.After(20 * time.Second):
				}
				return nil
			})
			if took := time.Since(turned); !remoteRefusal(err, test.code) || !stop.Load() || took >= 5*time.Second {
				t.Fatalf("door ended with %v after %v, stop %t", err, took, stop.Load())
			}
		})
	}
}

// holdSettings keeps the settings lock, as a stuck writer would.
func holdSettings(t *testing.T, root string) (release func()) {
	t.Helper()
	file, err := os.OpenFile(filepath.Join(root, "remote", "settings.lock"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	// The door's own read holds the lock for a moment.
	for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(time.Millisecond) {
		locked, err := sys.TryLockExclusive(file)
		if locked {
			break
		}
		if err != nil || time.Now().After(deadline) {
			file.Close()
			t.Fatalf("settings lock: %v", err)
		}
	}
	t.Cleanup(func() { file.Close() })
	return func() {
		if err := file.Close(); err != nil {
			t.Error(err)
		}
	}
}

func TestBusySettingsAreNotAnAnswer(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if err := remotestore.SetAccess(root, true); err != nil {
		t.Fatal(err)
	}
	admission, err := Admit(root)
	if err != nil {
		t.Fatal(err)
	}
	release := holdSettings(t, root)
	if _, err := Admit(root); !remoteRefusal(err, remotestore.AccessUnavailable) {
		t.Fatalf("new door with busy settings: %v", err)
	}
	var stop atomic.Bool
	var held time.Time
	err = admission.WhileOn(&stop, func(ctx context.Context) error {
		wait := func(d time.Duration) bool {
			select {
			case <-ctx.Done():
				return false
			case <-time.After(d):
				return true
			}
		}
		// Two short holds: a good read in between starts the count again.
		for range 2 {
			if !wait(6 * time.Second) {
				t.Error("a passing hold ended the door")
				return nil
			}
			release()
			if !wait(3 * time.Second) {
				t.Error("the door ended after the settings were free again")
				return nil
			}
			release = holdSettings(t, root)
		}
		held = time.Now()
		if wait(20 * time.Second) {
			t.Error("a lasting hold did not end the door")
		}
		return nil
	})
	if took := time.Since(held); !remoteRefusal(err, remotestore.AccessUnavailable) || took < accessPatience-time.Second || took > accessPatience+5*time.Second {
		t.Fatalf("lasting hold ended with %v after %v", err, took)
	}
}

func TestAnOrdinaryStopIsNotARefusal(t *testing.T) {
	root := t.TempDir()
	admission, err := Admit(root)
	if err != nil {
		t.Fatal(err)
	}
	var stop atomic.Bool
	if err := admission.WhileOn(&stop, func(ctx context.Context) error {
		stop.Store(true)
		<-ctx.Done()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
