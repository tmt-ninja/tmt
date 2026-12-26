package serve

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/colabpage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// A tab that shows a page of the page store joins it on its page socket: it
// gets the page, then every change in order, its own included. See "The page
// store" in colab-v1.md.

// A tab offers this protocol if it can join.
const pageStoreProtocol = "colab-page-store-v1"

// offerPage asks a tab to join its page, once it has what was signed so far.
// A tab that has the page from a former serve also hears that there is none.
func (p *peer) offerPage(sc scope) error {
	if err := p.offerBoards(sc); err != nil {
		return err
	}
	if !p.pageStore {
		return nil
	}
	return p.send(sc, "page-ready", object{"on": p.server.owner.Pages != nil})
}

// pageJoined answers a join. A page without a store of its own has only Stored
// false, and the tab goes on with the signed updates.
type pageJoined struct {
	Stored   bool                        `json:"stored"`
	Revision uint64                      `json:"revision,omitempty"`
	Last     uint64                      `json:"last,omitempty"`
	Known    bool                        `json:"known,omitempty"`
	Page     *colabschema.PageState      `json:"page,omitempty"`
	Missed   []colabschema.AppliedChange `json:"missed,omitempty"`
	Earlier  bool                        `json:"earlier,omitempty"` // it may ask for what left the page
	// ChangeBytes is the most that a change may take in parts, for a tab that may
	// change the page. A tab sends a change whole to a serve that does not say it.
	ChangeBytes int `json:"changeBytes,omitempty"`
	// Splits says that a change may have a split, and Follows.
	Splits bool `json:"splits,omitempty"`
}

type joinedPage struct {
	page *pageowner.Page
	sub  *pageowner.Sub
}

func (p *peer) leavePage() {
	p.parts.drop()
	if p.joined.sub != nil {
		p.joined.page.Leave(p.joined.sub)
		p.joined = joinedPage{}
	}
}

func (p *peer) joinPage(ctx context.Context, f frame) error {
	from, ok := colabmodel.Decimal(f.From, true)
	if !ok || f.Writer != "" && !colabmodel.ValidGeneratedID(f.Writer) || (f.Writer == "") != (p.reader != "") || p.scope != f.scope {
		return colabstore.ErrInvalid
	}
	p.leavePage()
	none := func() error { return p.sendWhole(f.scope, "page-joined", pageJoined{}) }
	s := p.server
	if s.owner.Pages == nil {
		return none()
	}
	// The page store follows what others did to the page before this tab came.
	if _, err := s.owner.Read(ctx, f.Page); err != nil {
		return err
	}
	now := time.Now()
	owner, err := s.owner.Pages.Open(ctx, f.Page, now)
	if errors.Is(err, colabpage.ErrNoPage) || errors.Is(err, pageowner.ErrStopped) {
		return none()
	}
	if err != nil {
		return err
	}
	var joined pageowner.Joined
	if p.reader != "" {
		p.joined.sub, joined = owner.Watch(from)
	} else {
		if err = owner.Admit(ctx, p.device.ID); err != nil {
			return err
		}
		if p.joined.sub, joined, err = owner.Join(ctx, p.device.ID, p.device.Name, f.Writer, f.Fresh, from, uint64(now.UnixMilli())); err != nil {
			return err
		}
	}
	p.joined.page = owner
	answer := pageJoined{Stored: true, Revision: joined.Revision, Last: joined.Last, Known: joined.Known, Page: joined.Page, Missed: joined.Missed}
	if p.reader == "" {
		answer.Earlier, answer.ChangeBytes, answer.Splits = true, changeBytes, true
	}
	if err = p.sendWhole(f.scope, "page-joined", answer); err != nil {
		return err
	}
	sub := p.joined.sub
	// Started like the package's other workers. It ends with the connection.
	time.AfterFunc(0, func() {
		for c := range sub.Out {
			if p.sendWhole(f.scope, "page-changed", c) != nil {
				break
			}
		}
		// The page no longer sends to this tab, which has to come back.
		if !p.lanes.closed.Load() && owner.Ended(sub) {
			p.end()
		}
	})
	return nil
}

