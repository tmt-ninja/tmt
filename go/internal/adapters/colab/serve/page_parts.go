package serve

import (
	"encoding/json"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// changeBytes is the most that one change of a tab may take: what one batch may
// hold, and room for what names it.
const changeBytes = colabschema.BlockBatchBytes + 64<<10

// partWait is how long the next part of a change may take.
var partWait = 30 * time.Second

// changeParts puts together the one change that a connection is sending in
// parts. The caller has admitted the sender for each part before it comes here.
type changeParts struct {
	raw         []byte
	next, count int // no change is under way while count is 0
	late        *time.Timer
}

// take returns the change that a frame holds, or that its part completes, and
// nothing while parts are missing. The first part's count says how large the
// change is, so one that is too large is refused before anything of it is kept.
// end is called if no other part comes.
func (c *changeParts) take(whole json.RawMessage, index, count int, bytes string, end func()) (_ json.RawMessage, err error) {
	defer func() {
		if err != nil {
			c.drop()
		}
	}()
	if whole != nil {
		if c.count > 0 {
			return nil, colabstore.ErrInvalid
		}
		return whole, nil
	}
	if index != c.next || c.count != 0 && count != c.count || count < 1 || index >= count || count > (changeBytes+chunkSize-1)/chunkSize {
		return nil, colabstore.ErrInvalid
	}
	part, ok := colabmodel.Binary(bytes, chunkSize)
	if !ok || len(part) == 0 || index+1 < count && len(part) != chunkSize {
		return nil, colabstore.ErrInvalid
	}
	if c.late != nil {
		c.late.Stop()
	}
	c.raw, c.next, c.count = append(c.raw, part...), index+1, count
	if c.next < count {
		c.late = time.AfterFunc(partWait, end)
		return nil, nil
	}
	raw := c.raw
	c.drop()
	// As a whole frame is read: no key twice, at any depth.
	err = strict(raw, &whole)
	return whole, err
}

func (c *changeParts) drop() {
	if c.late != nil {
		c.late.Stop()
	}
	*c = changeParts{}
}
