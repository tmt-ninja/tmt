package serve

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pagedecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/objectchannel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pagefile"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pageops"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/spacestore"
	"github.com/tmt-ninja/tmt/go/internal/pagemodel"
	"github.com/tmt-ninja/tmt/go/internal/pageschema"
)

// An archived topic leaves a line on its page, and what it held is on a page of
// its own with the topic's ID (#9479). That page is made first, empty, and gets
// the files. Then one transaction moves the text. Cut off before it, the topic is
// still open on its page, and the empty page waits for the next try.

// TopicsPath takes what a person's tmt page topic asks for, and
// browserTopicsPath the same from the owner's browser.
const (
	TopicsPath        = local + "topics"
	browserTopicsPath = "/api/topics"
)

// TopicAsk is one request. With Check nothing changes: the answer says what
// would.
type TopicAsk struct {
	Version   int    `json:"version"`
	Operation string `json:"operation"`
	Page      string `json:"pageId"`
	Topic     string `json:"topicId,omitempty"`
	By        string `json:"by,omitempty"`
	Check     bool   `json:"check,omitempty"`
}

// TopicMoved answers it. Page is where the topic is open afterwards: its page,
// or a page of its own when that one is gone.
type TopicMoved struct {
	Page     string `json:"pageId"`
	Topic    string `json:"topicId"`
	Title    string `json:"title"`
	Archived bool   `json:"archived"`
	Changed  bool   `json:"changed"`
	Blocks   int    `json:"blocks"`
	Files    int    `json:"files"`
	Threads  int    `json:"threads"`
	// Questions are those that nobody has answered.
	Questions int `json:"questions"`
	// Record says that comments come back only as the record that the archive kept.
	Record bool `json:"record"`
	// Apart says that the topic's page is gone, so that it gets a page of its own.
	Apart bool `json:"apart"`
}

var (
	errTopicUnknown = codedError{http.StatusNotFound, "COLAB_TOPIC_UNKNOWN", spacestore.ErrInvalid}
	errTopicLocked  = codedError{http.StatusConflict, "COLAB_TOPIC_LOCKED", spacestore.ErrConflict}
	errTopicMoving  = codedError{http.StatusConflict, "COLAB_TOPIC_BUSY", spacestore.ErrConflict}
	errTopicDeleted = codedError{http.StatusConflict, "COLAB_TOPIC_DELETED", spacestore.ErrInvalid}
	// The same request again goes on from there.
	errTopicUnfinished = codedError{http.StatusServiceUnavailable, "COLAB_TOPIC_UNFINISHED", context.DeadlineExceeded}
	errTopicNoRoom     = codedError{http.StatusConflict, "COLAB_CAPACITY", spacestore.ErrCapacity}
)

// topicTries is how often a topic that people write in is read again.
const topicTries = 5

// topicStep is the time that putting some files on a page can take.
const topicStep = 20 * time.Second

// topicRequest answers one. by is the browser that asks, whatever it says itself.
func (s *Server) topicRequest(ctx context.Context, raw []byte, by string) (any, error) {
	var ask TopicAsk
	if strict(raw, &ask) != nil || ask.Version != 1 || !pagemodel.ValidGeneratedID(ask.Page) {
		return nil, spacestore.ErrInvalid
	}
	// All topics of a page, which only the command asks for: it makes a backup first.
	whole := by == "" && ask.Topic == "" && (ask.Operation == "convert" || ask.Operation == "revert")
	if !whole && (!pagemodel.ValidGeneratedID(ask.Topic) || ask.Page == ask.Topic) {
		return nil, spacestore.ErrInvalid
	}
	ask.By = cmp.Or(by, ask.By)
	// The same lock as for sharing: neither starts while the other is at work.
	defer s.sharing.lock(ask.Page)()
	if s.owner.Away.Has(ask.Page) {
		return nil, pageowner.ErrShared
	}
	if whole {
		out, err := s.convertTopics(ctx, ask)
		if err != nil {
			return nil, topicRefusal(err)
		}
		return out, nil
	}
	var out *TopicMoved
	var err error
	switch ask.Operation {
	case "archive":
		if !pageschema.ValidMetaValue("publisherAgent", ask.By) {
			return nil, spacestore.ErrInvalid
		}
		out, err = s.archiveTopic(ctx, ask)
	case "unarchive":
		out, err = s.bringTopicBack(ctx, ask)
	default:
		return nil, spacestore.ErrInvalid
	}
	if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		err = errTopicUnfinished
	}
	if err != nil {
		return nil, topicRefusal(err)
	}
	return out, nil
}

