//go:build !colabshare

package remotecmd

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/line"
)

// Released builds do not share pages online yet, so they open no line to a
// hosted service, also when one is set up on this computer.
func holdLine(context.Context, string) (state func() line.State, end func()) {
	return func() line.State { return line.None }, func() {}
}
