package runtime

import (
	"errors"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Native tells a child whose row cannot be read from one whose row names
// another parent: the built-in host's verify_pair (host/pty.rs :382-396)
// says "the pane ancestry is unverified" when the chain cannot be built,
// which includes a pane process that is gone, and "the supervisor is not
// the pane process owner" only for a chain that was built.
func TestIsProcessParentTellsAnUnreadableChildFromAnotherParent(t *testing.T) {
	for _, tc := range []struct {
		name       string
		reply      ports.Bounded
		owned      bool
		unreadable bool
	}{
		{name: "the parent", reply: ports.Bounded{Stdout: []byte("  41   7\n")}, owned: true},
		{name: "another parent", reply: ports.Bounded{Stdout: []byte("  41   9\n")}},
		{name: "no such process", reply: ports.Bounded{ExitCode: 1}, unreadable: true},
		{name: "a row that does not parse", reply: ports.Bounded{Stdout: []byte("41\n")}, unreadable: true},
		{name: "another process's row", reply: ports.Bounded{Stdout: []byte("  42   7\n")}, unreadable: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := Observer{Process: ancestryRunner(func(ports.ProcessSpec) ports.Bounded { return tc.reply })}
			owned, err := o.IsProcessParent(t.Context(), 41, 7)
			if owned != tc.owned || errors.Is(err, ErrProcessRowUnreadable) != tc.unreadable || (err != nil) != tc.unreadable {
				t.Errorf("owned = %t, err = %v; want owned %t, unreadable %t", owned, err, tc.owned, tc.unreadable)
			}
		})
	}
}