func topicRefusal(err error) error {
	var coded codedError
	var refused *pageschema.BlockRefused
	switch {
	case errors.As(err, &coded), errors.Is(err, pageowner.ErrShared), errors.Is(err, spacestore.ErrSpaceFull):
		return err
	case errors.As(err, &refused) && refused.Code != "":
		return codedError{http.StatusConflict, refused.Code, err}
	case full(err):
		return codedError{http.StatusConflict, "COLAB_CAPACITY", err}
	case errors.Is(err, page.ErrArchived):
		return codedError{http.StatusConflict, page.ErrArchived.Error(), err}
	case errors.Is(err, objectchannel.ErrUnavailable), errors.Is(err, page.ErrAttachmentMissing), errors.Is(err, ErrAttachmentNotFound):
		return codedError{http.StatusServiceUnavailable, "COLAB_TOPIC_FILES", err}
	}
	return err
}

// full reports a page that does not take what it would get.
func full(err error) bool {
	var refused *pageschema.BlockRefused
	page, _ := objectchannel.Full(err)
	return page || errors.As(err, &refused) || contentCode(err) == "COLAB_CAPACITY"
}

// leavingTopic is what a topic takes with it, as one reading of its page has it.
type leavingTopic struct {
	view   *page.View
	block  object
	held   object
	files  []pagemodel.AttachmentDescriptor
	kept   page.Conversations
	record []byte
	out    TopicMoved
}

// remember makes the record of the comments. earlier is a record that the
// topic's page still has: what only that one knows goes on into the new one, and
// more says that there is such a thing.
func (l *leavingTopic) remember(earlier page.Conversations) (more bool, err error) {
	signed := map[[2]string]bool{}
	for _, t := range l.view.Conversations().Threads {
		signed[[2]string{t.Writer, t.Id}] = true
	}
	kept, only := l.kept, map[string]bool{}
	for _, t := range earlier.Threads {
		if !signed[[2]string{t.Writer, t.Id}] {
			kept.Threads, only[t.Id] = append(kept.Threads, t), true
		}
	}
	for _, a := range earlier.Asks {
		if only[a.Thread] {
			kept.Asks = append(kept.Asks, a)
		}
	}
	if len(kept.Threads) > 0 {
		l.record, err = json.Marshal(kept)
	}
	return len(only) > 0, err
}

func (l *leavingTopic) sameBeside(next *leavingTopic) bool {
	return bytes.Equal(l.record, next.record) && slices.Equal(l.files, next.files)
}

func (s *Server) readTopic(ctx context.Context, ask TopicAsk) (*leavingTopic, error) {
	v, err := s.owner.ReadToWrite(ctx, ask.Page)
	if err != nil {
		return nil, err
	}
	if v.Archived() {
		return nil, page.ErrArchived
	}
	meta, _ := v.Content["meta"].(object)
	blocks, _ := v.Content["blocks"].(object)
	block, _ := blocks[ask.Topic].(object)
	if meta["pageType"] != "blocks" || block["type"] != "topic" || block["deleted"] != nil {
		return nil, errTopicUnknown
	}
	props, _ := block["props"].(object)
	text, _ := block["text"].(object)
	l := &leavingTopic{view: v, block: block, out: TopicMoved{Page: ask.Page, Topic: ask.Topic, Title: str(text["s"]), Archived: true}}
	if props["archived"] != nil {
		return l, nil
	}
	if l.held, err = pageschema.ArchivedTopic(blocks, ask.Topic); err != nil {
		return nil, err
	}
	if lockedIn(v, ask.Topic, l.held) {
		return nil, errTopicLocked
	}
	for _, c := range v.AttachmentCandidates() {
		if c.Source == "document" && pageschema.GuestFile(l.held, c.Descriptor.AttachmentID) {
			l.files = append(l.files, c.Descriptor)
		}
	}
	about := map[string]bool{ask.Topic: true}
	for id := range l.held {
		about[id] = true
	}
	l.kept = v.Conversations().About(about)
	states, err := s.owner.QuestionStates(ctx, v, false)
	if err != nil {
		return nil, err
	}
	for _, state := range states {
		row, _ := state.(object)
		if id := str(row["id"]); row["state"] == "open" && l.held[id] != nil {
			l.out.Questions++
		}
	}
	l.out.Blocks, l.out.Files, l.out.Threads, l.out.Changed = len(l.held), len(l.files), len(l.kept.Threads), true
	return l, nil
}

