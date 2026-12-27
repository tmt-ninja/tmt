package serve

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pagedecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pagecheck"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/spacestore"
	"github.com/tmt-ninja/tmt/go/internal/pagemodel"
	"github.com/tmt-ninja/tmt/go/internal/pageschema"
	"log"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"
)

func digest(raw []byte) string { sum := sha256.Sum256(raw); return encode(sum[:]) }

func (p *peer) saveResult(f frame, out *spacestore.Outcome) object {
	op := f.Operation
	result := object{"operationId": op, "state": "absent"}
	if out != nil {
		result["state"] = out.Status
		if out.Revision != "" {
			result["revision"] = out.Revision
		}
		if p.commitPosition && (f.Type == "blocks" || f.Type == "savestatus") && out.Status == "committed" && out.Position != nil {
			result["appliedThrough"] = object{"streamId": out.Key.StreamID, "seq": out.Position.Seq}
		}
		if out.Code != "" {
			result["code"] = out.Code
		}
	}
	return result
}

type pendingSave struct {
	scope
	entries []object // nil except for createBatch, append-only under gate
}

func (save pendingSave) result(op string) object {
	result := object{"operationId": op, "state": "pending"}
	if save.entries != nil {
		result["state"] = "running"
		result["entries"] = save.entries
		result["nextIndex"] = len(save.entries)
	}
	return result
}

func (p *peer) saveStatus(ctx context.Context, f frame) error {
	s := p.server
	if !pagemodel.ValidGeneratedID(f.Operation) {
		return spacestore.ErrInvalid
	}
	s.gate.Lock()
	sc, pending := s.pending[f.Operation]
	s.gate.Unlock()
	if pending && sc.scope == f.scope {
		return p.send(f.scope, "saveresult", sc.result(f.Operation))
	}
	out, err := s.owner.Store.Recorded(ctx, f.Space, f.Page, f.Epoch, s.local.ID, f.Operation)
	if err != nil {
		return err
	}
	result := p.saveResult(f, out)
	if out != nil && out.Batch != nil {
		entries := batchEntries(f, out)
		result["entries"], result["nextIndex"] = entries, len(entries)
		return p.send(f.scope, "saveresult", result)
	}
	child := childID(f.Space, f.Operation)
	catalog, err := s.Catalog(ctx)
	if err != nil {
		return err
	}
	for _, row := range catalog.Pages {
		if row.ID == child {
			result["childPage"] = child
			break
		}
	}
	return p.send(f.scope, "saveresult", result)
}

// validSource is what the serve asks of any HTML a browser sends as a page's
// source, before the decoder checks it.
func validSource(raw []byte) bool { return utf8.Valid(raw) && len(raw) <= 2<<20 }

func (p *peer) save(ctx context.Context, f frame, raw []byte) error {
	if base, ok := pagemodel.Binary(f.BaseHash, sha256.Size); !ok || len(base) != sha256.Size {
		return spacestore.ErrInvalid
	}
	if !validSource(raw) || digest(raw) != f.SourceHash {
		return spacestore.ErrInvalid
	}
	edit := pagedecoder.ContentEdit{Source: string(raw)}
	if f.Attachments != nil {
		change, err := pagemodel.ParseDocumentAttachmentChange(f.Attachments)
		if err != nil || change.Validate(sha256.Sum256(raw)) != nil {
			return spacestore.ErrInvalid
		}
		edit.Attachments = &change
	}
	return p.publish(ctx, f, edit)
}

