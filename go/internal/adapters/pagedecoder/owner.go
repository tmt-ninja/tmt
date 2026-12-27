package colabdecoder

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/colabschema"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

// Deadline is one decoder child's whole budget: 2 s as shipped, scaled only
// in race builds (race_on.go).
const Deadline = RaceScale * 2 * time.Second

var (
	// ErrInvalidOutput is a successful child whose reply breaks the contract.
	ErrInvalidOutput = errors.New("Colab decoder returned an invalid reply")
	// ErrCleanupBlocked is an owner whose earlier child may still run.
	ErrCleanupBlocked = errors.New("Colab decoder cleanup is unconfirmed")
)

// Keep the invocation and its cleanup evidence for callers that inspect it.
type decodeTimeout struct{ cause *invoke.Error }

func (e decodeTimeout) Unwrap() error { return e.cause }

func (e decodeTimeout) Error() string {
	if e.cause.Cleanup == invoke.CleanupUnconfirmed {
		return "Colab took too long to read the page and could not confirm that the decoder stopped. Check the page before trying again."
	}
	return "Colab took too long to read the page. Try again when the computer is less busy."
}

// Children is how many decoder children one page owner runs at a time, so that
// a large page leaves room for another one. Each has its own deadline and
// memory limit, so together they may use twice one child's.
const Children = 2

// Owner runs decoder children for one page owner; callers beyond Children wait
// their turn. A child that may have survived its invocation blocks every later
// one until it has ended.
type Owner struct {
	program  string
	memo     memo
	build    build
	open     openPages
	children chan struct{}

	mu          sync.Mutex
	deadline    time.Duration
	unconfirmed []func() bool              // earlier children that may still run; each tells whether it has ended
	reading     map[[32]byte]chan struct{} // plain reads being decoded, closed when done
}

// NewOwner owns the decoder child at an absolute program path.
func NewOwner(program string) (*Owner, error) {
	if !filepath.IsAbs(program) {
		return nil, ErrInvalidInput
	}
	return &Owner{
		program: program, deadline: Deadline,
		children: make(chan struct{}, Children), reading: map[[32]byte]chan struct{}{},
	}, nil
}