// lockedIn reports an agent's lock on a topic, around it or on what it holds.
func lockedIn(v *page.View, topic string, held object) bool {
	blocks, _ := v.Content["blocks"].(object)
	return slices.ContainsFunc(v.EditLocks(), func(lock map[string]any) bool {
		target, _ := lock["target"].(object)
		return lock["released"] != true && (pageops.Clash(blocks, lock, map[string]bool{topic: true}) ||
			slices.ContainsFunc(slices.Collect(maps.Keys(pageops.TargetBlocks(target))), func(id string) bool { return held[id] != nil }))
	})
}

// earlierRecord is the record that the topic's page has from the last time, if
// any. It may be the only copy of a comment, so nothing replaces it unread.
func (s *Server) earlierRecord(ctx context.Context, topic string) (id string, size uint64, record page.Conversations, err error) {
	there, err := s.pageThere(ctx, topic)
	if err != nil || !there {
		return "", 0, record, err
	}
	own, err := s.owner.Read(ctx, topic)
	if err != nil {
		return "", 0, record, err
	}
	id = pageschema.TopicRecordOf(own.Content)
	for _, c := range own.AttachmentCandidates() {
		if c.Descriptor.AttachmentID == id {
			size, _ = pagemodel.Decimal(c.Descriptor.PlaintextBytes, true)
		}
	}
	if record, err = s.topicRecord(ctx, topic, own); err != nil {
		err = codedError{http.StatusServiceUnavailable, "COLAB_TOPIC_FILES", err}
	}
	return id, size, record, err
}

// filesFit is asked before the topic gets a page, so that a refusal leaves none.
func (s *Server) filesFit(ctx context.Context, l *leavingTopic, earlier uint64) error {
	sizes := []uint64{}
	for _, d := range l.files {
		size, _ := pagemodel.Decimal(d.PlaintextBytes, true)
		sizes = append(sizes, size)
	}
	if l.record != nil {
		sizes = append(sizes, uint64(len(l.record)))
	}
	if len(sizes) == 0 {
		return nil
	}
	if earlier > 0 { // it stays until the new one is in its place
		sizes = append(sizes, earlier)
	}
	if room, err := pagefile.Room(nil, pagefile.PageBytes, sizes...); err != nil {
		return err
	} else if !room {
		return errTopicNoRoom
	}
	if s.objectClient(ctx) == nil {
		return objectchannel.ErrUnavailable
	}
	return nil
}

func (s *Server) archiveTopic(ctx context.Context, ask TopicAsk) (*TopicMoved, error) {
	l, err := s.readTopic(ctx, ask)
	if err != nil || !l.out.Changed {
		return moved(l), err
	}
	earlierID, size, earlier, err := s.earlierRecord(ctx, ask.Topic)
	if err != nil {
		return nil, err
	}
	more, err := l.remember(earlier)
	if err != nil {
		return nil, err
	}
	if !more { // such as the one of a try that was cut off
		earlierID, size = "", 0
	} else {
		cut, err := nativePage{s}.Capture(ctx, ask.Topic)
		if err != nil {
			return nil, err
		}
		if nameOn(cut, ask.Topic, recordID(ask.Topic, l.record)) == earlierID {
			size = 0 // it says the same, so the page has it already
		}
	}
	if err = s.filesFit(ctx, l, size); err != nil || ask.Check {
		return moved(l), err
	}
	if err = s.topicPage(ctx, l, ask); err != nil {
		return nil, err
	}
	for try := 0; try < topicTries; try++ {
		// The files take time, so the page takes changes meanwhile.
		names, record, err := s.topicFiles(ctx, ask.Topic, l, earlierID)
		if err != nil {
			return nil, err
		}
		done, next, err := s.commitArchive(ctx, ask, l, names, record, earlier)
		if err != nil || done {
			return moved(next), err
		}
		l = next
	}
	return nil, errTopicMoving
}

func moved(l *leavingTopic) *TopicMoved {
	if l == nil {
		return nil
	}
	return &l.out
}