// Browser saves and structured mutations use the same owner writer, durable
// operation lookup, drain admission and final device check.
func (p *peer) publish(ctx context.Context, f frame, edit pagedecoder.ContentEdit) error {
	if !pagemodel.ValidGeneratedID(f.Operation) {
		return spacestore.ErrInvalid
	}
	s := p.server
	send := func(result object) error { return p.send(f.scope, f.Type+"result", result) }
	s.gate.Lock()
	if s.draining {
		s.gate.Unlock()
		return spacestore.ErrDenied
	}
	if sc, pending := s.pending[f.Operation]; pending {
		s.gate.Unlock()
		if sc.scope != f.scope {
			return spacestore.ErrConflict
		}
		return send(sc.result(f.Operation))
	}
	pending := pendingSave{scope: f.scope}
	if f.Type == "work" && f.Action == "subpage.createBatch" {
		pending.entries = []object{}
	}
	s.pending[f.Operation] = pending
	s.admitted.Add(1)
	s.gate.Unlock()
	defer s.admitted.Done()
	// A terminal reply can be observed while broadcast or combining is still
	// running. Stop masking the recorded outcome before sending that reply.
	// On failure without a reply, release only our own pending entry.
	finish := sync.OnceFunc(func() {
		s.gate.Lock()
		delete(s.pending, f.Operation)
		s.gate.Unlock()
	})
	defer finish()
	reply := func(result object) error {
		finish()
		return send(result)
	}
	if concernsOnePage(f) {
		return p.publishPage(ctx, f, edit, reply)
	}
	if f.Type == "metadata" && f.Action == "template.set" {
		// The command line takes this lock before it asks for a write, so it
		// comes before the write lock here too. It is held until the commit.
		lock, err := spacestore.AcquireTemplateLock(ctx, s.root)
		if err != nil {
			return reply(object{"operationId": f.Operation, "state": "rejected", "code": contentCode(err)})
		}
		defer lock.Close()
		epoch, _ := pagemodel.Decimal(f.Epoch, false)
		if err := s.owner.Store.AdmitDevice(ctx, s.owner.Key, p.device, f.Page, epoch); err != nil {
			return err
		}
		// An edit that is already recorded gets its outcome below, whoever has
		// the name now.
		old, err := s.owner.Store.Recorded(ctx, f.Space, f.Page, f.Epoch, s.local.ID, f.Operation)
		if err != nil {
			return err
		}
		if old == nil {
			name, _ := edit.Structured["body"].(object)["name"].(string)
			if err := templateNameFree(ctx, s.owner, f.Page, name); err != nil {
				return reply(object{"operationId": f.Operation, "state": "rejected", "code": contentCode(err)})
			}
		}
	}
	s.writer.Lock()
	defer s.writer.Unlock()
	if f.Type == "work" && (f.Action == "subpage.createBatch" || f.Action == "subpage.create") {
		return p.createSubpages(ctx, f, edit.Structured["body"].(object), reply)
	}
	return p.publishLocked(ctx, f, edit, reply)
}

// concernsOnePage names the edits that neither read nor change anything but
// their own page. page.set looks for its team on every page, template.clear
// changes the settings, template.set compares the names of all templates, and
// the sub-page actions follow the links.
func concernsOnePage(f frame) bool {
	switch f.Type {
	case "save", "blocks":
		return true
	case "metadata":
		return f.Action != "page.set" && f.Action != "template.clear" && f.Action != "template.set"
	case "work":
		return f.Action == "summary.set" || f.Action == "summary.clear"
	}
	return false
}

// publishPage prepares an edit of one page while other pages are written, and
// takes the write lock to commit it. If anything else changed the page in
// between, the edit is prepared once more, now under the write lock.
func (p *peer) publishPage(ctx context.Context, f frame, edit pagedecoder.ContentEdit, reply func(object) error) error {
	s := p.server
	defer s.edits.lock(f.Page)()
	e, err := p.prepareEdit(ctx, f, edit, reply)
	if e == nil {
		return err
	}
	s.writer.Lock()
	defer s.writer.Unlock()
	resume := s.pause(f.Page)
	defer resume()
	defer s.combineAfter(ctx, f, e)
	s.hub.Lock()
	if revision, err := s.owner.Store.PageRevision(ctx, s.owner.Key, f.Page); err != nil || revision != e.pub.Manifest().BaseRevision || s.unwritten(f.Page) {
		s.hub.Unlock()
		return p.publishLocked(ctx, f, edit, reply)
	}
	defer s.hub.Unlock()
	return p.commitEdit(ctx, f, e, reply)
}

// preparedEdit is a signed edit of the page as view shows it.
type preparedEdit struct {
	edit      pagedecoder.ContentEdit
	view      *page.View
	pub       *page.Publication
	merged    bool
	removed   TemplateRow // the template mark this edit clears
	committed bool
}

