package colabcmd

import (
	"context"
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

// places counts the runs of neighbours in ids, without blocks inside another
// locked block. The page may draw runs that are close together as one region.
func places(blocks object, ids map[string]bool) int {
	parents := map[string]bool{}
	count := 0
	for id := range ids {
		parent := pageops.ParentOf(blocks, id)
		if pageops.Covers(blocks, ids, parent) {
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
		for _, id := range pageops.Siblings(blocks, parent) {
			if ids[id] && !before {
				count++
			}
			before = ids[id]
		}
	}
	return count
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
	release, needed, held := pageops.Locked(v.EditLocks(), who.id, blocks, ops, attachments)
	if held {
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
	choose := func(v *page.View, local string) (lockChange, error) {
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
	}
	result, err := c.askForLock(ctx, id, who, choose)
	if err == nil && result == nil {
		var made lockResult
		made, err = c.publishLocks(ctx, id, choose)
		result = &made
	}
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

// askForLock lets the running serve make the lock together with those of other
// agents that wait. It returns nil when the command has to make it.
func (c *command) askForLock(ctx context.Context, id string, who blockCaller, choose func(*page.View, string) (lockChange, error)) (*lockResult, error) {
	for range 3 {
		if !serve.Answers(c.root) {
			return nil, nil
		}
		ask := serve.CommandLock{Page: id, Holder: who.id, Name: who.name}
		if err := serve.ReadLocal(ctx, c.root, c.exe, func(o *page.Owner) error {
			v, err := o.Read(ctx, id)
			if err != nil {
				return err
			}
			local, seed, err := o.Store.LocalWriter(ctx, o.Key)
			clear(seed[:])
			if err != nil {
				return err
			}
			change, err := choose(v, local)
			if err != nil {
				return err
			}
			for _, block := range change.target["blocks"].([]any) {
				ask.Blocks = append(ask.Blocks, block.(string))
			}
			ask.Release = change.release
			for _, lock := range v.EditLocks() {
				if lock["released"] == false && lockHolder(lock) != who.id {
					ask.Seen = append(ask.Seen, lock["lockId"].(string))
				}
			}
			return nil
		}); err != nil {
			return nil, err
		}
		made, err := serve.LockBlocks(ctx, c.root, ask)
		if err != nil {
			return nil, err
		}
		if made != nil {
			return &lockResult{Page: id, Changed: true, Revision: made.Revision, Locks: []object{{"lockId": made.Lock, "released": false}}}, nil
		}
	}
	return nil, nil
}

// othersHold refuses blocks that another live agent has locked.
func (c *command) othersHold(ctx context.Context, v *page.View, local, id, caller string, blocks object, ids map[string]bool) error {
	for _, lock := range c.visibleLocks(ctx, v, local) {
		if lockHolder(lock) == caller {
			continue
		}
		if pageops.Clash(blocks, lock, ids) {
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
