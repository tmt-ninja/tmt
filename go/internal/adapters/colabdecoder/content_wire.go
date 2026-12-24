package colabdecoder

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"encoding/json/jsontext"
	"github.com/reearth/ygo/crdt"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
	"io"
	"os"
	"reflect"
	"unicode/utf8"
)

const sourceLimit = 2 << 20

var url64 = base64.RawURLEncoding.Strict()

func sum64(raw []byte) string { h := sha256.Sum256(raw); return url64.EncodeToString(h[:]) }
func Commitment(source, update []byte) [32]byte {
	h := sha256.New()
	for _, part := range [][]byte{[]byte("tmt-colab-baseline-v1"), []byte("1"), source, update} {
		h.Write(binary.BigEndian.AppendUint32(nil, uint32(len(part))))
		h.Write(part)
	}
	return [32]byte(h.Sum(nil))
}
func encodedList(raw [][]byte) []string {
	out := make([]string, len(raw))
	for i, v := range raw {
		out[i] = url64.EncodeToString(v)
	}
	return out
}
func decodedList(value any, maxCount, maxBytes int) ([][]byte, error) {
	list, ok := value.([]any)
	if !ok || len(list) > maxCount {
		return nil, ErrInvalidInput
	}
	var out [][]byte
	for _, item := range list {
		s, ok := item.(string)
		raw, err := url64.DecodeString(s)
		maxBytes -= len(raw)
		if !ok || err != nil || maxBytes < 0 || url64.EncodeToString(raw) != s {
			return nil, ErrInvalidInput
		}
		out = append(out, raw)
	}
	return out, nil
}
func parseFrame(raw []byte) (object, error) {
	if len(raw) > MaxFrameBytes || !jsontext.Value(raw).IsValid() {
		return nil, ErrInvalidInput
	}
	v, err := decodeProjectionJSON(raw)
	m := asObject(v)
	if err != nil || m["version"] != json.Number("1") {
		return nil, ErrInvalidInput
	}
	return m, nil
}
func contentCommand(cmd string, in io.Reader, out io.Writer, limited bool) error {
	input, err := io.ReadAll(io.LimitReader(in, MaxFrameBytes+1))
	if err != nil {
		return err
	}
	if len(input) > MaxFrameBytes {
		return ErrInvalidInput
	}
	var reply object
	if cmd == "baseline" {
		var req object
		if req, err = parseFrame(input); err == nil {
			reply, err = baselineCommand(req)
		}
	} else {
		reply, err = prepareCommand(input)
	}
	if err != nil {
		return err
	}
	reply["version"] = 1
	reply["pid"] = os.Getpid()
	reply["input_hash"] = sum64(input)
	reply["memory_limit"] = memoryUnavailable
	if limited {
		reply["memory_limit"] = memoryEnforced
	}
	raw, err := json.Marshal(reply)
	if err != nil || len(raw) > MaxFrameBytes {
		return ErrRejected
	}
	_, err = out.Write(raw)
	return err
}

func baselineCommand(req object) (object, error) {
	title, ok := req["title"].(string)
	source, srcOK := req["source"].(string)
	action := asObject(req["action"])
	if !ok || !srcOK || len(title) > 256<<10 {
		return nil, ErrInvalidInput
	}
	var update []byte
	var produced object
	reply := object{}
	switch action["mode"] {
	case "produce":
		if action["blocks"] != nil && action["shell"] != nil {
			return nil, ErrInvalidInput
		}
		raw, err := url64.DecodeString(source)
		if err != nil || len(raw) > sourceLimit || !utf8.Valid(raw) || sum64(raw) != req["source_digest"] {
			return nil, ErrInvalidInput
		}
		view, err := baselineView(req, string(raw))
		if err != nil {
			return nil, err
		}
		d, before, err := contentDoc(nil)
		if err != nil {
			return nil, err
		}
		chunk := updateBytes - 1024
		if size, exists := action["chunk_bytes"]; exists {
			number, ok := size.(json.Number)
			if !ok {
				return nil, ErrInvalidInput
			}
			n, err := number.Int64()
			if err != nil {
				return nil, ErrInvalidInput
			}
			chunk = int(n)
		}
		// Replay each representation we release. InitialUpdates returns the
		// chunks too. For a baseline alone, build the same bounded steps but
		// check the complete page against the final update's replay below.
		produced = view
		if action["chunk_bytes"] != nil {
			updates, err := changeContent(d, nil, before, view, chunk)
			if err != nil {
				return nil, err
			}
			reply["chunks"] = encodedList(updates)
		} else if _, err := contentUpdates(d, true, true, before, view, chunk); err != nil {
			return nil, err
		}
		update, err = canonicalUpdate(crdt.EncodeStateAsUpdateV1(d, nil))
		if err != nil {
			return nil, err
		}
	case "verify":
		if source != "" || len(action) != 3 {
			return nil, ErrInvalidInput
		}
		raw, err := decodedList([]any{action["update"]}, 1, MaxStateBytes)
		if err != nil {
			return nil, err
		}
		update = raw[0]
	default:
		return nil, ErrInvalidInput
	}
	_, view, err := contentDoc([][]byte{update})
	if err != nil || asObject(view["meta"])["title"] != title || produced != nil && !reflect.DeepEqual(view, produced) {
		return nil, ErrRejected
	}
	text := []byte(view["html"].(string))
	commitment := Commitment(text, update)
	encoded := url64.EncodeToString(commitment[:])
	if len(text) > sourceLimit || sum64(text) != req["source_digest"] || action["mode"] == "verify" && encoded != action["commitment"] {
		return nil, ErrRejected
	}
	reply["commitment"] = encoded
	reply["update"] = url64.EncodeToString(update)
	reply["source_digest"] = sum64(text)
	return reply, nil
}

