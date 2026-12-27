package pagecmd

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/serve"
)

// convertTopics makes topics of a page's marked headings, or headings of its
// topics again. The first needs a backup of the space, which it makes and checks.
func (c *command) convertTopics(ctx context.Context, args []string) error {
	args = withoutJSON(args)
	convert := args[0] == "convert"
	check := len(args) == 3 && args[2] == "--check"
	backup := convert && len(args) == 4 && args[2] == "--backup" && args[3] != "" && !strings.HasPrefix(args[3], "-")
	if !check && !backup && (convert || len(args) != 2) {
		return errUsage
	}
	id, err := c.pageID(ctx, args[1])
	if err != nil {
		return err
	}
	ask := serve.TopicAsk{Version: 1, Operation: args[0], Page: id, Check: true}
	would := serve.TopicsConverted{}
	if err = c.post(ctx, serve.TopicsPath, ask, &would); err != nil {
		return err
	}
	saved := ""
	if !check && would.Changed {
		if backup {
			report, err := serve.Backup(ctx, c.root, c.exe, c.core, args[3])
			if err != nil {
				return err
			}
			saved = report.Folder
		}
		ask.Check, would = false, serve.TopicsConverted{}
		if err = c.post(ctx, serve.TopicsPath, ask, &would); err != nil {
			return err
		}
	}
	if c.json {
		return c.print(struct {
			serve.TopicsConverted
			Checked bool   `json:"checkOnly"`
			Backup  string `json:"backup,omitempty"`
		}{would, check, saved})
	}
	return tellConverted(c.out, convert, check, saved, would)
}

func tellConverted(out io.Writer, convert, check bool, saved string, m serve.TopicsConverted) error {
	said := []string{}
	say := func(format string, args ...any) { said = append(said, fmt.Sprintf(format, args...)) }
	from, to := "marked headings", "topics"
	if !convert {
		from, to = to, from
	}
	switch {
	case !m.Changed:
		say("Nothing to change: this page has no %s that can become %s.", from, to)
	case check:
		say("Nothing was changed. This would turn %d %s into %s.", m.Topics, from, to)
	default:
		say("Turned %d %s into %s.", m.Topics, from, to)
	}
	if m.Changed {
		say("The same before and after: %d blocks, %d comment threads, %d questions and %d files (list %.12s).", m.Blocks, m.Threads, m.Questions, m.Files, m.List)
	}
	if len(m.InCards) > 0 {
		say("In cards, so they stay marked headings: %s.", strings.Join(m.InCards, ", "))
	}
	if m.Owned > 0 {
		say("%d of them have an agent of their own, which a heading cannot have: the page's Owner gets what is new there.", m.Owned)
	}
	if m.Stay > 0 {
		say("%d archived or deleted topics stay as they are.", m.Stay)
	}
	if saved != "" {
		say("Backup: %s", saved)
	}
	if convert && !check && m.Changed {
		say("Back again: tmt page topic revert %s", m.Page)
	}
	_, err := fmt.Fprintln(out, strings.Join(said, "\n"))
	return err
}
