package colabcmd

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

var (
	errRegionLocked = errors.New("COLAB_REGION_LOCKED")
	errLockHeld     = errors.New("COLAB_LOCK_HELD")
	errNoHolder     = errors.New("COLAB_IDENTITY_REQUIRED")
)

func lockHolder(lock object) string { return lock["holder"].(object)["id"].(string) }
func lockState(lock object, local string, states map[string]string) string {
	if state := states[lockHolder(lock)]; state != "" {
		return state
	}
	if states != nil && lock["senderDevice"] == local {
		return "ended"
	}
	return "unknown"
}
func (c *command) visibleLocks(ctx context.Context, v *page.View, local string) []object {
	var live []object
	for _, lock := range v.EditLocks() {
		if lock["released"] == false {
			live = append(live, lock)
		}
	}
	if len(live) == 0 {
		return nil
	}
	states, _ := serve.LockPresence(ctx, c.core)
	visible := live[:0]
	for _, lock := range live {
		switch lockState(lock, local, states) {
		case "active", "unknown":
			visible = append(visible, lock)
		}
	}
	return visible
}

type lockChange struct {
	holder, target object
	release        []string
}
type lockResult struct {
	Space     string   `json:"spaceId"`
	Page      string   `json:"pageId"`
	Changed   bool     `json:"changed"`
	Locks     []object `json:"locks"`
	Operation *string  `json:"operationId"`
	Revision  string   `json:"revision"`
}

// publishLocks selects and signs on one snapshot, so a stale commit or a lost
// reply cannot authorize clearing a newer lock. When another save came first
// nothing was written, and it selects again.
func (c *command) publishLocks(ctx context.Context, id string, selectChange func(*page.View, string) (lockChange, error)) (lockResult, error) {
	for start := time.Now(); ; {
		result, err := c.publishLocksOnce(ctx, id, selectChange)
		if !errors.Is(err, serve.ErrStaleBase) || time.Since(start) > serve.WriteWait || serve.Pause(ctx) != nil {
			return result, err
		}
	}
}

func (c *command) publishLocksOnce(ctx context.Context, id string, selectChange func(*page.View, string) (lockChange, error)) (lockResult, error) {
	result := lockResult{Page: id}
	op := newID()
	out, err := serve.Publish(ctx, c.root, c.exe, id, func(o *page.Owner, v *page.View, w page.Writer) (*page.Publication, error) {
		if result.Revision != "" && result.Revision != v.Revision {
			return nil, serve.ErrStaleBase
		}
		result.Revision = v.Revision
		result.Space = o.Key.SpaceID()
		change, e := selectChange(v, w.ID)
		if e != nil {
			return nil, e
		}
		records, e := v.LockRecords(w.ID, change.release, change.holder, change.target, newID())
		if e != nil {
			return nil, e
		}
		result.Locks = make([]object, 0, len(records))
		for _, r := range records {
			result.Locks = append(result.Locks, r.Value)
		}
		if len(records) == 0 {
			return nil, nil
		}
		result.Operation = &op
		return o.PrepareOwn(ctx, v, w, op, records)
	})
	if err == nil {
		result.Revision = out.Revision
		result.Changed = out.Status == "committed"
	}
	return result, err
}