// topicPage makes the topic's own page, or finds the one that an earlier archive
// or a try that was cut off made.
func (s *Server) topicPage(ctx context.Context, l *leavingTopic, ask TopicAsk) error {
	s.writer.Lock()
	defer s.writer.Unlock()
	if err := s.topicPageKept(ctx, ask.Topic); err != nil {
		return err
	}
	known, err := s.pageThere(ctx, ask.Topic)
	if err != nil {
		return err
	}
	if !known {
		if err = s.owner.Store.NoteTopicPage(ctx, ask.Topic); err != nil {
			return err
		}
		return s.owner.CreateIn(ctx, ask.Topic, s.local, object{"html": "", "blocks": object{}, "meta": emptied(l.meta(ask, nil))}, "")
	}
	v, err := s.owner.Read(ctx, ask.Topic)
	if err != nil {
		return err
	}
	if !restsFor(v, ask.Page) {
		return errTopicDeleted
	}
	return nil
}

func (s *Server) topicPageKept(ctx context.Context, topic string) error {
	gone, err := s.owner.Store.PageDeleted(ctx, s.owner.Key, topic)
	if err == nil && gone {
		err = errTopicDeleted
	}
	return err
}

// pageThere also finds an archived page.
func (s *Server) pageThere(ctx context.Context, id string) (bool, error) {
	c, err := s.Catalog(ctx)
	return err == nil && slices.ContainsFunc(c.Pages, func(p spacestore.CatalogPage) bool { return p.ID == id }), err
}

func restsFor(v *page.View, id string) bool {
	return topicOf(v)["page"] == id
}

// topicRests tells whether an archived topic is in this page of its own. A page
// that an archive has just made says that it is empty, and so does one that the
// topic has left.
func topicRests(v *page.View) bool {
	of := topicOf(v)
	return of != nil && of["empty"] == nil
}

// emptied is the meta of a topic's page without the topic.
func emptied(meta object) object {
	meta = maps.Clone(meta)
	of, _ := meta["topicOf"].(object)
	of = maps.Clone(of)
	of["empty"] = true
	meta["topicOf"] = of
	return meta
}

// topicOf names the page and the topic that this page holds the content of, if any.
func topicOf(v *page.View) object {
	meta, _ := v.Content["meta"].(object)
	of, _ := meta["topicOf"].(object)
	return of
}

// meta is that of the topic's page. A page keeps what else it had.
func (l *leavingTopic) meta(ask TopicAsk, was object) object {
	meta := maps.Clone(was)
	if meta == nil {
		meta = object{"pageType": "blocks"}
	}
	blocks, _ := l.view.Content["blocks"].(object)
	meta["title"] = l.out.Title
	meta["topicOf"] = object{"page": ask.Page, "code": pageschema.TopicCodes(blocks)[ask.Topic]}
	props, _ := l.block["props"].(object)
	if delete(meta, "owner"); props["owner"] != nil {
		meta["owner"] = props["owner"]
	}
	return meta
}

// topicFiles gives the topic's page the files that its blocks show and the
// record of its comments. names has those that needed another ID there.
// The record's ID comes from what it says, so a try that was cut off is used again.
func (s *Server) topicFiles(ctx context.Context, topic string, l *leavingTopic, earlier string) (names map[string]string, record string, err error) {
	var files []wantedFile
	for _, d := range l.files {
		size, _ := pagemodel.Decimal(d.PlaintextBytes, true)
		files = append(files, wantedFile{d.AttachmentID, d.Filename, size, func() ([]byte, error) { return s.fileOf(ctx, l.out.Page, d.AttachmentID) }})
	}
	if l.record != nil {
		record = recordID(topic, l.record)
		files = append(files, wantedFile{record, pageschema.TopicRecord, uint64(len(l.record)), func() ([]byte, error) { return bytes.Clone(l.record), nil }})
	}
	if err = s.dropFiles(ctx, topic, files, earlier); err != nil {
		return nil, "", err
	}
	names, err = s.putFiles(ctx, topic, files)
	return names, record, err
}

