package colabcmd

import (
	"context"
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
