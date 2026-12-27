package serve

import (
	"cmp"
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// namedTopicsPath reads the topics of the space that a code names.
const namedTopicsPath = "/api/topics/named/"

const maxNamedTopics = 20

var topicSelector = regexp.MustCompile(`^T-[0-9A-F]{4,32}$`)

type namedTopic struct {
	Page     string `json:"pageId"`
	ID       string `json:"topicId"`
	Code     string `json:"code"`
	Title    string `json:"title"`
	Archived bool   `json:"archived"`
}
type namedTopics struct {
	Topics []namedTopic `json:"topics"`
	More   bool         `json:"more"`
}

// pageTopics are the topics of a page at one revision. They are read from the
// page and kept nowhere else, so they never have to be mended.
type pageTopics struct {
	revision string
	topics   []namedTopic
}

// topicsOf are the open topics on a page, or the one that the page itself is
// since it was archived. The line that an archived one left is not one.
func topicsOf(id string, v *page.View) []namedTopic {
	meta, _ := v.Content["meta"].(object)
	if of, _ := meta["topicOf"].(object); of != nil {
		code, _ := of["code"].(string)
		title, _ := meta["title"].(string)
		return []namedTopic{{Page: id, ID: id, Code: code, Title: title, Archived: true}}
	}
	var out []namedTopic
	blocks, _ := v.Content["blocks"].(object)
	for key, code := range colabschema.TopicCodes(blocks) {
		block, _ := blocks[key].(object)
		props, _ := block["props"].(object)
		if block["type"] != "topic" || props["archived"] != nil {
			continue
		}
		text, _ := block["text"].(object)
		title, _ := text["s"].(string)
		out = append(out, namedTopic{Page: id, ID: key, Code: code, Title: title})
	}
	return out
}

func (s *Server) rememberTopics(id string, v *page.View) []namedTopic {
	found := pageTopics{v.Revision, topicsOf(id, v)}
	s.activity.mu.Lock()
	defer s.activity.mu.Unlock()
	if s.activity.topics == nil {
		s.activity.topics = map[string]pageTopics{}
	}
	s.activity.topics[id] = found
	return found.topics
}

// namedTopics answers what a code names in the space: the topics that have it,
// or else those whose ID starts so. A page that cannot be read fails the
// answer, since "no such topic" would then not be known.
func (s *Server) namedTopics(ctx context.Context, selector string) (*namedTopics, error) {
	out := &namedTopics{Topics: []namedTopic{}}
	selector = strings.ToUpper(selector)
	if !topicSelector.MatchString(selector) {
		return out, nil
	}
	c, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	var exact, starts []namedTopic
	for _, p := range c.Pages {
		if p.Revision == "" {
			continue
		}
		s.activity.mu.Lock()
		known, ok := s.activity.topics[p.ID]
		s.activity.mu.Unlock()
		if !ok || known.revision != p.Revision {
			v, err := s.owner.Read(ctx, p.ID)
			if err != nil {
				return nil, err
			}
			known.topics = s.rememberTopics(p.ID, v)
		}
		for _, topic := range known.topics {
			if topic.Code == selector {
				exact = append(exact, topic)
			} else if strings.HasPrefix("T-"+colabschema.TopicDigits(topic.ID), selector) {
				starts = append(starts, topic)
			}
		}
	}
	if len(exact) == 0 {
		exact = starts
	}
	slices.SortFunc(exact, func(a, b namedTopic) int {
		return cmp.Or(cmp.Compare(a.ID, b.ID), cmp.Compare(a.Page, b.Page))
	})
	if out.More = len(exact) > maxNamedTopics; out.More {
		exact = exact[:maxNamedTopics]
	}
	for _, topic := range exact {
		topic.Title = colabstore.DisplayTitle(topic.Title)
		out.Topics = append(out.Topics, topic)
	}
	return out, nil
}