// contentCode names why the owner refused a page's content.
func contentCode(err error) string {
	var refused templateRefused
	switch {
	case errors.As(err, &refused):
		return refused.Error()
	case errors.Is(err, spacestore.ErrSpaceFull):
		return spaceFull
	case errors.Is(err, spacestore.ErrCapacity):
		return "COLAB_CAPACITY"
	case errors.Is(err, page.ErrTeamTaken):
		return "COLAB_TEAM_TAKEN"
	case errors.Is(err, pageowner.ErrShared):
		return sharedCode
	case errors.Is(err, pageowner.ErrTopic):
		return topicCode
	case errors.Is(err, pagedecoder.ErrInvalidInput), errors.Is(err, page.ErrInvalid), errors.Is(err, pageschema.ErrInvalid):
		return "COLAB_INVALID"
	}
	return "COLAB_UNAVAILABLE"
}

// wholeText writes all of a page, as its owner has it.
func (s *Server) wholeText(ctx context.Context, v *page.View, content object) (*page.Publication, error) {
	return s.owner.PrepareContent(ctx, v, s.local, pagemodel.NewGeneratedID(), pagedecoder.ContentEdit{Structured: object{"kind": "content", "action": "page.write-back", "body": content}})
}

// publishLocked requires the write lock.
func (p *peer) publishLocked(ctx context.Context, f frame, edit pagedecoder.ContentEdit, reply func(object) error) error {
	defer p.server.pause(f.Page)()
	e, err := p.prepareEdit(ctx, f, edit, reply)
	if e == nil {
		return err
	}
	s := p.server
	if e.removed.ID != "" {
		// Apply the settings change after releasing the broadcast lock. A
		// failure leaves a gone default and cannot undo a durable commit.
		defer func() {
			if e.committed {
				_, _ = SetDefaultTemplate(ctx, s.root, e.removed, true)
			}
		}()
	}
	if team := GivesTeam(e.view, e.edit.Structured); team != "" {
		defer func() {
			if e.committed {
				s.takeAgents(newSquad{f.Page, team})
			}
		}()
	}
	defer s.combineAfter(ctx, f, e)
	s.hub.Lock()
	defer s.hub.Unlock()
	return p.commitEdit(ctx, f, e, reply)
}

