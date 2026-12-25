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
		if target.name == "tmux" {
			e.takeBack(ctx, *target)
		}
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

// takeBack gives the members of other hosts to the tmux snapshot that has their
// panes. It does so only where that snapshot opens as a whole: on a server where
// it is open already, those panes are in use or gone.
func (e *everybody) takeBack(ctx context.Context, target templateHost) {
	fits := func(part restorePart) bool {
		document := part.source.Document
		return part.failure == nil && part.source.Host == "tmux" && part.source.Socket == target.socket &&
			!document.Rest && !document.RequiresConfirmation && len(part.source.Holds()) != 0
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
	live, err := target.liveTmux(ctx)
	opens := err == nil && !live.Restored() && live.Process() != own.source.Document.Snapshot.Server.Process
	places := own.source.Holds()
	for i := range e.parts {
		part := &e.parts[i]
		if !opens || i == index || part.failure != nil || part.source.Host == "tmux" || part.source.Document.RequiresConfirmation {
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
