package serve

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/objectchannel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pagerecord"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/spacestore"
	"github.com/tmt-ninja/tmt/go/internal/pagemodel"
	"github.com/tmt-ninja/tmt/go/internal/pageschema"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// ErrNotServing is only reported before sending any request bytes.
var ErrNotServing = errors.New("COLAB_UNAVAILABLE")

func listenerError(err error) error {
	if errors.Is(err, fs.ErrNotExist) || sys.SocketConnectionRefused(err) {
		return fmt.Errorf("%w: Colab is not running, so this was not done. Start it with tmt page serve, then run the command again.", ErrNotServing)
	}
	return err
}

// Post performs one private IPC operation, with no redirect or retry after
// an uncertain write. Both ends of the dial must name the same owned socket.
func Post(ctx context.Context, root, path string, body []byte) (int, []byte, error) {
	for start := time.Now(); ; {
		code, reply, err := post(ctx, root, path, body)
		// The listener was full, so no handler has seen this request.
		if err != nil || code != http.StatusTooManyRequests {
			return code, reply, err
		}
		if time.Since(start) > WriteWait || Pause(ctx) != nil {
			return 0, nil, ErrBusy
		}
	}
}

// ErrBusy reports a serve that had no room for a request for WriteWait.
var ErrBusy = errors.New("COLAB_BUSY: Colab is busy with other work, so this was not done and nothing was changed. Run the command again in a moment.")

func post(ctx context.Context, root, path string, body []byte) (int, []byte, error) {
	dir := filepath.Join(root, "colab")
	name := filepath.Join(dir, "door.sock")
	check := func() (os.FileInfo, error) {
		info, err := os.Lstat(dir)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() || info.Mode().Perm()&0077 != 0 || !sys.FileOwnedByEffectiveUser(info) {
			return nil, os.ErrPermission
		}
		sock, err := os.Lstat(name)
		if err != nil {
			return nil, err
		}
		if sock.Mode().Type() != os.ModeSocket || sock.Mode().Perm()&0077 != 0 || !sys.FileOwnedByEffectiveUser(sock) {
			return nil, os.ErrPermission
		}
		return sock, nil
	}
	first, err := check()
	if err != nil {
		return 0, nil, listenerError(err)
	}
	ctx, cancel := context.WithTimeout(ctx, 65*time.Second)
	defer cancel()
	tr := &http.Transport{DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 8192, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		conn, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "unix", name)
		if err != nil {
			return nil, listenerError(err)
		}
		now, err := check()
		if err != nil || !os.SameFile(first, now) {
			conn.Close()
			return nil, os.ErrPermission
		}
		return conn, nil
	}}
	defer tr.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, "POST", "http://localhost"+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	resp, err := tr.RoundTrip(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	// A whole attachment read is the largest reply: 8 MiB of plaintext, in base64.
	if resp.ContentLength < 0 || resp.ContentLength > ipcReplyBytes {
		return 0, nil, spacestore.ErrCapacity
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, resp.ContentLength+1))
	if err != nil || int64(len(raw)) != resp.ContentLength {
		return 0, nil, io.ErrUnexpectedEOF
	}
	return resp.StatusCode, raw, nil
}

