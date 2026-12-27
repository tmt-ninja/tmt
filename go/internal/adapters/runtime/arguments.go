package runtime

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// Arguments reads the command line and the folder of exactly this process. It
// reports false when it cannot, or when the process is another one by then.
func (o Observer) Arguments(ctx context.Context, expected Incarnation) (argv []string, folder string, ok bool) {
	same := func() bool {
		seen, err := o.Observe(ctx, expected.PID)
		if err != nil || !expected.Valid() || seen.State != Alive && seen.State != Suspended {
			return false
		}
		return seen.Incarnation.PID == expected.PID && seen.Incarnation.Valid() && seen.Incarnation.Same(expected)
	}
	if !same() {
		return nil, "", false
	}
	argv, status := sys.ProcessArgv(expected.PID)
	folder, _ = sys.ProcessCwd(expected.PID)
	if status != sys.ArgsRead || !same() {
		return nil, "", false
	}
	return argv, folder, true
}

// Folder is where a process works now. It is advice, never proof.
func Folder(pid int) (string, bool) { return sys.ProcessCwd(pid) }
