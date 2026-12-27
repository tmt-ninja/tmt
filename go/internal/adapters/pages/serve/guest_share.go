package serve

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/colabpage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

// The owner's side of a guest: who the page is shared with, the invite and the
// end of it. Remote makes the invitation and knows the person's sign-in. The
// grant on the page is Colab's, and without it the sign-in opens nothing.

const guestRevokePoll = 30 * time.Second

func (s *Server) applyGuest(ctx context.Context, operation, id, page string, payload []byte) (object, error) {
	var in struct {
		Name   string `json:"name"`
		Member string `json:"memberId"`
	}
	if strict(payload, &in) != nil {
		return nil, colabstore.ErrInvalid
	}
	out := object{"operationId": operation}
	switch id {
	case "guest.read":
		if in.Name != "" || in.Member != "" {
			return nil, colabstore.ErrInvalid
		}
	case "guest.invite":
		if in.Member != "" {
			return nil, colabstore.ErrInvalid
		}
		url, err := s.inviteGuest(ctx, page, strings.TrimSpace(in.Name))
		if err != nil {
			return nil, err
		}
		out["url"] = url
	case "guest.remove":
		if in.Name != "" || !colabmodel.ValidGeneratedID(in.Member) {
			return nil, colabstore.ErrInvalid
		}
		// Asked twice, it is removed once.
		if err := s.removeGuest(ctx, page, in.Member); err != nil && !(errors.Is(err, colabpage.ErrDenied) && s.wasGuest(ctx, page, in.Member)) {
			return nil, err
		}
	}
	view, err := s.guestView(ctx, page)
	out["guest"] = view
	return out, err
}

// guestView is what the owner sees of a page's guest.
func (s *Server) guestView(ctx context.Context, page string) (object, error) {
	view := object{"person": nil, "cleaning": false}
	if !s.isHub() {
		view["unavailable"] = "not-a-hub"
		return view, nil
	}
	v, err := s.owner.Read(ctx, page)
	if err != nil {
		return nil, err
	}
	list, err := s.owner.Pages.Local.Guests(ctx)
	if err != nil {
		return nil, err
	}
	meta, _ := v.Content["meta"].(object)
	if meta["pageType"] != "blocks" {
		view["unavailable"] = "blocks-only"
	} else if meta["board"] != nil {
		view["unavailable"] = "board"
	}
	for _, g := range list {
		switch {
		case g.Removed != 0:
			if g.Page == page && g.Revoked == 0 {
				view["cleaning"] = true
			}
		case g.Page != page:
			view["unavailable"] = "other-page"
		default:
			person := object{"id": g.Member, "name": g.Name, "state": "invited", "expiresAt": g.Expires}
			if g.Joined != 0 {
				person["state"] = "joined"
				delete(person, "expiresAt")
			}
			view["person"] = person
		}
	}
	return view, nil
}

func (s *Server) wasGuest(ctx context.Context, page, member string) bool {
	list, err := s.owner.Pages.Local.Guests(ctx)
	return err == nil && slices.ContainsFunc(list, func(g pagestore.Guest) bool { return g.Member == member && g.Page == page })
}

// inviteGuest returns the link. It is in no other answer and is stored nowhere.
func (s *Server) inviteGuest(ctx context.Context, page, name string) (string, error) {
	view, err := s.guestView(ctx, page)
	if err != nil {
		return "", err
	}
	switch {
	case view["unavailable"] == "not-a-hub":
		return "", colabstore.ErrDenied
	case view["person"] != nil || view["unavailable"] == "other-page":
		return "", pagestore.ErrGuestTaken
	case view["unavailable"] == "board":
		return "", errBoardPage
	case view["unavailable"] != nil, !remoteprotocol.ValidDeviceName(name), strings.HasPrefix(name, "-"):
		return "", colabstore.ErrInvalid
	}
	var invite struct {
		InviteID, MemberID, URL string
		ExpiresAtMs             uint64
	}
	if err = s.remote(ctx).query(&invite, "members", "invite", name, "--role", "user", "--json"); err != nil {
		return "", err
	}
	if !colabmodel.ValidGeneratedID(invite.MemberID) || !strings.HasPrefix(invite.URL, "https://") {
		return "", errors.New("Remote's invitation could not be read")
	}
	s.writer.Lock() // nobody archives the page as an empty one meanwhile
	err = s.owner.Pages.Local.InviteGuest(ctx, pagestore.Guest{Member: invite.MemberID, Page: page, Name: name, Invite: invite.InviteID, Expires: invite.ExpiresAtMs, Invited: uint64(time.Now().UnixMilli())})
	s.writer.Unlock()
	if err != nil {
		// Without the grant the invitation opens nothing. Leave none behind.
		s.revokeMember(context.WithoutCancel(ctx), invite.MemberID)
		return "", err
	}
	return invite.URL, nil
}

func (s *Server) remote(ctx context.Context) remote {
	return remote{s.core, func() bool { return ctx.Err() != nil }, time.Now().Add(20 * time.Second)}
}

// revokeMember reports whether Remote knows the person no more.
func (s *Server) revokeMember(ctx context.Context, member string) bool {
	type person struct {
		MemberID    string
		RevokedAtMs *uint64
	}
	var answer struct{ Member person }
	if s.remote(ctx).query(&answer, "members", "revoke", member, "--json") == nil && answer.Member.MemberID == member && answer.Member.RevokedAtMs != nil {
		return true
	}
	// The answer may have been lost, or Remote was set up anew.
	for cursor := ""; ; {
		var list struct {
			Members    []person
			NextCursor *string
		}
		args := []string{"members", "--json"}
		if cursor != "" {
			args = append(args, "--cursor", cursor)
		}
		if s.remote(ctx).query(&list, args...) != nil || list.Members == nil {
			return false
		}
		if i := slices.IndexFunc(list.Members, func(p person) bool { return p.MemberID == member }); i >= 0 {
			return list.Members[i].RevokedAtMs != nil
		}
		if list.NextCursor == nil || *list.NextCursor == cursor {
			return true
		}
		cursor = *list.NextCursor
	}
}

// revokeGuests tells Remote of the removals that it has not confirmed.
func (s *Server) revokeGuests(ctx context.Context) {
	list, err := s.owner.Pages.Local.Guests(ctx)
	if err != nil {
		return
	}
	for _, g := range list {
		if g.Removed != 0 && g.Revoked == 0 && s.revokeMember(ctx, g.Member) {
			_ = s.owner.Pages.Local.GuestRevoked(ctx, g.Member, uint64(time.Now().UnixMilli())) // or the next round does
		}
	}
}

func (s *Server) guestRevokeLoop(ctx context.Context) func() {
	done := make(chan struct{})
	if !s.isHub() {
		close(done)
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	time.AfterFunc(0, func() {
		defer close(done)
		ticker := time.NewTicker(guestRevokePoll)
		defer ticker.Stop()
		for {
			s.revokeGuests(ctx)
			select {
			case <-ctx.Done():
				return
			case <-s.closed:
				return
			case <-s.guestGone:
			case <-ticker.C:
			}
		}
	})
	return func() { cancel(); <-done }
}