// SetDeadline changes the next invocation's budget, not the cleanup fence.
func (o *Owner) SetDeadline(deadline time.Duration) error {
	if deadline <= 0 {
		return ErrInvalidInput
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.deadline = deadline
	return nil
}

// budget is what one decode may take.
func (o *Owner) budget() time.Duration {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.deadline
}

// Batch is a namespace's baseline and the updates on top of it.
type Batch struct {
	Namespace string
	Baseline  []byte
	Updates   [][]byte
	Records   json.RawMessage
	// OwnPage names the page when this owner's own writer signed every byte of
	// its content, so it holds nothing a child has to contain. Else it is empty.
	OwnPage string
	// writeBack marks the edit that brings back the text typed since the last one.
	writeBack bool
}

// Decoded is an admitted reply: the projection the owner checked again, and
// for a merge or an own edit the resulting update.
type Decoded struct {
	Merged      []byte
	Projection  any
	MemoryLimit string
	ChildPID    int
}

// Decode projects a batch. A batch with Records also returns the update that
// writes them; a read returns no merged state, which costs as much again as
// applying the updates (#8101). A read of bytes decoded before needs no child.
func (o *Owner) Decode(batch Batch, stop func() bool) (Decoded, error) {
	if !batch.projectOnly(false) {
		return o.request(batch, false, false, stop)
	}
	return o.read(batch, batch.digest(), stop)
}

// read answers a plain read from memory or a child. key is batch's digest.
func (o *Owner) read(batch Batch, key [32]byte, stop func() bool) (Decoded, error) {
	// Callers that want the same input share one child: whoever waited looks
	// again, and decodes itself if that child failed.
	for {
		if decoded, ok := o.memo.get(key); ok {
			return decoded, nil
		}
		o.mu.Lock()
		other := o.reading[key]
		if other == nil {
			break
		}
		o.mu.Unlock()
		<-other
	}
	done := make(chan struct{})
	o.reading[key] = done
	o.mu.Unlock()
	defer func() {
		o.mu.Lock()
		delete(o.reading, key)
		o.mu.Unlock()
		close(done)
	}()
	// It may have been decoded just before this claim.
	if decoded, ok := o.memo.get(key); ok {
		return decoded, nil
	}
	decoded, err := o.request(batch, false, false, stop)
	if err == nil {
		o.memo.put(key, batch.size(), decoded)
	}
	return decoded, err
}

// Merge merges one device's updates without projecting the page.
func (o *Owner) Merge(namespace string, updates [][]byte, stop func() bool) ([]byte, error) {
	decoded, err := o.request(Batch{Namespace: namespace, Updates: updates}, true, false, stop)
	return decoded.Merged, err
}

// RebuildContent re-encodes one original writer's complete content stream.
func (o *Owner) RebuildContent(updates [][]byte, stop func() bool) (Decoded, error) {
	return o.request(Batch{Namespace: "content", Updates: updates}, true, true, stop)
}

func (o *Owner) request(batch Batch, mergeOnly, rebuild bool, stop func() bool) (Decoded, error) {
	if batch.Records != nil && (mergeOnly || batch.Namespace != "own" || len(batch.Records) > MaxStateBytes || validateOwnRecords(batch.Records) != nil) {
		return Decoded{}, ErrInvalidInput
	}
	if batch.size() > MaxStateBytes || len(batch.Updates) > MaxUpdates ||
		batch.Namespace != "content" && batch.Namespace != "own" {
		return Decoded{}, ErrInvalidInput
	}
	input := wireBatch(batch, mergeOnly, rebuild)
	stdout, err := o.run(input, stop)
	if err != nil {
		return Decoded{}, err
	}
	return admitReply(stdout, batch, sha256.Sum256(input), mergeOnly, rebuild)
}

func (o *Owner) run(input []byte, stop func() bool, command ...string) ([]byte, error) {
	o.children <- struct{}{}
	defer func() { <-o.children }()
	if o.fenced() {
		return nil, ErrCleanupBlocked
	}
	if len(input) > MaxFrameBytes {
		return nil, ErrInvalidInput
	}
	output, failure := invoke.Run(invoke.Request{
		Program: o.program, Args: append([]string{"__decoder"}, command...), Input: input,
		Deadline: time.Now().Add(o.budget()), MaxStreamBytes: MaxFrameBytes,
		Launch: invoke.LaunchOptions{Environment: invoke.Environment{Kind: invoke.ClearAllowlist}},
	}, stop)
	if failure != nil {
		o.fence(failure)
		if failure.Kind == invoke.FailureDeadline {
			return nil, decodeTimeout{failure}
		}
		return nil, failure
	}
	if !output.Status.Success() {
		return nil, ErrRejected
	}
	return output.Stdout, nil
}

// fence starts no child while an earlier one may still run.
func (o *Owner) fence(failure *invoke.Error) {
	if failure.Cleanup == invoke.CleanupNotStarted || failure.Cleanup == invoke.CleanupConfirmed {
		return
	}
	ended := failure.Ended
	if ended == nil { // nobody can tell any more
		ended = func() bool { return false }
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.unconfirmed = append(o.unconfirmed, ended)
}

// fenced asks again after every child that was not seen to end. A slow machine
// may have ended it since, and then the owner is open again.
func (o *Owner) fenced() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.unconfirmed = slices.DeleteFunc(o.unconfirmed, func(ended func() bool) bool { return ended() })
	return len(o.unconfirmed) > 0
}

// wireBatch is the native frame: members in the native order, the false
// flags left out. Only Go's child knows project_only.
func wireBatch(batch Batch, mergeOnly, rebuild bool) []byte {
	size := 128 + len(batch.Records) + base64.RawURLEncoding.EncodedLen(len(batch.Baseline))
	for _, update := range batch.Updates {
		size += base64.RawURLEncoding.EncodedLen(len(update)) + 3
	}
	out := append(make([]byte, 0, size), `{"version":1,"namespace":`...)
	out = appendJSONString(out, batch.Namespace)
	out = append(out, `,"baseline":`...)
	out = appendBinary(out, batch.Baseline)
	out = append(out, `,"updates":[`...)
	for i, update := range batch.Updates {
		if i > 0 {
			out = append(out, ',')
		}
		out = appendBinary(out, update)
	}
	out = append(out, ']')
	if batch.Records != nil {
		out = append(out, `,"records":`...)
		out = append(out, batch.Records...)
	}
	if batch.projectOnly(mergeOnly) {
		out = append(out, `,"project_only":true`...)
	}
	if mergeOnly {
		out = append(out, `,"merge_only":true`...)
	}
	if rebuild {
		out = append(out, `,"rebuild":true`...)
	}
	return append(out, '}')
}

func (b Batch) size() int {
	n := len(b.Baseline)
	for _, update := range b.Updates {
		n += len(update)
	}
	return n
}

// projectOnly reports a plain read, whose reply leaves the merged state out.
func (b Batch) projectOnly(mergeOnly bool) bool { return !mergeOnly && b.Records == nil }

// appendBinary writes base64url as a JSON string. Its alphabet needs no
// escaping, and a page's state is megabytes of it.
func appendBinary(out, raw []byte) []byte {
	out = append(out, '"')
	out = base64.RawURLEncoding.AppendEncode(out, raw)
	return append(out, '"')
}

func admitReply(stdout []byte, batch Batch, hash [32]byte, mergeOnly, rebuild bool) (Decoded, error) {
	decoded, err := decodeProjectionJSON(stdout)
	reply, ok := decoded.(map[string]any)
	if err != nil || !ok || len(reply) != 7 {
		return Decoded{}, ErrInvalidOutput
	}
	version, _ := reply["version"].(json.Number)
	inputHash, _ := reply["input_hash"].(string)
	merged, _ := reply["merged"].(string)
	memory, _ := reply["memory_limit"].(string)
	number, _ := reply["pid"].(json.Number)
	pid, pidErr := number.Int64()
	expected := memoryUnavailable
	if memoryEnforcedHere() {
		expected = memoryEnforced
	}
	if version != "1" || reply["namespace"] != batch.Namespace || !has(reply, "projection") ||
		inputHash != base64.RawURLEncoding.EncodeToString(hash[:]) || pidErr != nil || pid <= 0 ||
		memory != expected {
		return Decoded{}, ErrInvalidOutput
	}
	projection := reply["projection"]
	if mergeOnly {
		if projection != nil && !(rebuild && projection == pendingProjection) {
			return Decoded{}, ErrInvalidOutput
		}
	} else {
		roots, ok := projection.(map[string]any)
		if !ok {
			return Decoded{}, ErrInvalidOutput
		}
		validate := colabschema.ValidateContent
		if batch.Namespace == "own" {
			validate = colabschema.ValidateOwn
		}
		if validate(roots) != nil {
			return Decoded{}, ErrInvalidOutput
		}
	}
	if (merged == "") != batch.projectOnly(mergeOnly) {
		return Decoded{}, ErrInvalidOutput
	}
	bytes, err := base64.RawURLEncoding.Strict().DecodeString(merged)
	if err != nil || len(bytes) > MaxStateBytes {
		return Decoded{}, ErrInvalidOutput
	}
	return Decoded{Merged: bytes, Projection: projection, MemoryLimit: memory, ChildPID: int(pid)}, nil
}

func has(object map[string]any, key string) bool {
	_, found := object[key]
	return found
}
