package pagecmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/serve"
	"github.com/tmt-ninja/tmt/go/internal/pagemodel"
	"github.com/tmt-ninja/tmt/go/internal/pageschema"
)

var errTopicUnknown = errors.New("COLAB_TOPIC_UNKNOWN")

// topic archives a topic of a page or brings it back.
func (c *command) topic(ctx context.Context, args []string) error {
	who, args, err := c.blockCaller(args)
	if err != nil {
		return err
	}
	if len(args) == 1 && args[0] == "ls" {
		return c.archivedTopics(ctx)
	}
	if len(args) > 0 && (args[0] == "convert" || args[0] == "revert") {
		return c.convertTopics(ctx, args)
	}
	check := len(args) == 4 && args[3] == "--check"
	if check {
		args = args[:3]
	}
	if len(args) != 3 || args[0] != "archive" && args[0] != "unarchive" {
		return errUsage
	}
	ask := serve.TopicAsk{Version: 1, Operation: args[0], Check: check}
	if ask.Page, ask.Topic, err = c.topicOn(ctx, args[1], args[2]); err != nil {
		return err
	}
	if ask.Operation == "archive" {
		ask.By = cmp.Or(who.name, "the owner")
	}
	moved, err := goOn("COLAB_TOPIC_UNFINISHED", func() (moved serve.TopicMoved, err error) {
		return moved, c.post(ctx, serve.TopicsPath, ask, &moved)
	})
	if err != nil {
		return err
	}
	if c.json {
		return c.print(moved)
	}
	return tellTopic(c.out, ask, moved)
}

// archivedTopics lists what can be brought back, also from a page that is gone.
func (c *command) archivedTopics(ctx context.Context) error {
	all, err := c.topicsArchivedOn(ctx, "")
	if err != nil {
		return err
	}
	if c.json {
		return c.print(all)
	}
	return tellTopics(c.out, all)
}

func tellTopics(out io.Writer, all *serve.Topics) error {
	lines := []string{}
	for _, t := range all.Topics {
		where := fmt.Sprintf("on page %q", t.PageTitle)
		if t.Gone {
			where = "its page is deleted"
		}
		lines = append(lines, fmt.Sprintf("%s  %q, %s\n  tmt page topic unarchive %s %s", t.Code, t.Title, where, t.Page, t.Topic))
	}
	if len(lines) == 0 && all.Unread == 0 {
		lines = append(lines, "No archived topics.")
	}
	switch {
	case all.Unread == 1:
		lines = append(lines, "1 archived topic cannot be read now. Run the command again in a moment.")
	case all.Unread > 1:
		lines = append(lines, fmt.Sprintf("%d archived topics cannot be read now. Run the command again in a moment.", all.Unread))
	}
	_, err := fmt.Fprintln(out, strings.Join(lines, "\n"))
	return err
}

func (c *command) topicsArchivedOn(ctx context.Context, id string) (all *serve.Topics, err error) {
	err = serve.ReadLocal(ctx, c.root, c.exe, func(o *page.Owner) error {
		all, err = serve.ArchivedTopics(ctx, o, id)
		return err
	})
	return all, err
}

// topicsStay is said before a page is deleted. One that cannot be read may be
// of this page too, so there is no number then.
func topicsStay(on *serve.Topics) string {
	count := len(on.Topics)
	switch {
	case on.Unread > 0:
		return " Archived topics stay: tmt page topic ls."
	case count == 0:
		return ""
	case count == 1:
		return " 1 archived topic stays: tmt page topic ls."
	}
	return fmt.Sprintf(" %d archived topics stay: tmt page topic ls.", count)
}

// topicOn finds a topic by its code or its ID, and its page. A page that is gone
// names nothing any more, so it takes both full IDs.
func (c *command) topicOn(ctx context.Context, selector, topic string) (string, string, error) {
	id, err := c.pageID(ctx, selector)
	if err != nil {
		if pagemodel.ValidGeneratedID(selector) && pagemodel.ValidGeneratedID(topic) {
			return selector, topic, nil
		}
		return "", "", err
	}
	found := []string{}
	err = serve.ReadLocal(ctx, c.root, c.exe, func(o *page.Owner) error {
		v, err := o.Read(ctx, id)
		if err != nil {
			return err
		}
		blocks, _ := v.Content["blocks"].(object)
		for block, code := range pageschema.TopicCodes(blocks) {
			if strings.EqualFold(topic, code) || block == topic || len(topic) >= 8 && strings.HasPrefix(block, topic) {
				found = append(found, block)
			}
		}
		return nil
	})
	if err != nil {
		return "", "", err
	}
	if len(found) == 0 && pagemodel.ValidGeneratedID(topic) {
		found = append(found, topic) // the line may be deleted
	}
	if len(found) != 1 {
		return "", "", errTopicUnknown
	}
	return id, found[0], nil
}

func tellTopic(out io.Writer, ask serve.TopicAsk, m serve.TopicMoved) error {
	archive := ask.Operation == "archive"
	said := []string{}
	say := func(format string, args ...any) { said = append(said, fmt.Sprintf(format, args...)) }
	switch {
	case !m.Changed && archive:
		say("The topic %q is archived already. Nothing was changed.", m.Title)
	case !m.Changed:
		say("The topic %q is not archived. Nothing was changed.", m.Title)
	case ask.Check && archive:
		say("Nothing was changed. This would archive the topic %q: %d blocks, %d files and %d comment threads leave the page, and one line stays.", m.Title, m.Blocks, m.Files, m.Threads)
	case ask.Check:
		say("Nothing was changed. This would bring back the topic %q: %d blocks and %d files.", m.Title, m.Blocks, m.Files)
	case archive:
		say("The topic %q is archived. Bring it back with: tmt page topic unarchive %s %s", m.Title, m.Page, m.Topic)
	default:
		say("The topic %q is back on page %s.", m.Title, m.Page)
	}
	if m.Changed && m.Questions > 0 {
		say("%d of its questions have no answer yet.", m.Questions)
	}
	if m.Changed && m.Apart {
		say("Its page is gone, so the topic becomes a page of its own.")
	}
	if m.Changed && m.Record {
		say("Its earlier comments stay only as a record.")
	}
	_, err := fmt.Fprintln(out, strings.Join(said, "\n"))
	return err
}

// goOn asks again where one request ran out of time, as with many files. code is
// what the refusal says then.
func goOn[T any](code string, ask func() (T, error)) (out T, err error) {
	for range 10 {
		out, err = ask()
		if refused := (refusal{}); !errors.As(err, &refused) || refused.code != code {
			break
		}
	}
	return out, err
}
