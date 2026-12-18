package colabdecoder

import (
	"bufio"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"strconv"

	"github.com/reearth/ygo/crdt"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// Memory limit labels of the reply. The contract keeps the native names: on
// Linux the child runs under its data limit, elsewhere under none.
const (
	memoryEnforced    = "512 MiB address-space limit"
	memoryUnavailable = "memory limit unavailable"
	updateBytes       = 256 * 1024
	pendingProjection = "pending-dependencies"
)

// RunChild is the private `__decoder` entry: one framed request on stdin,
// one reply on stdout, and only a fixed diagnostic on stderr. It installs
// the memory boundary before it reads any input.
func RunChild(args []string, stdin io.Reader, stdout, stderr io.Writer) (code int) {
	defer func() {
		if recover() != nil {
			fmt.Fprintln(stderr, "decoder panic")
			code = 1
		}
	}()
	limited, err := limitChildMemory()
	if err != nil {
		fmt.Fprintln(stderr, "decoder memory limit failed")
		return 1
	}
	if !limited {
		fmt.Fprintln(stderr, memoryUnavailable)
	}
	if len(args) == 1 && (args[0] == "baseline" || args[0] == "prepare-content") {
		if err := contentCommand(args[0], stdin, stdout, limited); err != nil {
			fmt.Fprintln(stderr, "decoder rejected")
			return 1
		}
		return 0
	}
	if len(args) != 0 {
		fmt.Fprintln(stderr, "decoder rejected")
		return 1
	}
	request, err := readRequest(stdin)
	if err == nil {
		var reply []byte
		if reply, err = execute(request, limited); err == nil {
			out := bufio.NewWriter(stdout)
			if _, err = out.Write(reply); err == nil {
				err = out.Flush()
			}
		}
	}
	if err != nil {
		fmt.Fprintln(stderr, "decoder rejected")
		return 1
	}
	return 0
}

// execute is the native child's decode command for one admitted request.
func execute(request Request, limited bool) ([]byte, error) {
	if request.Records != nil {
		if err := validateOwnRecords(request.Records); err != nil {
			return nil, err
		}
	}
	doc := crdt.New(crdt.WithGC(false))
	declare(doc, request.Namespace)
	inputs := request.Updates
	if len(request.Baseline) != 0 {
		inputs = append([][]byte{request.Baseline}, inputs...)
	}
	var protected map[[2]string]string
	for _, update := range inputs {
		if err := crdt.ApplyUpdateV1(doc, update, nil); err != nil {
			return nil, ErrRejected
		}
		if request.Namespace == "own" {
			next := protectedOwnRecords(doc)
			for cell, value := range protected {
				if next[cell] != value && !advances(value, next[cell], cell) {
					return nil, ErrRejected
				}
			}
			protected = next
		}
	}
	var merged []byte
	var projection any
	var err error
	if request.MergeOnly {
		pending := doc.PendingStats()
		incomplete := pending.Items != 0 || pending.DeleteRanges != 0
		switch {
		case request.Rebuild && !incomplete:
			merged, err = rebuildContent(doc, inputs)
		case request.Namespace == "own" && !incomplete:
			// A complete own document reclaims replaced cells.
			if _, err = project(doc, "own"); err == nil {
				merged, err = collectedState(request.Namespace, inputs)
			}
		default:
			// Content streams and incomplete own steps keep every raw struct.
			merged, err = crdt.MergeUpdatesV1(request.Updates...)
		}
		if err == nil {
			merged, err = canonicalUpdate(merged)
		}
		if err != nil || len(merged) > colabschema.MaxStateBytes {
			return nil, ErrRejected
		}
		if request.Rebuild && incomplete {
			projection = pendingProjection
		}
	} else {
		before, err := project(doc, request.Namespace)
		if err != nil {
			return nil, err
		}
		limit := colabschema.MaxStateBytes
		if request.Records != nil {
			limit = updateBytes
			if merged, projection, err = editOwn(doc, before, request.Records); err != nil {
				return nil, err
			}
		} else {
			if merged, err = crdt.MergeUpdatesV1(request.Updates...); err != nil {
				return nil, ErrRejected
			}
			projection = before
		}
		if merged, err = canonicalUpdate(merged); err != nil || len(merged) > limit {
			return nil, ErrRejected
		}
	}
	memory := memoryUnavailable
	if limited {
		memory = memoryEnforced
	}
	encoded := base64.RawURLEncoding
	reply := []byte(`{"version":1,"namespace":`)
	reply = appendJSONString(reply, request.Namespace)
	reply = append(reply, `,"input_hash":`...)
	reply = appendJSONString(reply, encoded.EncodeToString(request.InputHash[:]))
	reply = append(reply, `,"merged":`...)
	reply = appendJSONString(reply, encoded.EncodeToString(merged))
	reply = append(reply, `,"projection":`...)
	reply = appendJSON(reply, projectionValue(projection))
	reply = append(reply, `,"memory_limit":`...)
	reply = appendJSONString(reply, memory)
	reply = append(reply, `,"pid":`...)
	reply = strconv.AppendInt(reply, int64(os.Getpid()), 10)
	reply = append(reply, '}')
	if len(reply) > MaxFrameBytes {
		return nil, ErrRejected
	}
	return reply, nil
}

func projectionValue(projection any) any {
	if roots, ok := projection.(map[string]any); ok {
		return roots
	}
	return projection
}

// collectedState encodes a complete document with deleted content collected,
// as the native child encodes a complete own document.
func collectedState(namespace string, inputs [][]byte) ([]byte, error) {
	doc := crdt.New(crdt.WithGC(true))
	declare(doc, namespace)
	for _, update := range inputs {
		if err := crdt.ApplyUpdateV1(doc, update, nil); err != nil {
			return nil, ErrRejected
		}
	}
	return crdt.EncodeStateAsUpdateV1(doc, nil), nil
}

// protectedOwnRecords are the immutable discussion records: a later step may
// replace only an edit lock, and only by advancing it.
func protectedOwnRecords(doc *crdt.Doc) map[[2]string]string {
	records := make(map[[2]string]string)
	for _, root := range []string{"threads", "intents", "messages"} {
		m := doc.GetMap(root)
		for _, key := range m.Keys() {
			raw, _ := m.Get(key)
			fields, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			kind, _ := fields["kind"].(string)
			if !isProtectedKind(kind) {
				continue
			}
			value, ok := projectedAny(fields)
			if !ok {
				continue
			}
			records[[2]string{root, key}] = string(appendJSON(nil, value))
		}
	}
	return records
}

func isProtectedKind(kind string) bool {
	for _, protected := range colabschema.ProtectedOwnKinds {
		if kind == protected {
			return true
		}
	}
	return false
}

func advances(previous, next string, cell [2]string) bool {
	if next == "" {
		return false
	}
	old, errOld := decodeProjectionJSON([]byte(previous))
	updated, errNew := decodeProjectionJSON([]byte(next))
	return errOld == nil && errNew == nil && colabschema.EditLockAdvances(old, updated, cell[0], cell[1])
}
