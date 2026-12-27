package serve

import (
	"cmp"
	"context"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// ArchivedTopic is one row of the list of archived topics.
type ArchivedTopic struct {
	Topic string `json:"topicId"`
	Page  string `json:"pageId"`
	Code  string `json:"code"`
	Title string `json:"title"`
	// PageTitle is empty when the page is gone, and Gone says so.
	PageTitle string `json:"pageTitle"`
	Gone      bool   `json:"pageGone"`
}

// Topics is the answer to who asks for the archived topics.
type Topics struct {
	Topics []ArchivedTopic `json:"topics"`
	Unread int             `json:"unread"`
}

// ArchivedTopics lists every archived topic of the space, the newest first, or
// those of one page. It asks the topics' own pages, so a topic is in it as well
// when its page or its line was deleted. One that was brought back is not. Unread
// counts the topics' pages that cannot be read now.
func ArchivedTopics(ctx context.Context, o *page.Owner, of string) (*Topics, error) {
	c, err := o.Store.Catalog(ctx, o.Key)
	if err != nil {
		return nil, err
	}
	there := map[string]bool{}
	own := []colabstore.CatalogPage{}
	for _, p := range c.Pages {
		if there[p.ID] = true; p.Topic {
			own = append(own, p)
		}
	}
	updated := func(p colabstore.CatalogPage) int64 {
		if p.Updated == nil {
			return 0
		}
		return *p.Updated
	}
	slices.SortFunc(own, func(a, b colabstore.CatalogPage) int {
		return cmp.Or(cmp.Compare(updated(b), updated(a)), cmp.Compare(a.ID, b.ID))
	})
	homes := map[string]*page.View{}
	out := &Topics{Topics: []ArchivedTopic{}}
	for _, p := range own {
		v, err := o.Read(ctx, p.ID)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			out.Unread++
			continue
		}
		rests := topicOf(v)
		home := str(rests["page"])
		if !colabmodel.ValidGeneratedID(home) || of != "" && of != home || !topicRests(v) {
			continue
		}
		// The topic's own page is enough to know. The page that it was on only
		// adds its title, so one that cannot be read hides no topic.
		if _, read := homes[home]; there[home] && !read {
			homes[home], _ = o.Read(ctx, home)
		}
		row := ArchivedTopic{Topic: p.ID, Page: home, Code: str(rests["code"]), Title: titleOf(v), Gone: !there[home]}
		if on := homes[home]; on != nil {
			row.PageTitle = titleOf(on)
		}
		out.Topics = append(out.Topics, row)
	}
	return out, nil
}

func titleOf(v *page.View) string {
	meta, _ := v.Content["meta"].(object)
	return str(meta["title"])
}