// stillOn finds the files that the page lists since they went to the topic's page,
// where a second archive gave them another ID. The rest has to be put there.
func (s *Server) stillOn(ctx context.Context, page, topic string, files []wantedFile) (names map[string]string, rest []wantedFile, err error) {
	names = map[string]string{}
	if len(files) == 0 {
		return names, nil, nil
	}
	here, err := nativePage{s}.Capture(ctx, page)
	if err != nil {
		return nil, nil, err
	}
	there, err := nativePage{s}.Capture(ctx, topic)
	if err != nil {
		return nil, nil, err
	}
	from := map[string]string{}
	for _, d := range here.Listed {
		from[nameOn(there, topic, d.AttachmentID)] = d.AttachmentID
	}
	for _, f := range files {
		if id, listed := from[f.id]; !listed {
			rest = append(rest, f)
		} else if id != f.id {
			names[f.id] = id
		}
	}
	return names, rest, nil
}

func recordID(topic string, record []byte) string {
	return workID("topic-record", topic, string(record))
}

// dropFiles takes from the page of a topic that is open what a try listed that was
// cut off, unless it is wanted now. keep is the record that is there already.
func (s *Server) dropFiles(ctx context.Context, topic string, wanted []wantedFile, keep string) error {
	s.writer.Lock()
	defer s.writer.Unlock()
	defer s.pause(topic)()
	own, err := s.owner.ReadToWrite(ctx, topic)
	if err != nil {
		return err
	}
	cut, err := nativePage{s}.Capture(ctx, topic)
	if err != nil {
		return err
	}
	stay := map[string]bool{keep: true}
	for _, f := range wanted {
		stay[nameOn(cut, topic, f.id)] = true
	}
	meta, _ := own.Content["meta"].(object)
	meta = maps.Clone(meta)
	was, _ := meta["attachments"].([]any)
	left := []any{}
	for _, value := range was {
		if file, _ := value.(object); stay[str(file["attachmentId"])] {
			left = append(left, value)
		}
	}
	if len(left) == len(was) {
		return nil
	}
	if delete(meta, "attachments"); len(left) > 0 {
		meta["attachments"] = left
	}
	pub, err := s.wholeText(ctx, own, object{"html": "", "meta": meta, "blocks": own.Content["blocks"]})
	if err != nil || pub == nil {
		return err
	}
	return s.commitPages(ctx, []*page.Publication{pub})
}

// nameOn is the ID that a file gets on a page: its own, or another one if that was
// used there and is not listed any more.
func nameOn(cut objectchannel.Cut, id, file string) string {
	name := file
	for n := 0; cut.Used(name); n++ {
		name = workID("topic-file", id, file+strconv.Itoa(n))
	}
	return name
}

type wantedFile struct {
	id, name string
	bytes    uint64
	read     func() ([]byte, error)
}

// putFiles gives a page those of the files that it does not list yet, some at a
// time, so that not all are in memory. An ID that a try used which was cut off
// cannot be listed any more, and the file gets another one.
func (s *Server) putFiles(ctx context.Context, id string, files []wantedFile) (names map[string]string, err error) {
	names = map[string]string{}
	if len(files) == 0 {
		return names, nil
	}
	cut, err := nativePage{s}.Capture(ctx, id)
	if err != nil {
		return nil, err
	}
	listed := map[string]bool{}
	for _, d := range cut.Listed {
		listed[d.AttachmentID] = true
	}
	var missing []wantedFile
	var sizes []uint64
	for _, f := range files {
		name := nameOn(cut, id, f.id)
		if name != f.id {
			names[f.id] = name
		}
		if f.id = name; !listed[name] {
			missing, sizes = append(missing, f), append(sizes, f.bytes)
		}
	}
	if len(missing) == 0 {
		return names, nil
	}
	if room, err := pagefile.Room(cut.Listed, pagefile.PageBytes, sizes...); err != nil {
		return nil, err
	} else if !room {
		return nil, errTopicNoRoom // before any of them is on the page
	}
	client := s.objectClient(ctx)
	if client == nil {
		return nil, objectchannel.ErrUnavailable
	}
	// Nobody writes to the page, and List compares it again.
	target := objectchannel.Target{Current: func(context.Context, pagemodel.AttachmentDescriptor, string) error { return nil }}
	var some []objectchannel.File
	size := uint64(0)
	list := func() error {
		err := objectchannel.List(ctx, nativePage{s}, id, some, func(u objectchannel.Upload, sealed []byte) error {
			return client.Resume(ctx, target, u, sealed)
		})
		some, size = nil, 0
		return err
	}
	for _, f := range missing {
		if len(some) == 16 || len(some) > 0 && size+f.bytes > pagemodel.AttachmentPlaintextBytes {
			if err = list(); err != nil {
				return nil, err
			}
			// Time that runs out in a step leaves files that no page lists, so
			// none is begun late.
			if end, limited := ctx.Deadline(); limited && time.Until(end) < topicStep {
				return nil, errTopicUnfinished
			}
		}
		data, err := f.read()
		if err != nil {
			return nil, err
		}
		some, size = append(some, objectchannel.File{ID: f.id, Name: f.name, Data: data}), size+f.bytes
	}
	return names, list()
}

