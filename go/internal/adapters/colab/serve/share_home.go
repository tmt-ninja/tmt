//go:build colabshare

package serve

import (
	"cmp"
	"context"
	"errors"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/shares"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
)

// bringHome takes home a page that another computer shared, from the service that
// this one took over: as a new page here. Cut off anywhere, it can be done again,
// and finds the page that the first try made. Once all is home, another try only
// deletes the copy there, so that what was written here since stays.
func (s *Server) bringHome(ctx context.Context, remote, workspace string) (object, error) {
	id := workID("share-home", s.Space(), remote)
	defer s.sharing.lock(id)()
	list, err := shares.Read(s.root)
	if err != nil {
		return nil, err
	}
	w, err := list.Find(workspace)
	if err = cmp.Or(err, w.Ready()); err != nil {
		return nil, err
	}
	p := shares.Page{ID: id, Workspace: w.Name, Remote: remote, State: shares.AtHome}
	mine := func(x shares.Page) bool { return x.Remote == remote && x.ID != p.ID }
	if slices.ContainsFunc(slices.Concat(list.Pages, list.Unconfirmed), mine) {
		return nil, shares.ErrShared // tmt colab share stop takes that one home
	}
	if len(list.Earlier(p.ID)) == 0 {
		last, err := endForGood(ctx, w, p)
		if err != nil {
			return nil, err
		}
		home, files, err := s.fetch(ctx, w, p, last)
		if err != nil {
			return nil, err
		}
		if err = s.homeAsNew(ctx, &p, home, files); err != nil {
			return nil, err
		}
		if err = s.leaveThere(ctx, p); err != nil {
			return nil, err
		}
	}
	out := object{"saved": p.ID}
	home, err := s.endEarlier(ctx, p.ID)
	if home != nil && len(home.Comments) > 0 {
		out["comments"] = home.Comments
	}
	if errors.Is(err, errUndeleted) {
		out["undeleted"], err = true, nil
	}
	return out, err
}

// homeAsNew stores the shared text in a page of its own. The comments stand at its
// end, or in pages of their own where a new page does not take both. The shared
// page is closed, so another try decides the same.
func (s *Server) homeAsNew(ctx context.Context, p *shares.Page, home *shares.Home, files bringing) error {
	comments, err := commentsAsBlocks(p.Remote, home.Threads)
	if err != nil {
		return err
	}
	if len(home.Files) == 0 {
		files = nil
	}
	content, err := s.homeContent(emptyPage(), home, comments)
	if err == nil {
		_, err = s.owner.NewContent(ctx, content)
	}
	if err == nil {
		_, err = s.newHome(ctx, "share-home", p.Remote, home, comments, files)
		return err
	}
	// A computer that is too busy to tell says nothing about the size.
	if !doesNotFit(err) && !errors.Is(err, colabdecoder.ErrInvalidOutput) {
		return err
	}
	if _, err = s.newHome(ctx, "share-home", p.Remote, home, nil, files); err != nil {
		return err
	}
	return s.commentsHome(ctx, p, home, comments)
}