// prepareEdit signs the edit against the page as it is now. Without one it has
// answered the request already, or failed.
func (p *peer) prepareEdit(ctx context.Context, f frame, edit pagedecoder.ContentEdit, reply func(object) error) (*preparedEdit, error) {
	s := p.server
	answer := func(result object) (*preparedEdit, error) { return nil, reply(result) }
	reject := func(code string) (*preparedEdit, error) {
		return answer(object{"operationId": f.Operation, "state": "rejected", "code": code})
	}
	epoch, _ := pagemodel.Decimal(f.Epoch, false)
	if err := s.owner.Store.AdmitDevice(ctx, s.owner.Key, p.device, f.Page, epoch); err != nil {
		return nil, err
	}
	// The tab opens the page again under the new key and sends its edit again.
	if changed, err := s.owner.FreshKey(ctx, f.Page); err != nil {
		log.Printf("colab: %v", err)
		return reject("COLAB_UNAVAILABLE")
	} else if changed {
		return nil, spacestore.ErrStaleEpoch
	}
	old, err := s.owner.Store.Recorded(ctx, f.Space, f.Page, f.Epoch, s.local.ID, f.Operation)
	if err != nil {
		return nil, err
	}
	if old != nil {
		return answer(p.saveResult(f, old))
	}
	view, err := s.owner.Read(ctx, f.Page)
	if err != nil {
		return nil, err
	}
	if f.Type == "work" && f.Action == "subpage.attach" {
		child, _ := edit.Structured["body"].(object)["pageId"].(string)
		graph, err := s.workGraph(ctx)
		if err != nil {
			return nil, err
		}
		if refused := graph.attachRefusal(f.Page, child, false); refused != nil {
			return answer(p.linkRejected(f, refused))
		}
	}
	merged := false
	if f.Type == "save" {
		source, ok := view.Content["html"].(string)
		if !ok {
			return reject("COLAB_STALE_BASE")
		}
		if digest([]byte(source)) != f.BaseHash {
			if len(f.Hunks) == 0 {
				return reject("COLAB_STALE_BASE")
			}
			next, conflicts := mergeHunks(source, f.Hunks)
			if len(conflicts) > 0 {
				return answer(object{"operationId": f.Operation, "state": "rejected", "code": "COLAB_PATCH_CONFLICT", "conflicts": conflicts})
			}
			if len(next) > 2<<20 {
				return reject("COLAB_INVALID")
			}
			edit.Source, merged = next, true
		}
	} else {
		if f.Type == "metadata" && f.Expected != view.Revision && !s.onlyTyped(f, view.Revision) {
			return reject("COLAB_STALE_BASE")
		}
		body := edit.Structured["body"].(object)
		if f.Action == "html.checkbox" {
			source, ok := view.Content["html"].(string)
			meta, _ := view.Content["meta"].(object)
			if !ok || meta["pageType"] != nil {
				return reject("COLAB_INVALID")
			}
			index, err := body["input"].(json.Number).Int64()
			if err != nil {
				return reject("COLAB_INVALID")
			}
			next, ok := pagecheck.SetCheckbox(source, int(index), body["checked"].(bool))
			if !ok {
				return reject("COLAB_INVALID")
			}
			edit = pagedecoder.ContentEdit{Source: next}
		} else {
			if err := s.resolveSelection(ctx, f.Action, body); err != nil {
				return reject(err.Error())
			}
			if f.Action == "template.set" {
				var description *string
				if words, ok := body["description"].(string); ok {
					description = &words
				}
				name, _ := body["name"].(string)
				mark, err := templateMark(view, name, description)
				if err != nil {
					return reject(contentCode(err))
				}
				if current, err := view.Template(); err == nil && current.Name == name && current.Description == mark["description"] {
					return answer(object{"operationId": f.Operation, "state": "unchanged", "revision": view.Revision})
				}
				edit.Structured["body"] = mark
			}
			attribute(edit.Structured, s.local.ID)
		}
	}
	if f.Type == "blocks" {
		edit.Receipt = &pageschema.BlockReceipt{}
	}
	var removed TemplateRow
	if f.Action == "template.clear" {
		mark, err := view.Template()
		if err != nil {
			return reject("COLAB_TEMPLATE_UNKNOWN")
		}
		removed = TemplateRow{ID: f.Page, Name: mark.Name}
	}
	pub, err := s.owner.PrepareContent(ctx, view, s.local, f.Operation, edit)
	if err != nil {
		return reject(contentCode(err))
	}
	if pub == nil {
		result := object{"operationId": f.Operation, "state": "unchanged", "revision": view.Revision}
		if edit.Receipt != nil {
			result["receipt"] = edit.Receipt
		}
		return answer(result)
	}
	return &preparedEdit{edit: edit, view: view, pub: pub, merged: merged, removed: removed}, nil
}

// commitEdit requires the write and broadcast locks.
func (p *peer) commitEdit(ctx context.Context, f frame, e *preparedEdit, reply func(object) error) error {
	s := p.server
	if p.device.MemberID != "" {
		if err := p.admitFrame(ctx, f); err != nil {
			return err
		}
	}
	epoch, _ := pagemodel.Decimal(f.Epoch, false)
	if err := s.owner.Store.AdmitDevice(ctx, s.owner.Key, p.device, f.Page, epoch); err != nil {
		return err
	}
	var data []byte
	var accepted spacestore.Accepted
	var err error
	if f.batch != nil {
		data, accepted, err = s.owner.CommitBatch(ctx, e.pub, *f.batch)
	} else {
		data, accepted, err = s.owner.Commit(ctx, e.pub)
	}
	if err != nil {
		return err
	}
	var out spacestore.Outcome
	if json.Unmarshal(data, &out) != nil {
		return spacestore.ErrInvalid
	}
	result := p.saveResult(f, &out)
	if e.merged && out.Status == "committed" {
		result["merged"], result["sourceSha256"] = true, digest([]byte(e.edit.Source))
	}
	if e.edit.Receipt != nil && out.Status == "committed" {
		result["receipt"] = e.edit.Receipt
	}
	if accepted != spacestore.New || out.Status != "committed" {
		return reply(result)
	}
	e.committed = true
	if f.Action == "page.convert" { // from here on it is a page of blocks
		defer func() {
			for q := range s.peers {
				if q.scope == f.scope && q.subscribed && q.offerPage(f.scope) != nil {
					q.conn.CloseNow()
				}
			}
		}()
	}
	// The next CLI edit can start as soon as the browser sees a save's receipt.
	combined := func() {}
	if f.Type == "save" {
		combined = s.combineHeld(ctx, f.Page)
	}
	err = reply(result)
	s.announce(ctx, e.pub)
	combined()
	return err
}

