//go:build !colabshare

package colabcmd

import "context"

// shareService is the sharing of pages on a share service. Released builds do
// not have it yet.
func (*command) shareService(context.Context, []string) (known bool, err error) { return false, nil }