func (s *Server) fileOf(ctx context.Context, id, file string) ([]byte, error) {
	body, err := json.Marshal(AttachReadRequest{Version: 1, Page: id, Attachment: file})
	if err != nil {
		return nil, err
	}
	got, err := s.readAttachment(ctx, body)
	if err != nil {
		return nil, err
	}
	return base64.RawURLEncoding.DecodeString(got.(AttachmentRead).Bytes)
}

// commitArchive moves the text if the topic still has the files and the comments
// that its page got. If not, it returns what the topic has now.
func (s *Server) commitArchive(ctx context.Context, ask TopicAsk, was *leavingTopic, names map[string]string, record string, earlier page.Conversations) (bool, *leavingTopic, error) {
	s.writer.Lock()
	defer s.writer.Unlock()
	defer s.pause(ask.Page)()
	defer s.pause(ask.Topic)()
	l, err := s.readTopic(ctx, ask)
	if err != nil {
		return false, nil, err
	}
	if l.out.Changed {
		if _, err = l.remember(earlier); err != nil {
			return false, nil, err
		}
	}
	if !l.out.Changed || !was.sameBeside(l) {
		return !l.out.Changed, l, nil
	}
	own, err := s.owner.ReadToWrite(ctx, ask.Topic)
	if err != nil {
		return false, nil, err
	}
	old, _ := own.Content["meta"].(object)
	if record != "" && names[record] != "" {
		record = names[record]
	}
	blocks := pageschema.RenameFiles(l.held, names)
	line := object{"kind": "topic", "action": "topic.archive", "body": object{"id": ask.Topic, "by": ask.By}}
	return true, l, s.commitTopic(ctx, l.view, line, own, blocks, keepFiles(l.meta(ask, old), blocks, record))
}

// keepFiles keeps of a topic's page the files that its blocks show, and one more.
func keepFiles(meta, blocks object, record string) object {
	kept := []any{}
	list, _ := meta["attachments"].([]any)
	for _, value := range list {
		file, _ := value.(object)
		if id := str(file["attachmentId"]); id != "" && (id == record || pageschema.GuestFile(blocks, id)) {
			kept = append(kept, value)
		}
	}
	if delete(meta, "attachments"); len(kept) > 0 {
		meta["attachments"] = kept
	}
	return meta
}

// commitTopic writes the line and the topic's own page in one transaction. The
// caller has the writer, and both pages wait.
func (s *Server) commitTopic(ctx context.Context, v *page.View, line object, own *page.View, blocks, meta object) error {
	attribute(line, s.local.ID)
	first, err := s.owner.PrepareContent(ctx, v, s.local, pagemodel.NewGeneratedID(), pagedecoder.ContentEdit{Structured: line})
	if err != nil {
		return err
	}
	second, err := s.wholeText(ctx, own, object{"html": "", "meta": meta, "blocks": blocks})
	if err != nil {
		return err
	}
	pubs := []*page.Publication{first}
	if second != nil { // nothing changes on an empty topic's page
		pubs = append(pubs, second)
	}
	return s.commitPages(ctx, pubs)
}

func (s *Server) commitPages(ctx context.Context, pubs []*page.Publication) error {
	if err := func() error {
		s.hub.Lock()
		defer s.hub.Unlock()
		outcomes, _, err := s.owner.CommitTogether(ctx, pubs...)
		if err != nil {
			return err
		}
		for _, out := range outcomes {
			if out.Status == "rejected" && out.Code == "COLAB_CAPACITY" {
				return errTopicNoRoom
			}
			if out.Status != "committed" {
				return errTopicMoving
			}
		}
		for _, p := range pubs {
			s.announce(ctx, p)
		}
		return nil
	}(); err != nil {
		return err
	}
	s.settlePages(ctx, pubs)
	return nil
}

