package colabcmd

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageops"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

var errLockRequired = errors.New("COLAB_LOCK_REQUIRED")

const (
	// A place is a run of neighbouring blocks: one frame on the page.
	lockPlaces = 8
	lockBlocks = 256
	rootBlock  = "root"
)

// blockCaller is who a block command acts for. Only an agent needs a lock.
type blockCaller struct {
	agent    bool
	id, name string
	// as is the --as part of a command that this caller can run, empty in its own pane.
	as string
}

// blockCaller takes --as from args: a job outside a pane names itself with it.
func (c *command) blockCaller(args []string) (blockCaller, []string, error) {
	who := blockCaller{agent: os.Getenv("TMT_AGENT") != ""}
	name, rest := "", []string{}
	for i := 0; i < len(args); i++ {
		value, joined := strings.CutPrefix(args[i], "--as=")
		if args[i] == "--as" && i+1 < len(args) {
			i++
			value, joined = args[i], true
		}
		if !joined {
			rest = append(rest, args[i])
			continue
		}
		if name != "" || value == "" {
			return who, nil, errInputInvalid
		}
		name = value
	}
	if name != "" {
		identity, err := serve.LookupIdentity(c.core, name, c.stop.Load)
		if err != nil {
			return who, nil, err
		}
		who.agent, who.id, who.name = true, identity["id"].(string), identity["name"].(string)
		who.as = " --as '" + strings.ReplaceAll(who.name, "'", `'\''`) + "'"
	} else if who.agent {
		id, label, err := serve.EditCaller(c.core, c.stop.Load)
		if err != nil {
			return who, nil, err
		}
		if id != "" {
			who.id, who.name = id, *label
		}
	}
	return who, rest, nil
}

func errUnnamed() error {
	return fmt.Errorf("%w: TMT cannot tell which agent runs this command, so nobody could be named on the page. Add --as NAME with your TMT identity to this command and to the block lock before it, or run it in the agent's own pane.", errNoHolder)
}

func parentOf(blocks object, id string) string {
	block, _ := blocks[id].(object)
	parent, _ := block["parent"].(string)
	return parent
}

// covers reports whether a lock on ids holds block: the block itself or one it is in.
func covers(blocks object, ids map[string]bool, block string) bool {
	for range len(blocks) + 1 {
		if ids[block] {
			return true
		}
		if block = parentOf(blocks, block); block == "" || block == rootBlock {
			return false
		}
	}
	return false
}

func targetBlocks(target object) map[string]bool {
	ids := map[string]bool{}
	named, _ := target["blocks"].([]any)
	for _, raw := range named {
		id, _ := raw.(string)
		ids[id] = true
	}
	return ids
}

// siblings lists the blocks drawn in one container, in page order.
func siblings(blocks object, parent string) []string {
	ids := []string{}
	for id, raw := range blocks {
		block, _ := raw.(object)
		if block["parent"] == parent && block["deleted"] == nil && block["type"] != "row" {
			ids = append(ids, id)
		}
	}
	slices.SortFunc(ids, func(a, b string) int {
		x, _ := blocks[a].(object)["pos"].(string)
		y, _ := blocks[b].(object)["pos"].(string)
		return cmp.Or(cmp.Compare(x, y), cmp.Compare(a, b))
	})
	return ids
}

// places counts the runs of neighbours in ids, without blocks inside another
// locked block. The page may draw runs that are close together as one region.
func places(blocks object, ids map[string]bool) int {
	parents := map[string]bool{}
	count := 0
	for id := range ids {
		parent := parentOf(blocks, id)
		if covers(blocks, ids, parent) {
			continue
		}
		if block, _ := blocks[id].(object); block["deleted"] != nil || block["type"] == "row" {
			count++
			continue
		}
		parents[parent] = true
	}
	for parent := range parents {
		before := false
		for _, id := range siblings(blocks, parent) {
			if ids[id] && !before {
				count++
			}
			before = ids[id]
		}
	}
	return count
}

// lockedFor lists the blocks an op needs a lock on, before the batch itself
// adds any: those it names, and for an insert the one it goes next to.
func lockedFor(blocks object, ops []any, attachments object) []string {
	needed := []string{}
	added := map[string]bool{}
	need := func(id string) {
		if id != "" && id != rootBlock && !added[id] && blocks[id] != nil && !slices.Contains(needed, id) {
			needed = append(needed, id)
		}
	}
	for _, raw := range ops {
		op, _ := raw.(object)
		id, _ := op["id"].(string)
		if op["op"] != "insert" {
			need(id)
			if op["op"] != "move" {
				continue
			}
		}
		parent, _ := op["parent"].(string)
		after, placed := op["after"]
		switch near, _ := after.(string); {
		case near != "":
			need(near)
		case parent != "" && parent != rootBlock:
			need(parent)
		case op["op"] == "insert":
			if top := siblings(blocks, rootBlock); len(top) > 0 {
				if placed {
					need(top[0])
				} else {
					need(top[len(top)-1])
				}
			}
		}
		if op["op"] == "insert" {
			added[id] = true
		}
	}
	removed, _ := attachments["remove"].([]any)
	for _, raw := range removed {
		file, _ := raw.(string)
		for id, block := range blocks {
			if text, err := json.Marshal(block); err == nil && file != "" && strings.Contains(string(text), file) {
				need(id)
			}
		}
	}
	return needed
}

