//go:build darwin || linux

package pty

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// terminalOwnerWait is native pty/terminal.rs PER_SOCKET for one owner ask.
const terminalOwnerWait = 500 * time.Millisecond

// TerminalOwner is native pty/terminal.rs owner: who owns live extra
// terminal id and its label, its name or "Terminal N" by its place among
// the owner's live terminals, oldest first. ok is false when no supervisor
// answers as it. Go terminals carry no name yet, so the label is always by
// place; terminal.rename and named terminals extend this one function.
func TerminalOwner(ctx context.Context, root home.Root, id string) (owner core.IdentityID, label string, ok bool) {
	if !IsAuxiliaryID(id) {
		return "", "", false
	}
	ask, cancel := context.WithTimeout(ctx, terminalOwnerWait)
	defer cancel()
	_, owner, err := askAuxiliary(ask, auxiliarySocket(root, id), id, 0)
	if err != nil || owner == "" {
		return "", "", false
	}
	place := slices.IndexFunc(ListAuxiliary(ctx, root, []core.IdentityID{owner})[owner],
		func(terminal AuxiliaryTerminal) bool { return terminal.ID == id })
	if place < 0 {
		return "", "", false
	}
	return owner, fmt.Sprintf("Terminal %d", place+1), true
}