// combineAfter runs once the edit's caller has released the hub. While someone
// types, neither their receipt nor an open tab waits for it.
func (s *Server) combineAfter(ctx context.Context, f frame, e *preparedEdit) {
	if e.committed && f.Type != "save" {
		s.combineTails(ctx, f.Page)
	}
}

// announce sends a committed publication to the page's open tabs. Its updates
// come from the publication itself, so combining may drop the stored ones first.
func (s *Server) announce(ctx context.Context, p *page.Publication) {
	m := p.Manifest()
	updates, writer, err := p.Updates()
	if err != nil {
		s.disconnect(m.PageID)
		return
	}
	s.announceUpdates(ctx, m, updates, writer, false)
}

// announceUpdates includes the writer certificate needed by tabs that have
// never seen this root's CLI device.
func (s *Server) announceUpdates(ctx context.Context, m pagemodel.Manifest, updates []spacestore.Envelope, writer *pagemodel.CertificateChain, guest bool) {
	s.announceWritten(ctx)
	s.sendUpdates(ctx, m, updates, writer, guest)
}

// chainEntry is a writer's certificate as tabs get it. The certificate of a
// guest's writer reads as the owner's, so the entry says whose words it signs.
func chainEntry(id string, chain []byte, guest bool) object {
	entry := object{"deviceId": id, "chain": encode(chain)}
	if guest {
		entry["guest"] = true
	}
	return entry
}

func (s *Server) sendUpdates(ctx context.Context, m pagemodel.Manifest, updates []spacestore.Envelope, writer *pagemodel.CertificateChain, guest bool) {
	raw, err := writer.JSON()
	if err != nil {
		s.disconnect(m.PageID)
		return
	}
	chains := []object{chainEntry(m.StreamID, raw, guest)}
	for _, e := range updates {
		s.broadcast(ctx, scope{m.SpaceID, m.PageID, m.Epoch}, e, chains)
	}
}
func (s *Server) disconnect(page string) {
	for p := range s.peers {
		if p.scope.Page == page {
			p.conn.CloseNow()
		}
	}
}

// An exact line anchor can move. Repeated anchors require the original line.
func (h saveHunk) place(source string) int {
	at, match, count := 0, -1, 0
	line := uint32(1)
	for row := range strings.Lines(source) {
		if strings.HasPrefix(source[at:], h.Old) {
			if line == h.OldStart {
				return at
			}
			match = at
			count++
		}
		at += len(row)
		line++
	}
	if count == 1 {
		return match
	}
	return -1
}

// Resolve every anchor against the same revision before applying any edit.
func mergeHunks(source string, hunks []saveHunk) (string, []int) {
	type placement struct{ from, to, index int }
	var placed []placement
	var conflicts []int
	for i, h := range hunks {
		at := h.place(source)
		if at < 0 {
			conflicts = append(conflicts, i)
			continue
		}
		placed = append(placed, placement{at, at + len(h.Old), i})
	}
	sort.SliceStable(placed, func(i, j int) bool {
		a, b := placed[i], placed[j]
		if a.from == b.from {
			return a.to < b.to
		}
		return a.from < b.from
	})
	for i, p := range placed {
		if i > 0 && placed[i-1].to > p.from {
			conflicts = append(conflicts, p.index)
		}
	}
	if len(conflicts) > 0 {
		sort.Ints(conflicts)
		return "", conflicts
	}
	var out strings.Builder
	cursor := 0
	for _, p := range placed {
		out.WriteString(source[cursor:p.from])
		out.WriteString(*hunks[p.index].New)
		cursor = p.to
	}
	out.WriteString(source[cursor:])
	return out.String(), nil
}