// requireBlockLock refuses an agent's change to a block it has not locked. It
// returns the caller's locks on the page, which the change releases.
func requireBlockLock(v *page.View, id string, who blockCaller, ops []any, attachments object) ([]string, error) {
	if !who.agent {
		return nil, nil
	}
	if who.id == "" {
		return nil, errUnnamed()
	}
	blocks, _ := v.Content["blocks"].(object)
	held := map[string]bool{}
	release := []string{}
	whole := false
	for _, lock := range v.EditLocks() {
		if lock["released"] == true || lockHolder(lock) != who.id {
			continue
		}
		release = append(release, lock["lockId"].(string))
		target := lock["target"].(object)
		whole = whole || target["whole"] == true
		for block := range targetBlocks(target) {
			held[block] = true
		}
	}
	missing := false
	needed := lockedFor(blocks, ops, attachments)
	for _, block := range needed {
		missing = missing || !whole && !covers(blocks, held, block)
	}
	if !missing {
		return release, nil
	}
	// A new lock replaces the old one, so the command names every block.
	return nil, fmt.Errorf("%w: Lock the blocks first, so people see where you work: tmt colab block lock %s %s%s", errLockRequired, id, strings.Join(needed, " "), who.as)
}

func (c *command) blockLock(ctx context.Context, id string, args []string) error {
	who, args, err := c.blockCaller(args)
	if err != nil {
		return err
	}
	if len(args) == 0 || len(args) > lockBlocks || slices.ContainsFunc(args, func(arg string) bool { return strings.HasPrefix(arg, "--") }) {
		return fmt.Errorf("%w: Name the blocks to lock: tmt colab block lock PAGE BLOCK...", errInputInvalid)
	}
	if who.id == "" {
		// A person may lock too, under the identity of their pane.
		named, label, err := serve.EditCaller(c.core, c.stop.Load)
		if err != nil {
			return err
		}
		if named == "" {
			return errUnnamed()
		}
		who.id, who.name = named, *label
	}
	var count, frames int
	result, err := c.publishLocks(ctx, id, func(v *page.View, local string) (lockChange, error) {
		blocks, ok := v.Content["blocks"].(object)
		if !ok {
			return lockChange{}, errNotStructured
		}
		ids := map[string]bool{}
		named := []any{}
		for _, arg := range args {
			key, e := pageops.Resolve(id, blocks, arg)
			if e != nil {
				return lockChange{}, e
			}
			if blocks[key] == nil {
				return lockChange{}, pageops.ErrNoBlock
			}
			if !ids[key] {
				ids[key] = true
				named = append(named, key)
			}
		}
		if count, frames = len(named), places(blocks, ids); frames > lockPlaces {
			return lockChange{}, fmt.Errorf("%w: These blocks are in %d separate places; one lock takes at most %d. Lock and change fewer places at a time.", colabstore.ErrCapacity, frames, lockPlaces)
		}
		if e := c.othersHold(ctx, v, local, id, who.id, blocks, ids); e != nil {
			return lockChange{}, e
		}
		release, e := c.goneLocks(ctx, v, local, who.id)
		return lockChange{holder: object{"id": who.id, "name": who.name}, target: object{"blocks": named}, release: release}, e
	})
	if err != nil {
		return err
	}
	lockID := ""
	for _, lock := range result.Locks {
		if lock["released"] == false {
			lockID = lock["lockId"].(string)
		}
	}
	if c.json {
		return c.print(object{"pageId": id, "lockId": lockID, "blocks": count, "places": frames, "holder": who.name, "revision": result.Revision})
	}
	_, err = fmt.Fprintf(c.out, "BLOCKS LOCKED\npage: %s\nlock: %s · %s · %d blocks\nYour next change on this page releases it. To give it up: tmt colab block unlock %s%s\n", id, lockID, who.name, count, id, who.as)
	return err
}

// othersHold refuses blocks that another live agent has locked.
func (c *command) othersHold(ctx context.Context, v *page.View, local, id, caller string, blocks object, ids map[string]bool) error {
	for _, lock := range c.visibleLocks(ctx, v, local) {
		if lockHolder(lock) == caller {
			continue
		}
		target := lock["target"].(object)
		theirs := targetBlocks(target)
		clash := target["whole"] == true
		for block := range ids {
			clash = clash || covers(blocks, theirs, block)
		}
		for block := range theirs {
			clash = clash || covers(blocks, ids, block)
		}
		if clash {
			return fmt.Errorf("%w: %s is changing these blocks. Wait for it to finish or change other blocks; if it is gone, run tmt colab block unlock %s %s --stale.", errRegionLocked, lock["holder"].(object)["name"], id, lock["lockId"])
		}
	}
	return nil
}

// goneLocks lists this machine's locks whose holder is observed gone; a new
// lock clears them.
func (c *command) goneLocks(ctx context.Context, v *page.View, local, caller string) ([]string, error) {
	var old []object
	for _, lock := range v.EditLocks() {
		if lock["released"] == false && lockHolder(lock) != caller && lock["senderDevice"] == local {
			old = append(old, lock)
		}
	}
	if len(old) == 0 {
		return nil, nil
	}
	states, err := serve.LockPresence(ctx, c.core)
	if err != nil {
		return nil, err
	}
	var gone []string
	for _, lock := range old {
		if state := lockState(lock, local, states); state == "offline" || state == "ended" {
			gone = append(gone, lock["lockId"].(string))
		}
	}
	return gone, nil
}