func (c *command) pageLock(ctx context.Context, verb, selector string, args []string) error {
	var find, prefix string
	var stale bool
	var change lockChange
	if verb == "lock" {
		switch {
		case len(args) == 1 && args[0] == "--whole":
			change.target = object{"whole": true}
		case len(args) == 2 && args[0] == "--find":
			find = args[1]
		case len(args) == 1 && strings.HasPrefix(args[0], "--find="):
			find = strings.TrimPrefix(args[0], "--find=")
		default:
			return errInputInvalid
		}
		if change.target == nil && (find == "" || len(find) > 16<<10) {
			return errInputInvalid
		}
	} else {
		for _, arg := range args {
			if arg == "--stale" && !stale {
				stale = true
				continue
			}
			if prefix != "" || len(arg) < 8 || len(arg) > 36 || strings.Trim(arg, "0123456789abcdef-") != "" {
				return errInputInvalid
			}
			prefix = arg
		}
	}
	id, err := c.expandPageID(ctx, selector)
	if err != nil {
		return err
	}
	var caller string
	if !stale {
		who, name := c.caller.id, &c.caller.name
		if who == "" {
			if who, name, err = serve.EditCaller(c.core, c.stop.Load); err != nil {
				return err
			}
		}
		if who == "" {
			return errNoHolder
		}
		caller = who
		if verb == "lock" {
			change.holder = object{"id": who, "name": *name}
		}
	}
	result, err := c.publishLocks(ctx, id, func(v *page.View, local string) (lockChange, error) {
		edit := change
		if meta, _ := v.Content["meta"].(object); verb == "lock" && meta["pageType"] == "blocks" {
			return edit, fmt.Errorf("%w: This is a page of blocks. Lock the blocks you change: tmt colab block lock %s BLOCK...", errInputInvalid, id)
		}
		if find != "" {
			source, _ := v.Content["html"].(string)
			if strings.Count(source, find) != 1 {
				return edit, fmt.Errorf("%w: The lock passage must occur exactly once.", errInputInvalid)
			}
			before, after, _ := strings.Cut(source, find)
			left, right := []rune(before), []rune(after)
			edit.target = object{"exact": find, "prefix": string(left[max(0, len(left)-32):]), "suffix": string(right[:min(32, len(right))])}
		}
		matches := 0
		foreign := false
		var candidates []object
		for _, lock := range v.EditLocks() {
			if !strings.HasPrefix(lock["lockId"].(string), prefix) {
				continue
			}
			matches++
			own := lockHolder(lock) == caller
			if verb == "lock" && (own || lock["senderDevice"] != local) {
				continue
			}
			if verb == "unlock" && !stale && !own {
				foreign = true
				continue
			}
			if lock["released"] == false {
				candidates = append(candidates, lock)
			}
		}
		if prefix != "" {
			if matches != 1 {
				return edit, says(errInputInvalid, "No lock was given up: the page has no lock %s, or more than one that starts so. tmt colab show PAGE --json lists them under editLocks.", prefix)
			}
			if foreign {
				return edit, errLockHeld
			}
		}
		var states map[string]string
		if len(candidates) > 0 && (stale || verb == "lock") {
			var e error
			states, e = serve.LockPresence(ctx, c.core)
			if e != nil {
				return edit, e
			}
		}
		for _, lock := range candidates {
			state := lockState(lock, local, states)
			if stale && state == "active" {
				if prefix != "" {
					return edit, errLockHeld
				}
				continue
			}
			if verb == "lock" && state != "offline" && state != "ended" {
				continue
			}
			edit.release = append(edit.release, lock["lockId"].(string))
		}
		return edit, nil
	})
	if err != nil {
		return err
	}
	if c.json {
		return c.print(result)
	}
	fmt.Fprintf(c.out, "PAGE %sED\npage: %s\nchanged: %t\n", strings.ToUpper(verb), id, result.Changed)
	for _, lock := range result.Locks {
		state := "locked"
		if lock["released"] == true {
			state = "released"
		}
		fmt.Fprintf(c.out, "lock: %s · %s · %s\n", lock["lockId"], lock["holder"].(object)["name"], state)
	}
	return nil
}

// A missing or ambiguous quote covers the whole page until retargeted.
// Insertions at either boundary count as touching the quoted region.
func overlapsLock(target object, source string, ranges [][2]int) bool {
	if len(ranges) == 0 {
		return false
	}
	if target["whole"] == true {
		return true
	}
	exact, quoted := target["exact"].(string)
	if !quoted {
		// A lock on blocks names no HTML passage; on an HTML page it covers all of it.
		return true
	}
	start := -1
	for pos := 0; pos < len(source); {
		n := strings.Index(source[pos:], exact)
		if n < 0 {
			break
		}
		at := pos + n
		pos = at + len(exact)
		if strings.HasSuffix(source[:at], target["prefix"].(string)) && strings.HasPrefix(source[pos:], target["suffix"].(string)) {
			if start >= 0 {
				return true
			}
			start = at
		}
	}
	if start < 0 {
		return true
	}
	end := start + len(exact)
	for _, r := range ranges {
		if r[0] == r[1] {
			if r[0] >= start && r[0] <= end {
				return true
			}
		} else if r[0] < end && r[1] > start {
			return true
		}
	}
	return false
}

