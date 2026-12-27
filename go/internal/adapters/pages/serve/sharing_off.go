//go:build !colabshare

package serve

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

// Released builds do not share pages yet.
const sharingBuilt = false

func (*Server) sharingRequest(context.Context, string, string, []byte) (object, error) {
	return nil, colabstore.ErrInvalid
}

func (*Server) sharingCommand(context.Context, []byte) (any, error) {
	return nil, colabstore.ErrInvalid
}
