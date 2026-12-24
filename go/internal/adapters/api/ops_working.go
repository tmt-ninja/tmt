//go:build darwin || linux

package api

import (
	"context"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/agy"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/working"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const (
	opsWorkingRead = "working.read"
	// workingReadBudget bounds one working.read call in time, and
	// workingReadBytes in bytes across its identities.
	workingReadBudget  = 250 * time.Millisecond
	workingReadBytes   = 1024 * 1024
	workingMaxIdentity = 16
)

// workingDriver is one driver's working-state seam, next to its usage
// collector: the transcript it reads and how it parses one line.
type workingDriver struct {
	source func(context.Context, home.Root, core.RuntimeUsageTarget) (string, string)
	parse  func([]byte) []working.Event
}

var workingDrivers = map[core.DriverName]workingDriver{
	core.DriverClaude: {claude.WorkingSource, claude.ParseWorking},
	core.DriverCodex:  {codex.WorkingSource, codex.ParseWorking},
	"agy":             {agy.WorkingSource, agy.ParseWorking},
}

// workingEntry is one identity's state in this session's memory only.
type workingEntry struct {
	key          string
	dir, locator string
	state        working.State
	batches      map[uint64]string
}

type workingRow struct {
	IdentityID string        `json:"identityId"`
	Available  bool          `json:"available"`
	Reason     string        `json:"reason,omitempty"`
	Token      string        `json:"token,omitempty"`
	Reset      *bool         `json:"reset,omitempty"`
	Items      []workingItem `json:"items,omitzero"`
	Dropped    *bool         `json:"dropped,omitempty"`
	Tool       *workingTool  `json:"tool"`
	Draft      string        `json:"draft,omitempty"`
	// Steps is left out when the read began inside the turn.
	Steps uint64 `json:"steps,omitempty"`
}

type workingItem struct {
	ItemID       string  `json:"itemId"`
	InputBatchID *string `json:"inputBatchId,omitempty"`
	Text         string  `json:"text"`
	Truncated    bool    `json:"truncated"`
}

type workingTool struct {
	Name        string `json:"name"`
	Label       string `json:"label,omitempty"`
	StartedAtMs uint64 `json:"startedAtMs"`
}

// workingRead answers working.read (#8040): session mode only, storage and
// provider files read-only, every identity bounded, a missing or unreadable
// transcript reported as unavailable rather than as a fault.
func (s *requestSession) workingRead(ctx context.Context, input []byte) (any, *Fault) {
	var q struct {
		IDs   []core.IdentityID `json:"identityIds"`
		Since map[string]string `json:"since"`
	}
	if !decodeObject(input, &q) || !validIdentities(q.IDs, 1, workingMaxIdentity) {
		return nil, invalid()
	}
	for id := range q.Since {
		if !core.ValidUUID(id) {
			return nil, invalid()
		}
	}
	if s.commandRun.input == nil {
		return nil, &Fault{Code: "WORKING_SESSION_ONLY", Message: "working.read answers only inside tmt api --session."}
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	if s.working == nil {
		s.working = map[core.IdentityID]*workingEntry{}
	}
	ctx, cancel := context.WithTimeout(ctx, workingReadBudget)
	defer cancel()
	budget := workingReadBytes
	rows := make([]workingRow, 0, len(q.IDs))
	for _, id := range q.IDs {
		row, used := s.workingIdentity(ctx, id, q.Since[string(id)], budget)
		budget -= used
		rows = append(rows, row)
	}
	return map[string]any{"identities": rows}, nil
}

func (s *requestSession) workingIdentity(ctx context.Context, id core.IdentityID, since string, budget int) (workingRow, int) {
	row := workingRow{IdentityID: string(id)}
	target, err := s.store.ReadRuntimeUsageTarget(ctx, id)
	var identity *core.Identity
	if err == nil && target != nil {
		err = s.store.Read(ctx, func(tx ports.StoreTx) error {
			var err error
			identity, err = tx.Identities().FindByID(id)
			return err
		})
	}
	if err != nil || target == nil || identity == nil || !runtime.UsageTargetEligible(*identity, *target) {
		delete(s.working, id)
		row.Reason = "no_binding"
		return row, 0
	}
	driver, known := workingDrivers[target.Driver]
	if !known {
		row.Reason = "unsupported"
		return row, 0
	}
	key := string(target.Binding.ID) + "\x00" + string(target.Driver) + "\x00" + target.Session
	entry := s.working[id]
	if entry == nil || entry.key != key {
		entry = &workingEntry{key: key, batches: map[uint64]string{}}
		s.working[id] = entry
	}
	if entry.dir == "" {
		entry.dir, entry.locator = driver.source(ctx, s.root, *target)
	}
	if entry.dir == "" {
		row.Reason = "unavailable"
		return row, 0
	}
	used, gone := entry.refresh(ctx, driver.parse, budget)
	if gone {
		row.Reason = "unavailable"
		return row, 0
	}
	if entry.state.Cursor == nil {
		row.Reason = "unavailable"
		return row, used
	}
	if batch, err := s.store.OpenCaptureBatch(ctx, id); err == nil {
		entry.noteBatch(batch)
	}
	return entry.row(row, since), used
}

// refresh reads what the transcript appended, within budget bytes. gone: the
// transcript is no longer there, and the next call looks it up again.
func (e *workingEntry) refresh(ctx context.Context, parse func([]byte) []working.Event, budget int) (used int, gone bool) {
	if budget <= 0 || ctx.Err() != nil {
		return 0, false
	}
	root, err := os.OpenRoot(e.dir)
	if err != nil {
		e.dir, e.state = "", working.State{}
		return 0, true
	}
	before := uint64(0)
	if e.state.Cursor != nil {
		before = e.state.Cursor.Offset
	}
	read, err := working.ReadAppended(ctx, root, e.locator, e.state.Cursor)
	_ = root.Close()
	if err != nil {
		return 0, false
	}
	if read == nil {
		e.dir, e.state = "", working.State{}
		return 0, true
	}
	var events []working.Event
	for _, line := range read.Lines {
		events = append(events, parse(line)...)
	}
	if read.Reset {
		clear(e.batches)
		used = working.MaxRead
	} else if read.Next.Offset > before {
		used = int(read.Next.Offset - before)
	}
	e.state.Apply(read, events)
	return used, false
}

// noteBatch ties the current turn to the identity's open input batch the
// first time both are seen together.
func (e *workingEntry) noteBatch(batch *string) {
	if batch == nil {
		return
	}
	if _, held := e.batches[e.state.Turn]; !held {
		e.batches[e.state.Turn] = *batch
	}
}

// row answers one identity: every held item after a stale or absent token,
// else only the items newer than it.
func (e *workingEntry) row(row workingRow, since string) workingRow {
	state := &e.state
	generation, seq, fresh := parseWorkingToken(since)
	reset := !fresh || generation != state.Generation
	if reset {
		seq = 0
	}
	dropped := state.Dropped
	row.Available, row.Reset, row.Dropped, row.Items = true, &reset, &dropped, []workingItem{}
	row.Draft = state.Draft
	if state.Turn > 0 {
		row.Steps = state.Steps
	}
	row.Token = strconv.FormatUint(state.Generation, 10) + "." + strconv.FormatUint(state.Seq, 10)
	for _, item := range state.Since(seq) {
		out := workingItem{ItemID: item.ID, Text: item.Text, Truncated: item.Truncated}
		if batch, ok := e.batches[item.Turn]; ok {
			out.InputBatchID = &batch
		}
		row.Items = append(row.Items, out)
	}
	if tool := state.Tool; tool != nil {
		row.Tool = &workingTool{Name: tool.Name, Label: tool.Label, StartedAtMs: tool.StartedAtMs}
	}
	return row
}

func parseWorkingToken(token string) (uint64, uint64, bool) {
	generation, seq, ok := strings.Cut(token, ".")
	if !ok {
		return 0, 0, false
	}
	g, errG := strconv.ParseUint(generation, 10, 64)
	n, errN := strconv.ParseUint(seq, 10, 64)
	return g, n, errG == nil && errN == nil
}

func driverKey(name string) core.DriverName { return core.DriverName(name) }