// CleanupConfirmed checks the private diagnostic while the caller holds the released
// serve lock, before a new server can clear it. Older servers may leave no record.
func CleanupConfirmed(root string) bool {
	f, err := sys.OpenReadOnlyNoFollow(filepath.Join(root, "colab", "serve-error.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return true
	}
	if err != nil {
		return false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || !sys.FileOwnedByEffectiveUser(info) {
		return false
	}
	const limit = 16384
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(raw) > limit {
		return false
	}
	var record struct{ Phase string }
	return len(raw) == 0 || json.Unmarshal(raw, &record) == nil && record.Phase == "serve"
}

// ipcReplyBytes bounds one local reply; it holds a base64 attachment read.
const ipcReplyBytes = 12 << 20

type Management struct {
	Space     string `json:"space"`
	Page      string `json:"page"`
	Revision  string `json:"expectedRevision"`
	ID        string `json:"operationId"`
	Operation string `json:"operation"`
	Payload   string `json:"payload"`
	Actor     string `json:"actor,omitempty"`
}
type Create struct {
	Template     string `json:"template,omitempty"`
	TemplatePage string `json:"templatePage,omitempty"`
	Page         string `json:"pageId"`
	Title        string `json:"title"`
	Source       string `json:"source"`
	PageType     string `json:"pageType,omitempty"`
	Publisher    string `json:"publisherAgent,omitempty"`
	Layout       object `json:"layout,omitempty"`
	Recipient    object `json:"creationRecipient,omitempty"`
	Owner        object `json:"owner,omitempty"`
	Project      string `json:"project,omitempty"`
}

func (s *Server) manage(ctx context.Context, raw []byte, device string) (any, error) {
	var m Management
	deletes := strict(raw, &m) == nil && m.Operation == "page.delete"
	home := ""
	if deletes {
		if home = s.lineHome(ctx, m.Page); home != "" {
			// The same lock as for sharing and for archiving a topic there.
			defer s.sharing.lock(home)()
		}
	}
	value, err := s.commitManagement(ctx, raw, device, home)
	if err == nil {
		// A management change may have advanced an epoch.
		s.nudgeRekey()
	}
	if err != nil || !deletes {
		return value, err
	}
	ack, ok := value.(object)
	if !ok {
		return value, nil
	}
	// The tombstone is committed: the page's file data is removed after the
	// write lock is released, in one bounded request.
	ack["storage"] = s.removePageFiles(ctx, m.Page)
	return ack, nil
}

// removePageFiles removes a deleted page's object namespace through the
// connected object peer. Without one, tendFiles frees it once Remote is back.
func (s *Server) removePageFiles(ctx context.Context, page string) string {
	client, _ := s.objects.Current()
	if client == nil {
		return "pending"
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	err := client.RemoveNamespace(ctx, page, s.deletedPolicy)
	switch {
	case err == nil:
		return "freed"
	case errors.Is(err, objectchannel.ErrUnavailable):
		return "pending"
	}
	return "unknown"
}

// deletedPolicy reads a page's deletion from the owner's verified log.
func (s *Server) deletedPolicy(ctx context.Context, id string) (objectchannel.Policy, error) {
	return deletedPolicy(ctx, s.owner, id)
}

func deletedPolicy(ctx context.Context, o *page.Owner, id string) (objectchannel.Policy, error) {
	named, err := o.Store.NamedPages(ctx, o.Key, id)
	if err != nil {
		return objectchannel.Policy{}, err
	}
	if len(named.Pages) != 1 || named.Pages[0].ID != id {
		return objectchannel.Policy{}, spacestore.ErrDenied
	}
	return objectchannel.Policy{Space: o.Key.SpaceID(), Deleted: named.Pages[0].Deleted}, nil
}

// commitManagement commits one change of the owner. home is the page with the
// line of the topic that is to be deleted, which the caller has locked.
func (s *Server) commitManagement(ctx context.Context, raw []byte, device, home string) (any, error) {
	var m Management
	if strict(raw, &m) != nil || m.Space != s.Space() || !pagemodel.ValidGeneratedID(m.Page) || !pagemodel.ValidGeneratedID(m.ID) {
		return nil, spacestore.ErrInvalid
	}
	payload, ok := pagemodel.Binary(m.Payload, 3<<20)
	if !ok {
		return nil, spacestore.ErrInvalid
	}
	s.writer.Lock()
	defer s.writer.Unlock()
	defer s.pause(m.Page)()
	var with []*page.Publication
	if m.Operation == "page.delete" && home != "" {
		defer s.pause(home)()
		line, err := s.withoutLine(ctx, home, m.Page)
		if err != nil {
			return nil, topicRefusal(err)
		}
		if line != nil {
			with = append(with, line)
		}
	}
	ended := false
	defer func() {
		if ended && len(with) > 0 {
			s.settlePages(ctx, with)
		}
	}()
	s.hub.Lock()
	defer s.hub.Unlock()
	if m.Operation == "page.pin" {
		if m.Actor != "" || m.Revision != "" {
			return nil, spacestore.ErrInvalid
		}
		return s.applyDisplay(ctx, m.ID, m.Operation, m.Page, payload)
	}
	catalog, err := s.owner.Store.Catalog(ctx, s.owner.Key)
	if err != nil {
		return nil, err
	}
	// A new page depends on nothing that another command changed meanwhile (#8997).
	if m.Revision != catalog.Revision && m.Operation != "page.create" {
		return nil, spacestore.ErrConflict
	}
	if m.Operation == "agent.create" {
		var agent savedAgent
		if strict(payload, &agent) != nil || !agent.valid() || m.ID != workID("agent-page", m.Space, agent.ID) || m.Page != newPageID(m.Space, m.ID) {
			return nil, spacestore.ErrInvalid
		}
		// A manual binding may have landed since the roster was read.
		for _, id := range catalog.IDs {
			v, err := s.owner.Read(ctx, id)
			if err != nil {
				return nil, err
			}
			if boundAgent(v).ID == agent.ID {
				return nil, page.ErrAgentTaken
			}
		}
		if err := s.owner.Create(ctx, m.Page, s.local, page.AgentContent(agent.ID, agent.Name)); err != nil {
			return nil, err
		}
		return object{"pageId": m.Page}, nil
	}
	if m.Operation == "agent.archive" || m.Operation == "agent.restore" {
		return s.moveAgentPage(ctx, m, payload, catalog)
	}
	if m.Operation == "page.create" {
		var create Create
		if strict(payload, &create) != nil || create.Page != m.Page || create.Title == "" || len(create.Title) > 256<<10 || len(create.Source) > 2<<20 {
			return nil, spacestore.ErrInvalid
		}
		meta := object{"title": create.Title}
		content := object{"meta": meta, "html": create.Source}
		if create.Publisher != "" {
			meta["publisherAgent"] = create.Publisher
			meta["originalAuthor"] = create.Publisher
		}
		if create.Recipient != nil {
			meta["creationRecipient"] = create.Recipient
		}
		if create.Owner != nil {
			meta["owner"] = create.Owner
		}
		if create.Layout != nil {
			meta["layout"] = create.Layout["kind"]
			if reason := create.Layout["reason"]; reason != nil {
				meta["layoutReason"] = reason
			}
		}
		if create.PageType != "" {
			if create.Source != "" || create.Layout != nil {
				return nil, spacestore.ErrInvalid
			}
			meta["pageType"] = create.PageType
			switch create.PageType {
			case "blocks":
				content["blocks"] = object{}
			case "shell":
				meta["shell"] = object{"version": json.Number("1"), "items": object{}, "order": []any{}}
			default:
				return nil, spacestore.ErrInvalid
			}
		}
		if create.Template != "" || create.TemplatePage != "" {
			if err = s.admitTemplate(ctx, create, meta); err != nil {
				return nil, err
			}
		}
		if err = s.owner.CreateIn(ctx, m.Page, s.local, content, create.Project); err != nil {
			return nil, err
		}
		snap, err := s.owner.Store.Snapshot(ctx, s.owner.Key, m.Page)
		if err != nil {
			return nil, err
		}
		head := snap.Authority.Head
		return object{"operationId": m.ID, "membershipHead": object{"revision": number(head.Revision), "statementHash": encode(head.Hash[:])}}, nil
	}
	if m.Operation == "link.add" || m.Operation == "link.remove" {
		return s.changeLink(ctx, m, payload)
	}
	var fields object
	if len(payload) > 16<<10 || strict(payload, &fields) != nil || fields["pageId"] != m.Page {
		return nil, spacestore.ErrInvalid
	}
	delete(fields, "pageId")
	v, err := s.owner.Read(ctx, m.Page)
	if err != nil {
		return nil, err
	}
	if meta, _ := v.Content["meta"].(object); m.Operation == "page.share" && fields["mode"] != "private" && meta["board"] != nil {
		return nil, errBoardPage
	}
	if topicOf(v) != nil && m.Operation != "page.delete" {
		return nil, pageowner.ErrTopic // it can only be brought back or deleted
	}
	if m.Operation == "page.delete" && restingFrom(v) != home {
		// Archived or brought back in between, or not read before: its line
		// would stay behind.
		return nil, spacestore.ErrConflict
	}
	narrowed := m.Operation == "page.share" && slices.ContainsFunc(catalog.Pages, func(p spacestore.CatalogPage) bool {
		return p.ID == m.Page && (p.Sharing == "public" || p.Sharing == "link" && fields["mode"] == "private")
	})
	var data []byte
	if m.Operation == "epoch.advance" && len(fields) == 0 {
		data, err = s.owner.AdvanceEpoch(ctx, v, m.ID, uint64(time.Now().UnixMilli()))
	} else {
		var by *spacestore.DeleteActor
		if (m.Operation == "page.delete" || m.Operation == "page.archive") && s.owner.Away.Has(m.Page) {
			return nil, pageowner.ErrShared // the text would have nowhere to go back to
		}
		if m.Operation == "page.delete" {
			by = &spacestore.DeleteActor{Kind: "cli"}
			if device != "" {
				by.Kind, by.ID = "device", &device
			} else if m.Actor != "" {
				if !pageschema.ValidMetaValue("publisherAgent", m.Actor) {
					return nil, spacestore.ErrInvalid
				}
				by.ID = &m.Actor
			}
		}
		data, err = s.owner.Transition(ctx, v, m.ID, m.Operation, fields, by, with...)
	}
	if err != nil && narrowed {
		// Its links can have stopped although the change did not follow.
		s.refreshPeers(ctx, "", "")
		s.nudgeEnded()
	}
	if err == nil {
		ended = true
		for _, p := range with {
			s.announce(ctx, p)
		}
		// Archiving changes editing rights without ending read access or
		// changing the epoch. Reopen only this page on the new policy.
		var resyncPage string
		if m.Operation == "page.archive" || m.Operation == "page.unarchive" {
			resyncPage = m.Page
		}
		var changed []string
		if m.Operation == "page.share" {
			changed = []string{m.Page}
			if narrowed {
				changed = s.openPages() // it removed links, which may reach other pages
			}
		}
		s.refreshPeers(ctx, "", resyncPage, changed...)
		switch m.Operation {
		case "page.share":
			s.nudgeEnded()
			// A narrowing also revokes links and advances epochs: the
			// acknowledgment is the head its last statement made.
			return managementAck(m.ID, json.RawMessage(data))
		case "page.history", "page.archive", "page.unarchive", "page.delete", "retention.set":
			return transitionAck(m.ID, data)
		}
	}
	return json.RawMessage(data), err
}

// refreshPeers runs under the hub lock after membership changes. A link
// can rotate more pages than the request names. Tell remaining paired
// owners to reopen on the new epoch instead of resuming their old cursors.
func (s *Server) refreshPeers(ctx context.Context, revoked, resyncPage string, changed ...string) {
	for p := range s.peers {
		if p.lanes.closed.Load() {
			continue
		}
		if revoked != "" && p.device.ID == revoked {
			p.conn.CloseNow()
			continue
		}
		if p.scope.Page == "" {
			continue
		}
		err := p.admit(ctx, p.scope)
		if err == nil {
			// Widening and link creation change the signed proof without
			// changing the epoch. Tell paired tabs before their next update.
			// Only an archive transition also ends a still-admitted socket.
			archive := p.scope.Page == resyncPage
			if !archive && (p.reader != "" || !slices.Contains(changed, p.scope.Page)) {
				continue
			}
			// While catchup has released the hub it has no spare credit.
			// Queue the new proof notice ahead of later broadcasts, never
			// inside a chunked object or as a ninth outstanding frame.
			if p.catching && !archive {
				p.afterCatchup(0, func(_ context.Context, q *peer) {
					if q.send(q.scope, "error", object{"code": "RESYNC_REQUIRED"}) != nil {
						q.end()
					}
				})
				continue
			}
			if err := p.send(p.scope, "error", object{"code": "RESYNC_REQUIRED"}); err == nil && !archive {
				continue
			}
		} else if errors.Is(err, spacestore.ErrStaleEpoch) && p.reader == "" {
			// awaitCatchupAck rechecks this epoch before the next byte.
			// Its refusal uses the returned credit and discards late deliveries.
			if p.catching {
				continue
			}
			_ = p.send(p.scope, "error", object{"code": "STALE_EPOCH"})
		}
		p.conn.CloseNow()
	}
}

func (s *Server) publish(ctx context.Context, raw []byte) (any, error) {
	var req struct {
		Version int             `json:"version"`
		Action  string          `json:"action"`
		Job     json.RawMessage `json:"signedJob"`
		Packet  string          `json:"packet"`
		Chain   string          `json:"chain"`
		Agent   string          `json:"agent"`
	}
	if strict(raw, &req) != nil || req.Version != 2 || req.Action != "write" || req.Agent != "" && !pageschema.ValidMetaValue("publisherAgent", req.Agent) {
		return nil, spacestore.ErrInvalid
	}
	job, err := pagemodel.ParseJob(req.Job)
	m := job.Manifest
	if err != nil || m.Evidence == nil || m.StreamID != s.local.ID || m.SpaceID != s.Space() {
		return nil, spacestore.ErrDenied
	}
	chain, ok := pagemodel.Binary(req.Chain, 8192)
	if !ok || digest(chain) != m.Evidence.ChainHash {
		return nil, spacestore.ErrInvalid
	}
	defer s.endTurn(m.PageID)
	packet, ok := pagemodel.Binary(req.Packet, m.PacketBytes)
	if !ok {
		return nil, spacestore.ErrInvalid
	}
	s.writer.Lock()
	defer s.writer.Unlock()
	var committed object
	defer func() {
		if committed != nil { // with the hub released
			revision, _ := committed["revision"].(string)
			committed["revision"] = s.combineTailsFrom(ctx, m.PageID, revision)
		}
	}()
	s.hub.Lock()
	defer s.hub.Unlock()
	if s.owner.Away.Has(m.PageID) && slices.ContainsFunc(m.Entries, func(e pagemodel.PublicationEntry) bool { return e.Namespace == "content" }) {
		return nil, pageowner.ErrShared
	}
	named := req.Agent != "" && s.owner.Pages != nil
	if named {
		// The page store takes what came before on its own, without this name.
		if _, err = s.owner.Read(ctx, m.PageID); err != nil {
			return nil, err
		}
	}
	if _, err = s.owner.FreshKey(ctx, m.PageID); err != nil {
		return nil, err
	}
	base, err := s.owner.Store.Snapshot(ctx, s.owner.Key, m.PageID)
	if err != nil {
		return nil, err
	}
	if base.Devices[s.local.ID] == nil {
		return nil, spacestore.ErrDenied
	}
	current, err := base.Devices[s.local.ID].JSON()
	if err != nil || !bytes.Equal(chain, current) {
		return nil, spacestore.ErrDenied
	}
	updates, err := spacestore.JobUpdates(job, packet, base.Devices[s.local.ID])
	if err != nil {
		return nil, err
	}
	data, accepted, err := s.owner.Store.Publish(ctx, s.owner.Key, base, job, packet)
	if err != nil {
		return nil, err
	}
	var out spacestore.Outcome
	if err = json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	reply := object{"outcome": json.RawMessage(data), "revision": out.Revision}
	if accepted == spacestore.New && out.Status == "committed" {
		if named {
			s.nameEdit(ctx, base, req.Agent)
		}
		s.announceUpdates(ctx, m, updates, base.Devices[s.local.ID], false)
		committed = reply
	}
	return reply, nil
}

// nameEdit tells the page store whose edit it follows next. Without a name it
// follows just the same.
func (s *Server) nameEdit(ctx context.Context, base *spacestore.PageSnapshot, agent string) {
	from, err := base.ContentRevision()
	if err != nil {
		return
	}
	now, err := s.owner.Store.Snapshot(ctx, s.owner.Key, base.Authority.Page)
	if err != nil {
		return
	}
	if to, err := now.ContentRevision(); err == nil {
		s.owner.Pages.Edited(base.Authority.Page, from, to, pagerecord.Who{Name: agent, Agent: true})
	}
}

var ErrUnavailable = errors.New("Colab serve is unavailable")

func transitionAck(operation string, data []byte) (object, error) {
	// The store retains the signed transition. Only its public head
	// belongs in a management acknowledgment.
	var receipt struct{ Statements []json.RawMessage }
	if json.Unmarshal(data, &receipt) != nil || len(receipt.Statements) != 1 {
		return nil, spacestore.ErrInvalid
	}
	stmt, e := pagemodel.ParseStatementJSON(receipt.Statements[0])
	if e != nil {
		return nil, e
	}
	revision, e := stmt.Revision()
	if e != nil {
		return nil, e
	}
	hash, e := stmt.Hash()
	if e != nil {
		return nil, e
	}
	return object{"operationId": operation, "membershipHead": pagemodel.PublicationHead{Revision: number(revision), StatementHash: encode(hash[:])}}, nil
}

// linkPayload is a management link: its seed is borrowed only to derive keys.
type linkPayload struct {
	LinkID string   `json:"linkId"`
	Role   string   `json:"role"`
	Pages  []string `json:"pages"`
	Seed   string   `json:"seed"`
}

func (l *linkPayload) spec(page string) (*spacestore.LinkSpec, error) {
	seed, ok := pagemodel.Binary(l.Seed, 32)
	if !ok || len(seed) != 32 || !slices.Contains(l.Pages, page) {
		return nil, spacestore.ErrInvalid
	}
	spec := &spacestore.LinkSpec{ID: l.LinkID, Role: l.Role, Pages: l.Pages, Seed: [32]byte(seed)}
	clear(seed)
	return spec, nil
}

func linkSelection(m Management, payload []byte) (string, *spacestore.LinkSpec, uint64, error) {
	expected, ok := pagemodel.Decimal(m.Revision, false)
	if !ok || len(payload) > 64<<10 {
		return "", nil, 0, spacestore.ErrInvalid
	}
	var remove string
	var add *spacestore.LinkSpec
	var err error
	if m.Operation == "link.add" {
		var l linkPayload
		if strict(payload, &l) != nil {
			return "", nil, 0, spacestore.ErrInvalid
		}
		if add, err = l.spec(m.Page); err != nil {
			return "", nil, 0, err
		}
	} else {
		var r struct {
			LinkID      string       `json:"linkId"`
			Pages       []string     `json:"pages"`
			Replacement *linkPayload `json:"replacement"`
		}
		if strict(payload, &r) != nil || !slices.Contains(r.Pages, m.Page) {
			return "", nil, 0, spacestore.ErrInvalid
		}
		remove = r.LinkID
		if r.Replacement != nil {
			if add, err = r.Replacement.spec(m.Page); err != nil {
				return "", nil, 0, err
			}
		}
	}
	return remove, add, expected, nil
}

// changeLink applies link.add or link.remove (with an optional replacement)
// under the held writer and hub locks, then rechecks every open scope.
func (s *Server) changeLink(ctx context.Context, m Management, payload []byte) (any, error) {
	remove, add, expected, err := linkSelection(m, payload)
	if err != nil {
		return nil, err
	}
	if add != nil {
		defer clear(add.Seed[:])
	}
	if add != nil {
		for _, id := range add.Pages {
			if v, err := s.owner.Read(ctx, id); err != nil {
				return nil, err
			} else if topicOf(v) != nil {
				return nil, pageowner.ErrTopic
			}
		}
	}
	data, err := s.owner.ChangeLink(ctx, m.ID, expected, remove, add)
	if err != nil {
		if remove != "" {
			// The link can have stopped although its statement did not follow.
			s.refreshPeers(ctx, "", "")
			s.nudgeEnded()
		}
		return nil, err
	}
	var changed []string
	if remove != "" {
		changed = s.openPages()
	} else if add != nil {
		changed = add.Pages
	}
	s.refreshPeers(ctx, "", "", changed...)
	var receipt struct{ Statements []json.RawMessage }
	if json.Unmarshal(data, &receipt) != nil || len(receipt.Statements) == 0 {
		return nil, spacestore.ErrInvalid
	}
	last := receipt.Statements[len(receipt.Statements)-1]
	ack, err := transitionAck(m.ID, []byte(`{"statements":[`+string(last)+`]}`))
	if err != nil {
		return nil, err
	}
	ack["statements"] = len(receipt.Statements)
	return ack, nil
}

// combineTails is best effort: the write is already durable, and the next
// write tries again. The caller holds the write lock and not the hub: open
// tabs wait for the commits only (#8993).
func (s *Server) combineTails(ctx context.Context, id string) {
	s.combineTailsFrom(ctx, id, "")
}

// combineTailsFrom also follows a revision: combining moves the page on, and a
// command that has just written may name what it was told in its next change
// (#9241). It returns the same revision when another change came in between, so
// that nobody is given a revision with a change that they have not seen.
func (s *Server) combineTailsFrom(ctx context.Context, id, revision string) string {
	s.combineDue(ctx, id, func(store func() error, tell func()) error {
		s.hub.Lock()
		defer s.hub.Unlock()
		before, err := s.owner.Store.PageRevision(ctx, s.owner.Key, id)
		follows := err == nil && revision != "" && before == revision
		if err := store(); err != nil {
			return err
		}
		if follows {
			if after, err := s.owner.Store.PageRevision(ctx, s.owner.Key, id); err == nil {
				revision = after
			}
		}
		tell()
		return nil
	})
	return revision
}

// combineHeld is combineTails for a caller that holds the hub and tells open
// tabs of its own write first. It returns the notices.
func (s *Server) combineHeld(ctx context.Context, id string) func() {
	var tells []func()
	s.combineDue(ctx, id, func(store func() error, tell func()) error {
		if err := store(); err != nil {
			return err
		}
		tells = append(tells, tell)
		return nil
	})
	return func() {
		for _, tell := range tells {
			tell()
		}
	}
}

func (s *Server) combineDue(ctx context.Context, id string, commit commitCombined) {
	v, err := s.owner.Read(ctx, id)
	if err != nil {
		return
	}
	due := func(v *page.View) []string { return v.DueTails(s.local) }
	if len(due(v)) == 0 {
		s.rememberHTML(id, v)
		return
	}
	_ = s.combine(ctx, s.owner, v, id, time.Now(), due, commit)
	// The next edit finds the combined page read.
	_, _ = s.owner.Read(ctx, id)
}

// commitCombined takes the locks that its caller does not hold, stores one
// prepared change, and tells open tabs of it.
type commitCombined func(store func() error, tell func()) error

// combine removes blocks past their retention, then combines the streams that
// due names. It prepares each change before commit takes a lock.
func (s *Server) combine(ctx context.Context, o *page.Owner, v *page.View, id string, now time.Time, due func(*page.View) []string, commit commitCombined) error {
	purge, err := o.PreparePurge(ctx, v, s.local, pagemodel.NewGeneratedID(), uint64(now.UnixMilli()))
	if err != nil && !errors.Is(err, spacestore.ErrCapacity) {
		return err
	}
	if purge != nil {
		if err := commit(func() error { return o.CommitPurge(ctx, purge) }, func() { s.announce(ctx, purge) }); err != nil {
			return err
		}
		if v, err = o.Read(ctx, id); err != nil {
			return err
		}
	}
	// One device's changes that cannot be combined do not keep the others.
	var failed error
	for i, stream := range due(v) {
		if i > 0 {
			if v, err = o.Read(ctx, id); err != nil {
				return err
			}
		}
		compaction, err := o.PrepareCompact(ctx, v, s.local, stream)
		if err == nil && compaction.Merged > 0 {
			err = commit(func() error { return o.CommitCompact(ctx, compaction) }, func() { s.announceCheckpoints(ctx, id, stream) })
		}
		failed = cmp.Or(failed, err)
	}
	return failed
}

// purgeDeleted removes blocks deleted past their retention where the page
// allows it. It returns the view to compact, how many blocks went, and the
// announcement of the update, which comes before any checkpoint's.
func (s *Server) purgeDeleted(ctx context.Context, v *page.View) (*page.View, int, func(), error) {
	p, err := s.owner.PurgeDeleted(ctx, v, s.local, pagemodel.NewGeneratedID(), uint64(time.Now().UnixMilli()))
	if err != nil || p == nil {
		return v, 0, func() {}, err
	}
	announce := func() { s.announce(ctx, p) }
	next, err := s.owner.Read(ctx, p.Manifest().PageID)
	if err != nil {
		return v, 0, announce, err
	}
	before, _ := v.Content["blocks"].(object)
	after, _ := next.Content["blocks"].(object)
	return next, len(before) - len(after), announce, nil
}

// compactPage is the owner's explicit compaction: it purges, then combines
// every stream it may. The caller holds the hub.
func (s *Server) compactPage(ctx context.Context, v *page.View) (object, error) {
	v, purged, announce, err := s.purgeDeleted(ctx, v)
	announce()
	if err != nil {
		return nil, err
	}
	report, err := s.owner.CompactPage(ctx, v, s.local, func(cp spacestore.Envelope) { s.notifyCheckpoint(ctx, cp) })
	if err == nil && purged > 0 {
		report["purgedBlocks"] = purged
	}
	return report, err
}

// announceCheckpoint names a browser's newly stored checkpoint once it is
// the stream's latest paired checkpoint in its namespace, as Rust's
// announce_checkpoint does; the caller holds the hub.
func (s *Server) announceCheckpoint(ctx context.Context, sc scope, stream string, ns spacestore.Namespace, seq uint64) {
	snap, err := s.owner.Store.Snapshot(ctx, s.owner.Key, sc.Page)
	if err != nil || snap.Streams[stream] == nil {
		return
	}
	cp, ok := snap.Streams[stream].Checkpoints[ns]
	if !ok || cp.Sequence != seq {
		return
	}
	s.notifyCheckpoint(ctx, cp)
}

// notifyCheckpoint sends only the signed cut identity under the hub lock.
// A subscriber learns the contents through verified catch-up.
func (s *Server) notifyCheckpoint(ctx context.Context, cp spacestore.Envelope) {
	sc := scope{s.Space(), cp.Stream.Page, number(cp.Stream.Epoch)}
	s.toPage(ctx, sc, 0, func(ctx context.Context, q *peer) {
		if q.device.MemberID != "" && q.admit(ctx, sc) != nil {
			q.end()
			return
		}
		if q.send(sc, "checkpoint", object{"streamId": cp.Stream.ID, "namespace": string(cp.Namespace), "seq": number(cp.Sequence), "envelopeHash": encode(cp.Hash[:])}) != nil {
			q.conn.CloseNow()
		}
	})
}

// announceCheckpoints names one writer's stored checkpoints to every
// subscribed page socket; the caller holds the hub. The notice grants
// nothing: no cut or cursor moves.
func (s *Server) announceCheckpoints(ctx context.Context, page, stream string) {
	snap, err := s.owner.Store.Snapshot(ctx, s.owner.Key, page)
	if err != nil || snap.Streams[stream] == nil {
		return
	}
	for _, ns := range []spacestore.Namespace{spacestore.Content, spacestore.Own} {
		if cp, ok := snap.Streams[stream].Checkpoints[ns]; ok {
			s.notifyCheckpoint(ctx, cp)
		}
	}
}