// settlePages follows a commit. The caller has the writer and not the hub.
func (s *Server) settlePages(ctx context.Context, pubs []*page.Publication) {
	for _, p := range pubs {
		// The open tabs of a page in the page store get it from this reading.
		_, _ = s.owner.Read(ctx, p.Manifest().PageID)
		s.combineTails(ctx, p.Manifest().PageID)
	}
}

func (s *Server) bringTopicBack(ctx context.Context, ask TopicAsk) (*TopicMoved, error) {
	if err := s.topicPageKept(ctx, ask.Topic); err != nil {
		return nil, err
	}
	there, err := s.pageThere(ctx, ask.Topic)
	if err != nil {
		return nil, err
	}
	if !there {
		return nil, errTopicUnknown
	}
	own, err := s.owner.Read(ctx, ask.Topic)
	if err != nil {
		return nil, err
	}
	home, err := s.pageThere(ctx, ask.Page)
	if err != nil {
		return nil, err
	}
	meta, _ := own.Content["meta"].(object)
	if topicOf(own) == nil && !home {
		// Somebody else has brought it back as a page of its own.
		if gone, err := s.owner.Store.PageDeleted(ctx, s.owner.Key, ask.Page); err != nil || gone {
			return &TopicMoved{Page: ask.Topic, Topic: ask.Topic, Title: str(meta["title"]), Apart: true}, err
		}
	}
	if !restsFor(own, ask.Page) || !home && !topicRests(own) {
		return nil, errTopicUnknown
	}
	held, _ := own.Content["blocks"].(object)
	out := &TopicMoved{Page: ask.Page, Topic: ask.Topic, Title: str(meta["title"]), Changed: true, Blocks: len(held)}
	// The record is only shown. A topic comes back also when it cannot be read
	// now, and its page keeps it then.
	record, unread := s.topicRecord(ctx, ask.Topic, own)
	out.Threads = len(record.Threads)
	files := []wantedFile{}
	for _, c := range own.AttachmentCandidates() {
		if d := c.Descriptor; c.Source == "document" && pageschema.GuestFile(held, d.AttachmentID) {
			size, _ := pagemodel.Decimal(d.PlaintextBytes, true)
			files = append(files, wantedFile{d.AttachmentID, d.Filename, size, func() ([]byte, error) { return s.fileOf(ctx, ask.Topic, d.AttachmentID) }})
		}
	}
	out.Files = len(files)
	if !home {
		out.Page, out.Apart, out.Record = ask.Topic, true, len(record.Threads) > 0
		if ask.Check {
			return out, nil
		}
		return out, s.ownPage(ctx, ask.Topic)
	}
	v, err := s.owner.Read(ctx, ask.Page)
	if err != nil {
		return nil, err
	}
	if v.Archived() {
		return nil, page.ErrArchived
	}
	if open(v, ask.Topic) {
		blocks, _ := v.Content["blocks"].(object)
		block, _ := blocks[ask.Topic].(object)
		text, _ := block["text"].(object)
		out.Title, out.Changed = str(text["s"]), false
		return out, nil
	}
	if !topicRests(own) {
		return nil, errTopicUnknown
	}
	if lockedIn(v, ask.Topic, held) {
		return nil, errTopicLocked
	}
	have := map[[2]string]bool{}
	for _, t := range v.Conversations().Threads {
		have[[2]string{t.Writer, t.Id}] = true
	}
	for _, t := range record.Threads {
		out.Record = out.Record || !have[[2]string{t.Writer, t.Id}]
	}
	if ask.Check {
		return out, nil
	}
	still, files, err := s.stillOn(ctx, ask.Page, ask.Topic, files)
	if err != nil {
		return nil, err
	}
	names, err := s.putFiles(ctx, ask.Page, files)
	if err != nil {
		return nil, err
	}
	maps.Copy(names, still)
	s.writer.Lock()
	defer s.writer.Unlock()
	defer s.pause(ask.Page)()
	defer s.pause(ask.Topic)()
	if v, err = s.owner.ReadToWrite(ctx, ask.Page); err != nil {
		return nil, err
	}
	if lockedIn(v, ask.Topic, held) { // taken while the files came
		return nil, errTopicLocked
	}
	if own, err = s.owner.ReadToWrite(ctx, ask.Topic); err != nil {
		return nil, err
	}
	of := topicOf(own)
	props := object{"code": of["code"], "archived": object{"at": json.Number(number(uint64(time.Now().UnixMilli()))), "by": "page"}}
	if meta["owner"] != nil {
		props["owner"] = meta["owner"]
	}
	line := object{"type": "topic", "props": props, "text": object{"s": meta["title"], "marks": []any{}}}
	edit := object{"kind": "topic", "action": "topic.unarchive", "body": object{"id": ask.Topic, "line": line, "blocks": pageschema.RenameFiles(held, names)}}
	rest := emptied(meta)
	keep := ""
	if out.Record || unread != nil { // the only copy of those comments
		keep = pageschema.TopicRecordOf(own.Content)
	}
	rest = keepFiles(rest, object{}, keep)
	return out, s.commitTopic(ctx, v, edit, own, object{}, rest)
}

