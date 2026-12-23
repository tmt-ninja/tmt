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