// changePage makes a tab's change. Its answer is the change itself, in order
// with everyone's, or a refusal that leaves the number free.
func (p *peer) changePage(ctx context.Context, f frame) error {
	if p.joined.sub == nil || p.scope != f.scope {
		return colabstore.ErrDenied
	}
	raw, err := p.parts.take(f.Change, f.Index, f.Count, f.Bytes, p.end)
	if err != nil || raw == nil {
		return err
	}
	if !p.server.admit() {
		return colabstore.ErrDenied
	}
	defer p.server.admitted.Done()
	c, err := pageChange(raw)
	if err != nil {
		return err
	}
	if p.device.RemoteOwner() {
		err = remoteOwnerChange(c)
	}
	if err == nil {
		_, err = p.joined.page.Change(ctx, p.joined.sub, c, p.server.attribution())
	}
	if err == nil {
		return nil
	}
	refusal, err := p.server.changeRefused(c, err)
	if errors.Is(err, errComeBack) {
		p.end() // it comes back and gets the page
		return nil
	}
	if err != nil {
		return err
	}
	return p.send(f.scope, "page-refused", refusal)
}

// pageChange reads a change. As structuredEdit does: duplicate keys were
// rejected before, and the schema takes a number only as it was written.
func pageChange(raw json.RawMessage) (c colabschema.PageChange, err error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	d.UseNumber()
	if d.Decode(&c) != nil || c.Number == 0 {
		return c, colabstore.ErrInvalid
	}
	return c, nil
}

func (s *Server) attribution() object {
	return object{"writerId": s.local.ID, "timeMs": json.Number(strconv.FormatInt(time.Now().UnixMilli(), 10))}
}

// errComeBack ends a tab's connection, which then gets the page anew.
var errComeBack = errors.New("the tab has to join again")

// changeRefused is the answer to a change that was not stored, or an error that
// ends the connection.
func (s *Server) changeRefused(c colabschema.PageChange, err error) (object, error) {
	var refused *colabschema.BlockRefused
	refusal := object{"number": number(c.Number), "code": "COLAB_UNAVAILABLE"}
	switch {
	case errors.As(err, &refused):
		refusal["code"], refusal["message"] = refused.Code, refused.Error()
	case errors.Is(err, pageowner.ErrTooOld), errors.Is(err, pageowner.ErrClosed), errors.Is(err, pageowner.ErrUnknown):
		return nil, errComeBack
	case errors.Is(err, colabstore.ErrDenied), errors.Is(err, pageowner.ErrDenied):
		return nil, colabstore.ErrDenied
	case errors.Is(err, colabschema.ErrInvalid), errors.Is(err, colabschema.ErrDelta), errors.Is(err, colabschema.ErrAttachment), errors.Is(err, pageowner.ErrOther):
		refusal["code"] = "COLAB_INVALID"
	case errors.Is(err, colabstore.ErrCapacity):
		refusal["code"] = "COLAB_CAPACITY"
	case errors.Is(err, pageowner.ErrShared):
		refusal["code"] = sharedCode
	case errors.Is(err, pageowner.ErrTopic):
		refusal["code"] = topicCode
	default:
		s.owner.Pages.Report(err)
	}
	return refusal, nil
}

type earlierAnswer struct {
	Number  string                  `json:"number"`
	Texts   []pageowner.EarlierText `json:"texts,omitzero"`
	Removed []pageowner.Removed     `json:"removed,omitzero"`
}

// earlierContent answers what a block said before, or which blocks were
// deleted. The number only tells the tab which question this answers.
func (p *peer) earlierContent(ctx context.Context, f frame) error {
	if _, ok := colabmodel.Decimal(f.Number, false); !ok || f.Block != "" && !colabmodel.ValidGeneratedID(f.Block) {
		return colabstore.ErrInvalid
	}
	if p.joined.sub == nil || p.scope != f.scope {
		return colabstore.ErrDenied
	}
	var err error
	answer, now := earlierAnswer{Number: f.Number}, uint64(time.Now().UnixMilli())
	if f.Block == "" {
		answer.Removed, err = p.joined.page.RemovedBlocks(ctx, p.joined.sub, now)
	} else {
		answer.Texts, err = p.joined.page.EarlierTexts(ctx, p.joined.sub, f.Block, now)
	}
	switch {
	case errors.Is(err, pageowner.ErrClosed):
		p.end() // it comes back and asks again
		return nil
	case errors.Is(err, pageowner.ErrDenied):
		return colabstore.ErrDenied
	case err != nil:
		p.server.owner.Pages.Report(err)
	}
	return p.sendWhole(f.scope, "page-earlier", answer)
}

// sendWhole sends one value in as many frames as it needs.
func (p *peer) sendWhole(sc scope, kind string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	p.series.Lock()
	defer p.series.Unlock()
	count := (len(raw) + chunkSize - 1) / chunkSize
	for i := range count {
		part := raw[i*chunkSize : min(len(raw), (i+1)*chunkSize)]
		if err = p.sendFrame(sc, kind, object{"index": i, "count": count, "bytes": encode(part)}); err != nil {
			return err
		}
	}
	return nil
}