func open(v *page.View, topic string) bool {
	blocks, _ := v.Content["blocks"].(object)
	block, _ := blocks[topic].(object)
	props, _ := block["props"].(object)
	return block["type"] == "topic" && props["archived"] == nil && block["deleted"] == nil
}

// topicRecord reads the comments that the archive kept.
func (s *Server) topicRecord(ctx context.Context, topic string, own *page.View) (page.Conversations, error) {
	var record page.Conversations
	id := pageschema.TopicRecordOf(own.Content)
	if id == "" {
		return record, nil
	}
	raw, err := s.fileOf(ctx, topic, id)
	if err != nil {
		return record, err
	}
	return record, json.Unmarshal(raw, &record)
}

// ownPage makes the topic's page an ordinary one, since the page that it was on
// is gone.
func (s *Server) ownPage(ctx context.Context, id string) error {
	s.writer.Lock()
	defer s.writer.Unlock()
	defer s.pause(id)()
	v, err := s.owner.ReadToWrite(ctx, id)
	if err != nil {
		return err
	}
	meta, _ := v.Content["meta"].(object)
	meta = maps.Clone(meta)
	delete(meta, "topicOf")
	pub, err := s.wholeText(ctx, v, object{"html": "", "meta": meta, "blocks": v.Content["blocks"]})
	if err != nil || pub == nil {
		return err
	}
	pub.EndsTopic = true
	return s.commitPages(ctx, []*page.Publication{pub})
}

// lineHome is the page that has the line of the archived topic whose page this
// is, or nothing. A page that cannot be read now has none, so who deletes it
// looks again.
func (s *Server) lineHome(ctx context.Context, id string) string {
	if !pagemodel.ValidGeneratedID(id) {
		return ""
	}
	v, err := s.owner.Read(ctx, id)
	if err != nil {
		return ""
	}
	return restingFrom(v)
}

func restingFrom(own *page.View) string {
	if !topicRests(own) {
		return ""
	}
	return str(topicOf(own)["page"])
}

func hasLine(v *page.View, topic string) bool {
	blocks, _ := v.Content["blocks"].(object)
	line, _ := blocks[topic].(object)
	props, _ := line["props"].(object)
	return props["archived"] != nil && line["deleted"] == nil
}

func (s *Server) lineHeld(v *page.View, home, topic string) error {
	switch {
	case s.owner.Away.Has(home):
		return pageowner.ErrShared
	case v.Archived():
		return topicRefusal(page.ErrArchived)
	case lockedIn(v, topic, nil):
		return errTopicLocked
	}
	return nil
}

// withoutLine prepares the edit that takes the line of an archived topic off its
// page, or nothing when there is no such line. The line goes with the topic's own
// page, as it would lead nowhere. The caller has the page's sharing lock and the
// writer, and has paused it.
func (s *Server) withoutLine(ctx context.Context, home, topic string) (*page.Publication, error) {
	if there, err := s.pageThere(ctx, home); err != nil || !there {
		return nil, err
	}
	v, err := s.owner.Read(ctx, home)
	if err != nil || !hasLine(v, topic) {
		return nil, err
	}
	if err = s.lineHeld(v, home, topic); err != nil {
		return nil, err
	}
	if v, err = s.owner.ReadToWrite(ctx, home); err != nil {
		return nil, err
	}
	edit := object{"kind": "blocks", "action": "block.batch", "body": object{"ops": []any{object{"op": "delete", "id": topic}}}}
	attribute(edit, s.local.ID)
	return s.owner.PrepareContent(ctx, v, s.local, pagemodel.NewGeneratedID(), pagedecoder.ContentEdit{Structured: edit})
}
