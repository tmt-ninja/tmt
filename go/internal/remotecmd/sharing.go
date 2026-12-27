//go:build colabshare

package remotecmd

import (
	"context"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/shares"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/door"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/line"
)

// holdLine holds the one line to the hosted service for as long as the door is
// open. It goes out only and lets nothing in.
func holdLine(ctx context.Context, root string) (state func() line.State, end func()) {
	sharing := line.New(func() (line.Target, error) { return sharingTarget(root) })
	return sharing.State, door.Beside(ctx, sharing.Run)
}

// sharingTarget returns the hosted service that a page's share goes to: the
// default one, or the only hosted one. Every page has the same single line.
func sharingTarget(root string) (line.Target, error) {
	list, err := shares.Read(root)
	if err != nil {
		return line.Target{}, err
	}
	hosted := slices.DeleteFunc(slices.Clone(list.List), func(w shares.Workspace) bool { return !w.Hosted })
	i := slices.IndexFunc(hosted, func(w shares.Workspace) bool { return w.Name == list.Default })
	if i < 0 && len(hosted) == 1 {
		i = 0
	}
	if i < 0 {
		return line.Target{}, line.ErrNone
	}
	w := hosted[i]
	// Until setup is through, nobody can say who else would get the secrets, and a
	// service of another computer is not this one's before it took this one.
	if w.Ready() != nil || w.Takes || w.Closed || w.Registration == 0 || w.Access == nil || !w.Access.Proven || !strings.HasPrefix(w.Address, "https://") {
		return line.Target{}, line.ErrNone
	}
	return line.Target{
		Address: w.Address, Owner: w.Key, Registration: w.Registration,
		Client: w.Access.Client, Secret: w.Access.Secret,
	}, nil
}