// A page's state is megabytes beside a small edit, so a prepare frame carries
// it as raw bytes: a four-byte header length, the JSON header, then the
// baseline and every update in order, whose sizes the header names.
func prepareFrame(batch Batch, req object) ([]byte, error) {
	sizes := make([]int, 0, len(batch.Updates)+1)
	sizes = append(sizes, len(batch.Baseline))
	for _, update := range batch.Updates {
		sizes = append(sizes, len(update))
	}
	req["sizes"] = sizes
	header, err := json.Marshal(req)
	if err != nil {
		return nil, ErrInvalidInput
	}
	if _, err = parseFrame(header); err != nil {
		return nil, err
	}
	frame := make([]byte, 0, 4+len(header)+batch.size())
	frame = binary.BigEndian.AppendUint32(frame, uint32(len(header)))
	frame = append(frame, header...)
	frame = append(frame, batch.Baseline...)
	for _, update := range batch.Updates {
		frame = append(frame, update...)
	}
	return frame, nil
}

// readPrepareFrame returns the header and the page's inputs, the baseline
// first when there is one. Every byte of the frame belongs to one of them.
func readPrepareFrame(frame []byte) (object, [][]byte, error) {
	if len(frame) < 4 || uint64(binary.BigEndian.Uint32(frame)) > uint64(len(frame)-4) {
		return nil, nil, ErrInvalidInput
	}
	end := 4 + int(binary.BigEndian.Uint32(frame))
	req, err := parseFrame(frame[4:end])
	if err != nil {
		return nil, nil, err
	}
	state := frame[end:]
	sizes, ok := req["sizes"].([]any)
	if !ok || len(sizes) == 0 || len(sizes) > MaxUpdates+1 || len(state) > MaxStateBytes {
		return nil, nil, ErrInvalidInput
	}
	var inputs [][]byte
	for i, raw := range sizes {
		number, _ := raw.(json.Number)
		n, err := number.Int64()
		if err != nil || n < 0 || n > int64(len(state)) {
			return nil, nil, ErrInvalidInput
		}
		if i > 0 || n > 0 {
			inputs = append(inputs, state[:n:n])
		}
		state = state[n:]
	}
	if len(state) != 0 {
		return nil, nil, ErrInvalidInput
	}
	return req, inputs, nil
}

func prepareCommand(frame []byte) (object, error) {
	req, inputs, err := readPrepareFrame(frame)
	if err != nil {
		return nil, err
	}
	for k, v := range req {
		switch k {
		case "version", "sizes", "source", "base_digest", "publisher_agent":
		case "layout", "structured", "attachments":
			if v != nil && asObject(v) == nil {
				return nil, ErrInvalidInput
			}
		default:
			return nil, ErrInvalidInput
		}
	}
	d, before, err := contentDoc(inputs)
	if err != nil {
		return nil, ErrRejected
	}
	digest, err := viewDigest(before)
	if err != nil || digest != req["base_digest"] {
		return nil, ErrRejected
	}
	next, err := editedView(before, req, nil)
	if err != nil {
		return nil, err
	}
	change := changeContent
	if isWriteBack(req) {
		change = changeInSteps
	}
	updates, err := change(d, inputs, before, next, updateBytes-1024)
	if err != nil {
		return nil, err
	}
	if digest, err = viewDigest(next); err != nil {
		return nil, err
	}
	batch := object{"kind": "noop"}
	if len(updates) > 0 {
		batch = object{"kind": "updates", "updates": encodedList(updates)}
	}
	return object{"batch": batch, "projection_digest": digest}, nil
}

// isWriteBack reports whether an edit is the page's owner writing back what so
// far only the page store has.
func isWriteBack(req object) bool {
	return asObject(req["structured"])["kind"] == "content"
}

// viewDigest names a projection by its canonical JSON.
func viewDigest(view object) (digest string, err error) {
	defer func() {
		if recover() != nil {
			digest, err = "", ErrInvalidInput
		}
	}()
	return sum64(appendJSON(nil, view)), nil
}

func editedView(before, req object, receipt *colabschema.BlockReceipt) (object, error) {
	source, ok := req["source"].(string)
	if !ok || len(source) > sourceLimit {
		return nil, ErrInvalidInput
	}
	return colabschema.EditContent(before, source, req["publisher_agent"], req["attachments"], asObject(req["layout"]), asObject(req["structured"]), receipt)
}
