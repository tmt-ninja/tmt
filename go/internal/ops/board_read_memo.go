package ops

import (
	"crypto/sha256"
	"encoding/binary"
	"hash"
	"reflect"
)

// readEcho sums every request a read job made of Core and the bytes it got
// back. A failed call makes the job's result incomparable.
type readEcho struct {
	sum    hash.Hash
	failed bool
}

func newReadEcho() *readEcho { return &readEcho{sum: sha256.New()} }

func (e *readEcho) field(b []byte) {
	var size [8]byte
	binary.LittleEndian.PutUint64(size[:], uint64(len(b)))
	e.sum.Write(size[:])
	e.sum.Write(b)
}

// exchange records one API frame and its answer.
func (e *readEcho) exchange(sent, answer []byte, ok bool) {
	if e == nil {
		return
	}
	if !ok {
		e.failed = true
		return
	}
	e.field(sent)
	e.field(answer)
}

// process records one tmt process: its arguments, input and output.
func (e *readEcho) process(argv []string, input, stdout, stderr []byte, code int) {
	if e == nil {
		return
	}
	for _, arg := range argv {
		e.field([]byte(arg))
	}
	e.field(input)
	e.field(stdout)
	e.field(stderr)
	e.field(binary.LittleEndian.AppendUint64(nil, uint64(int64(code))))
}

// ReadMemo is the read lane's last sum per job: a read whose requests and
// answers match its previous run changes nothing on screen (#7784).
type ReadMemo struct{ last map[uintptr][sha256.Size]byte }

// NewReadMemo starts an empty memo.
func NewReadMemo() *ReadMemo { return &ReadMemo{last: map[uintptr][sha256.Size]byte{}} }

// RunRemembered runs the job like RunEmitting on a Core that sums what the
// job heard. Its result is applied as always, so the job's own bookkeeping
// runs, but an identical read marks the event unchanged: no frame for it.
// A job is known by its work function; a streaming job is never compared.
func (j LaneJob) RunRemembered(core *Core, memo *ReadMemo, emit func(BoardEvent)) BoardEvent {
	// A slot's job is never compared: the lane drops a superseded one's
	// result unapplied, so "heard this before" no longer means "the screen
	// already shows it".
	if memo == nil || j.stream != nil || j.slot != "" {
		return j.RunEmitting(core, emit)
	}
	work := reflect.ValueOf(j.work)
	if j.result != nil {
		work = reflect.ValueOf(j.result)
	}
	if work.IsNil() {
		return BoardEvent{}
	}
	echo := newReadEcho()
	heard := *core
	heard.heard = echo
	event := j.RunEmitting(&heard, emit)
	key := work.Pointer()
	if echo.failed {
		delete(memo.last, key)
		return event
	}
	var sum [sha256.Size]byte
	copy(sum[:], echo.sum.Sum(nil))
	previous, seen := memo.last[key]
	memo.last[key] = sum
	event.unchanged = event.unchanged || seen && previous == sum
	return event
}
