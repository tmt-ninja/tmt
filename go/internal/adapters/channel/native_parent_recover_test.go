package channel

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// Native's recover reads the record by path and takes the lock with no look
// at the channels directory's mode (drivers/claude/channel/recovery.rs
// :32-56, read :95-112), and a home where Codex enrolled first holds that
// directory at the caller's umask (drivers/codex/record.rs :239-254). On
// such a parent a binding with no Claude record is absent, and the next
// driver is asked; it is not Claude's invalid record. The native-compatible
// build reads the parent as inspect does; the isolated build keeps refusing
// it.
//
// With a Claude record present native goes on to remove it; Go still
// requires the directory to be exactly 0700 before it unlinks and refuses.
// Native's own operation does not write a Claude record under such a parent
// (channel.rs :436), so that row holds a divergence labelled in PORTING, not
// native's answer.
func TestRecoverReadsTheNativeChannelsParent(t *testing.T) {
	const absentGeneration = "50000000-0000-4000-8000-000000000002"
	for _, row := range []struct {
		name   string
		mode   os.FileMode
		native bool
	}{
		{"private", 0o700, false},
		{"native default umask", 0o755, true},
		{"native umask 027", 0o750, true},
		{"group writable", 0o775, false},
		{"other writable", 0o757, false},
	} {
		accepted := row.mode == 0o700 || row.native && flavor.NativeCompatible
		t.Run(row.name+", no Claude record", func(t *testing.T) {
			in := fixtureEnrollment(t)
			parent := filepath.Join(in.Root.Dir, channelDirectory)
			if err := os.MkdirAll(filepath.Join(parent, codexDirectory), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(parent, row.mode); err != nil {
				t.Fatal(err)
			}
			result, err := RecoverEnrollment(t.Context(), reusedProcess(), in.Root, testBinding, absentGeneration)
			var evidence *EvidenceError
			if accepted && (err != nil || result.Recovered) {
				t.Errorf("recover = %+v, %v; want absent and no error", result, err)
			}
			if !accepted && !errors.As(err, &evidence) {
				t.Errorf("recover = %+v, %v; want the directory refused", result, err)
			}
		})
		t.Run(row.name+", a Claude record", func(t *testing.T) {
			in := fixtureEnrollment(t)
			_, record := fixtureChannelRecord(t, in)
			parent := filepath.Join(in.Root.Dir, channelDirectory)
			if err := os.Chmod(parent, row.mode); err != nil {
				t.Fatal(err)
			}
			result, err := RecoverEnrollment(t.Context(), reusedProcess(), in.Root, testBinding, record.Generation)
			_, statErr := os.Lstat(filepath.Join(parent, testBinding+".json"))
			var evidence *EvidenceError
			var refusal *RecoveryRefusal
			switch {
			case row.mode == 0o700:
				if err != nil || !result.Recovered || !errors.Is(statErr, os.ErrNotExist) {
					t.Errorf("recover = %+v, %v, record %v; want it recovered", result, err, statErr)
				}
			case accepted:
				// Go only: read, then refused before the unlinks.
				if !errors.As(err, &refusal) || !errors.Is(refusal.Cause, ErrRecoveryFailed) || result.Recovered || statErr != nil {
					t.Errorf("recover = %+v, %v, record %v; want the removal refused and the record kept", result, err, statErr)
				}
			default:
				if !errors.As(err, &evidence) || statErr != nil {
					t.Errorf("recover = %+v, %v, record %v; want the directory refused and the record kept", result, err, statErr)
				}
			}
		})
	}
}