func (c *command) patchLocks(ctx context.Context, v *page.View, local, id, caller, source, next string, agent bool) ([]string, error) {
	var release []string
	var ranges [][2]int
	var states map[string]string
	observed := false
	for _, lock := range v.EditLocks() {
		if lock["released"] == true {
			continue
		}
		own := lockHolder(lock) == caller
		if !agent && !own {
			continue
		}
		lockID := lock["lockId"].(string)
		if agent && own {
			release = append(release, lockID)
			continue
		}
		if ranges == nil && source != next {
			ranges = colabschema.ChangedRanges(source, next)
		}
		target := lock["target"].(object)
		if !overlapsLock(target, source, ranges) {
			continue
		}
		if own {
			release = append(release, lockID)
			continue
		}
		if !observed {
			states, _ = serve.LockPresence(ctx, c.core)
			observed = true
		}
		switch lockState(lock, local, states) {
		case "active", "unknown":
			region := "the whole page"
			if exact, ok := target["exact"].(string); ok {
				region = fmt.Sprintf("the quote %q", exact)
			}
			return nil, fmt.Errorf("%w: %s is editing %s. Wait for it to save, patch a different part, or run tmt colab page unlock %s %s --stale if the holder is gone; then retry the patch.", errRegionLocked, lock["holder"].(object)["name"], region, id, lockID)
		}
	}
	return release, nil
}

func (c *command) acquirePatch(ctx context.Context, id, caller, name, expected string, finds []string) (lockResult, error) {
	return c.publishLocks(ctx, id, func(v *page.View, _ string) (lockChange, error) {
		if expected != "" && expected != v.Revision {
			return lockChange{}, colabstore.ErrConflict
		}
		for _, lock := range v.EditLocks() {
			if lockHolder(lock) == caller && lock["released"] == false {
				return lockChange{}, nil
			}
		}
		target := object{"whole": true}
		if len(finds) == 1 && len(finds[0]) > 0 && len(finds[0]) <= 16<<10 {
			target = object{"exact": finds[0], "prefix": "", "suffix": ""}
		}
		return lockChange{holder: object{"id": caller, "name": name}, target: target}, nil
	})
}

type releaseFailure struct {
	cause  error
	report object
}

func (f *releaseFailure) Error() string { return fmt.Sprintf("%v %v", f.cause, f.report["warning"]) }
func (f *releaseFailure) Unwrap() error { return f.cause }

func (c *command) releasePatch(ctx context.Context, id string, ids []string, receipt object, cause error) error {
	if len(ids) == 0 {
		return cause
	}
	result, err := c.publishLocks(ctx, id, func(*page.View, string) (lockChange, error) { return lockChange{release: ids}, nil })
	released := []string{}
	report := object{"confirmed": err == nil, "released": released}
	if result.Operation != nil {
		report["operationId"] = *result.Operation
	}
	if err != nil {
		message := "The change is saved, but its lock release was not confirmed."
		if cause != nil {
			message = "The automatic lock release was not confirmed."
		}
		for _, lockID := range ids {
			unlock := "page unlock"
			if c.caller.as != "" {
				unlock = "block unlock"
			}
			message += fmt.Sprintf(" If the lock remains, run tmt colab %s %s %s%s.", unlock, id, lockID, c.caller.as)
		}
		report["warning"] = message + " Do not repeat the change."
		if cause != nil {
			return &releaseFailure{cause, report}
		}
	} else if cause == nil {
		for _, action := range result.Locks {
			released = append(released, action["lockId"].(string))
		}
		report["released"] = released
		if result.Changed {
			receipt["revision"] = result.Revision
		}
	}
	if receipt != nil {
		receipt["lockRelease"] = report
	}
	return cause
}
