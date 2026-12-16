package colabcmd

import (
	"context"
	"slices"
	"strconv"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

// threadStatus publishes one local-device Resolve or Reopen. Already in that
// state is a no-op; agent CLI actions notify no one.
func (c *command) threadStatus(ctx context.Context, verb, selector, thread string) error {
	var id string
	err := serve.ReadLocal(ctx, c.root, c.exe, func(o *page.Owner) error {
		catalog, err := o.Store.Catalog(ctx, o.Key)
		if err != nil {
			return err
		}
		id, err = resolvePage(catalog, selector)
		return err
	})
	if err != nil {
		return err
	}
	edit := page.StatusEdit{Thread: thread, ActionID: newID(), At: strconv.FormatInt(time.Now().UnixMilli(), 10), Resolved: verb == "resolve", AgentName: serve.PublisherLabel(c.core, c.stop.Load)}
	var space string
	var action object
	operation := newID()
	out, err := serve.Publish(ctx, c.root, c.exe, id, func(o *page.Owner, v *page.View, w page.Writer) (*page.Publication, error) {
		space = o.Key.SpaceID()
		p, a, e := o.PrepareStatus(ctx, v, w, operation, edit)
		action = a
		return p, e
	})
	if err != nil {
		return err
	}
	result := object{"spaceId": space, "pageId": id, "threadId": thread, "resolved": edit.Resolved, "changed": action != nil, "operationId": nil, "action": nil}
	if action != nil {
		if out.Status != "committed" {
			return colabstore.ErrConflict
		}
		result["operationId"], result["action"] = operation, action
	}
	return c.print(result)
}

// A batch ask may have replies on several threads. A message ID is
// meaningful only in the namespace of its writer.
func selectThread(c *page.Conversations, id string) bool {
	c.Threads = slices.DeleteFunc(c.Threads, func(t page.Thread) bool { return t.Id != id })
	if len(c.Threads) == 0 {
		return false
	}
	comments := make(map[page.Reference]bool)
	for _, m := range c.Threads[0].Comments {
		comments[page.Reference{Writer: m.Writer, Id: m.Id}] = true
	}
	c.Asks = slices.DeleteFunc(c.Asks, func(a page.Ask) bool {
		if a.Thread == id {
			return false
		}
		if len(a.MessageIDs) > 1 {
			for _, msg := range a.MessageIDs {
				if comments[page.Reference{Writer: a.Writer, Id: msg}] {
					return false
				}
			}
		}
		return true
	})
	return true
}
