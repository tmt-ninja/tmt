package control

import (
	"bufio"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"net"
	"os"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/pairing"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

func (s *Server) link(code string, automatic bool) string {
	fragment := strings.ReplaceAll(code, "-", "")
	if automatic {
		fragment = "auto=" + fragment
	}
	return s.cfg.Origin + "/remote/pair#" + fragment
}
func (s *Server) openOffer(target *string) (pairing.OwnerOffer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return pairing.OwnerOffer{}, notRunning()
	}
	return s.cfg.Pairing.Open(target)
}

func (s *Server) automatic(c net.Conn, d document) {
	target := d.text("target")
	if !d.only("op", "target") || target == "" || s.cfg.ValidTarget == nil || !s.cfg.ValidTarget(target) {
		respond(c, nil, invalid())
		return
	}
	offer, err := s.openOffer(&target)
	if errors.Is(err, pairing.ErrManualOpen) {
		err = remoteprotocol.NewError("REMOTE_PAIRING_BUSY", err.Error())
	}
	if err != nil {
		respond(c, nil, err)
		return
	}
	link := s.link(remoteprotocol.PairingCodeText(offer.Code), true)
	if respond(c, row{"offerId": offer.ID, "expiresAtMs": offer.ExpiresAtMs, "link": link}, nil) != nil {
		s.cfg.Pairing.CancelAutomatic(offer.ID)
	}
}

func eventLine(e pairing.Event) row {
	if e.End == "" {
		return row{"event": "candidate", "kind": e.Kind, "origin": e.Origin, "name": e.Name, "words": e.Words}
	}
	v := row{"event": "ended", "reason": e.End}
	if e.ClientID != "" {
		v["clientId"] = e.ClientID
	}
	if e.MemberID != "" {
		v["memberId"] = e.MemberID
	}
	if e.Message != "" {
		v["message"] = e.Message
	}
	return v
}
func ownerAnswer(answer document) (remoteprotocol.OwnerPolicy, bool) {
	var policy remoteprotocol.OwnerPolicy
	if answer.text("op") != "confirm" {
		return policy, false
	}
	if answer.only("op") {
		return policy, true
	}
	raw := answer["policy"]
	if !answer.only("op", "policy") || raw.Kind() != '{' || json.Unmarshal(raw, &policy, json.RejectUnknownMembers(true)) != nil {
		return policy, false
	}
	// JSON null is not a boolean, even for the two defaulted fields.
	var fields document
	if json.Unmarshal(raw, &fields) != nil || fields["talk"].Kind() == 'n' || fields["hold"].Kind() == 'n' {
		return policy, false
	}
	return policy, true
}

// Finish the owner stream even after a half-close or shutdown. Cancel
// synchronously ends the matching offer. A replacement already ended it.
func (s *Server) cancelManual(c net.Conn, o pairing.OwnerOffer) {
	s.cfg.Pairing.Cancel(o.ID)
	for e := range o.Events {
		if e.End != "" {
			respond(c, eventLine(e), nil)
			return
		}
	}
}

func (s *Server) manual(ctx context.Context, c net.Conn, r *bufio.Reader) {
	p := s.cfg.Pairing
	offer, err := s.openOffer(nil)
	if err != nil {
		respond(c, nil, err)
		return
	}
	code := remoteprotocol.PairingCodeText(offer.Code)
	descriptor := p.OfferedDescriptor(offer, s.cfg.Origin+s.cfg.Prefix)
	if respond(c, row{"event": "offer", "ownerPolicyVersion": remoteprotocol.OwnerPolicyVersion, "link": s.link(code, false), "code": code, "descriptor": descriptor, "expiresAtMs": offer.ExpiresAtMs}, nil) != nil {
		p.Cancel(offer.ID)
		return
	}
	// A bounded read turn lets owner events and expiry advance with a silent
	// client. Preserve a fragmented answer across turns.
	var partial []byte
	for {
		p.Expire()
		select {
		case e, ok := <-offer.Events:
			if !ok {
				return
			}
			if respond(c, eventLine(e), nil) != nil {
				p.Cancel(offer.ID)
				return
			}
			if e.End != "" {
				return
			}
		default:
		}
		if c.SetReadDeadline(time.Now().Add(50*time.Millisecond)) != nil {
			s.cancelManual(c, offer)
			return
		}
		chunk, err := r.ReadSlice('\n')
		partial = append(partial, chunk...)
		if len(partial) > LineBytes+1 {
			s.cancelManual(c, offer)
			return
		}
		if errors.Is(err, os.ErrDeadlineExceeded) {
			continue
		}
		var answer document
		if err != nil || !jsontext.Value(partial).IsValid() {
			s.cancelManual(c, offer)
			return
		}
		partialLine := partial
		partial = nil
		if json.Unmarshal(partialLine, &answer) != nil {
			p.Refuse(offer.ID)
			continue
		}
		if policy, ok := ownerAnswer(answer); ok {
			p.Confirm(ctx, offer.ID, policy)
		} else {
			p.Refuse(offer.ID)
		}
	}
}
