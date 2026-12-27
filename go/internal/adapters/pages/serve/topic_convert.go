package serve

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pagedecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/spacestore"
	"github.com/tmt-ninja/tmt/go/internal/pagemodel"
	"github.com/tmt-ninja/tmt/go/internal/pageschema"
)

// TopicsConverted answers a conversion of a page's marked headings to topic
// blocks, or of its topic blocks back.
type TopicsConverted struct {
	Page    string `json:"pageId"`
	Changed bool   `json:"changed"`
	Topics  int    `json:"topics"`
	// InCards are the codes of topics in cards, which stay headings.
	InCards []string `json:"inCards"`
	// Owned counts the topics that lose an agent of their own on the way back, and
	// Stay those that no heading can be made of now: archived or deleted ones.
	Owned int `json:"owned"`
	Stay  int `json:"stay"`

	Blocks    int `json:"blocks"`
	Threads   int `json:"threads"`
	Questions int `json:"questions"`
	Files     int `json:"files"`
	// List is the hash of every block, text, comment, answer and file, without what
	// marks a topic. It is the same before and after, both ways.
	List string `json:"list"`
}

var (
	errNoBlocks = codedError{http.StatusConflict, "COLAB_NOT_STRUCTURED", spacestore.ErrInvalid}
	// errTopicsDiffer stops a conversion that would change anything else, and
	// errTopicsUnsure says that the page is not what it should be after one.
	errTopicsDiffer = codedError{http.StatusConflict, "COLAB_TOPICS_DIFFER", spacestore.ErrInvalid}
	errTopicsUnsure = codedError{http.StatusConflict, "COLAB_TOPICS_UNSURE", spacestore.ErrInvalid}
)

// convertTopics does it in one change. The caller has the page's sharing lock.
func (s *Server) convertTopics(ctx context.Context, ask TopicAsk) (*TopicsConverted, error) {
	s.writer.Lock()
	defer s.writer.Unlock()
	defer s.pause(ask.Page)()
	v, err := s.owner.ReadToWrite(ctx, ask.Page)
	if err != nil {
		return nil, err
	}
	meta, _ := v.Content["meta"].(object)
	blocks, _ := v.Content["blocks"].(object)
	switch {
	case v.Archived():
		return nil, page.ErrArchived
	case meta["pageType"] != "blocks":
		return nil, errNoBlocks
	case meta["topicOf"] != nil:
		return nil, errTopicUnknown
	}
	for _, lock := range v.EditLocks() {
		if lock["released"] != true {
			return nil, errTopicLocked
		}
	}
	out := &TopicsConverted{Page: ask.Page, InCards: []string{}}
	var ops []any
	if ask.Operation == "convert" {
		var cards []string
		ops, cards = pageschema.TopicsToConvert(blocks)
		out.InCards, out.Topics = append(out.InCards, cards...), len(ops)
	} else {
		ops, out.Owned, out.Stay = pageschema.TopicsToRevert(blocks)
		out.Topics = len(ops) / 2
	}
	if err = s.listTopics(ctx, v, blocks, out); err != nil || len(ops) == 0 {
		return out, err
	}
	then, err := pageschema.TopicsApplied(blocks, ops)
	if err != nil {
		return nil, err
	}
	would := TopicsConverted{}
	if err = s.listTopics(ctx, v, then, &would); err != nil {
		return nil, err
	}
	if would.List != out.List {
		return nil, errTopicsDiffer
	}
	if out.Changed = true; ask.Check {
		return out, nil
	}
	edit := object{"kind": "blocks", "action": "block.batch", "body": object{"ops": ops}}
	attribute(edit, s.local.ID)
	p, err := s.owner.PrepareContent(ctx, v, s.local, pagemodel.NewGeneratedID(), pagedecoder.ContentEdit{Structured: edit})
	if err != nil {
		return nil, err
	}
	if err = s.commitPages(ctx, []*page.Publication{p}); err != nil {
		return nil, err
	}
	// And what the page says now, as everybody reads it.
	if v, err = s.owner.Read(ctx, ask.Page); err != nil {
		return nil, err
	}
	blocks, _ = v.Content["blocks"].(object)
	now := TopicsConverted{}
	if err = s.listTopics(ctx, v, blocks, &now); err != nil {
		return nil, err
	}
	if now.List != out.List {
		return nil, errTopicsUnsure
	}
	return out, nil
}

// listTopics counts and hashes what a page with these blocks has.
func (s *Server) listTopics(ctx context.Context, v *page.View, blocks object, out *TopicsConverted) error {
	questions, err := s.owner.QuestionStates(ctx, v, false)
	if err != nil {
		return err
	}
	files := []any{}
	for _, c := range v.AttachmentCandidates() {
		// Where it is read from names the page's revision, which every change moves.
		files = append(files, []any{c.Source, c.Descriptor})
	}
	raw, err := json.Marshal([]any{pageschema.AsideFromTopics(blocks), v.Content["meta"], v.Own, files, questions})
	if err != nil {
		return err
	}
	sum := sha256.Sum256(raw)
	out.List = hex.EncodeToString(sum[:])
	out.Blocks, out.Threads, out.Questions, out.Files = len(blocks), len(v.Conversations().Threads), len(questions), len(files)
	return nil
}
