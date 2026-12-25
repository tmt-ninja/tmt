package cli

import (
	"context"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
)

// arrange decides which part brings each pane back, so that nobody finds an
// empty one where a member was: in one host for everybody the members go back to
// the panes that they had there, and a plain pane that several parts saved opens
// once.
func (e *everybody) arrange(ctx context.Context, target *templateHost) {
	e.parts = slices.Clone(e.parts)
	if target != nil {
		e.takeBack(ctx, *target)
		var own []workspace.Source
		for _, part := range e.parts {
			if part.failure == nil && part.source.Host == target.name {
				own = append(own, part.source)
			}
		}
		for i := range e.parts {
			if part := &e.parts[i]; part.source.Host != target.name {
				part.elsewhere = part.elsewhere.WithoutPlainOf(own)
			}
		}
	}
	for i := range e.parts {
		part := &e.parts[i]
		if part.source.Host != "tmux" || part.failure != nil || part.plain() {
			continue
		}
		others := make(map[string]bool)
		for j, other := range e.parts {
			for _, member := range other.members {
				others[member.ID] = others[member.ID] || i != j
			}
		}
		part.source = part.source.WithoutLeftWindows(others)
	}
}

// takeBack gives the members of other hosts to the snapshot of the target that
// has their panes.
func (e *everybody) takeBack(ctx context.Context, target templateHost) {
	fits := func(part restorePart) bool {
		document := part.source.Document
		return part.failure == nil && part.source.Host == target.name && !document.Rest && !document.RequiresConfirmation &&
			len(part.source.Holds()) != 0 && target.hasPlaces(ctx, part.source)
	}
	index := slices.IndexFunc(e.parts, fits)
	if index < 0 {
		left := slices.IndexFunc(e.left, fits)
		if left < 0 {
			return
		}
		index = len(e.parts)
		e.parts = append(e.parts, e.left[left])
	}
	own := &e.parts[index]
	places := own.source.Holds()
	for i := range e.parts {
		part := &e.parts[i]
		if i == index || part.failure != nil || part.source.Host == target.name || part.source.Document.RequiresConfirmation {
			continue
		}
		back := make(map[string]bool)
		for _, member := range part.members {
			if places[member.ID] {
				back[member.ID] = true
			}
		}
		own.source = own.source.TakeBack(part.source, back)
		part.source, part.elsewhere = part.source.Without(back, false), part.elsewhere.Without(back, false)
		part.members = part.source.Members()
	}
	if own.members = own.source.Members(); len(own.members) == 0 {
		e.parts = slices.Delete(e.parts, index, index+1)
	}
}

// hasPlaces says that the saved panes can take members back. In tmux that is so
// where the snapshot opens as a whole: on a server where it is open already,
// those panes are in use or gone. Another host keeps its panes over a restart,
// and each one is looked at before a member starts in it.
func (h templateHost) hasPlaces(ctx context.Context, saved workspace.Source) bool {
	server := saved.Document.Snapshot.Server
	if h.name != "tmux" {
		return h.SameServer(ctx, server)
	}
	if saved.Socket != h.socket {
		return false
	}
	live, err := h.liveTmux(ctx)
	return err == nil && !live.Restored() && live.Process() != server.Process
}
