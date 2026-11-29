//go:build darwin || linux

package pty

import (
	"context"
	"errors"
	"os"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

// ServeMember takes ownership of an exact member socket under root and one
// foreground child. It invokes ready after the socket and child both exist
// and serves until an explicit close or context cancellation.
func ServeMember(ctx context.Context, root home.Root, id string, size ptyprotocol.Size, spec ports.ProcessSpec, ready func(uint32) error) error {
	if ready == nil {
		return os.ErrInvalid
	}
	member, err := startMemberProcess(ctx, root, id, size, spec)
	if err != nil {
		return err
	}
	if err := ready(uint32(member.child.Process.Pid)); err != nil {
		return errors.Join(err, member.close())
	}
	return member.serve(ctx, size)
}
