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
	req, err := parseFrame(input)
	if err != nil {
		return err
	}
	var reply object
	if cmd == "baseline" {
		reply, err = baselineCommand(req)
	} else {
		reply, err = prepareCommand(req)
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
		updates, err := changeContent(d, nil, before, view, chunk)
		if err != nil {
			return nil, err
		}
		if action["chunk_bytes"] != nil {
			reply["chunks"] = encodedList(updates)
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
	if err != nil || asObject(view["meta"])["title"] != title {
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

func prepareCommand(req object) (object, error) {
	for k, v := range req {
		switch k {
		case "version", "baseline", "updates", "source", "expected_base", "publisher_agent":
		case "layout", "structured", "attachments":
			if v != nil && asObject(v) == nil {
				return nil, ErrInvalidInput
			}
		default:
			return nil, ErrInvalidInput
		}
	}
	baseline, err := decodedList([]any{req["baseline"]}, 1, MaxStateBytes)
	if err != nil {
		return nil, err
	}
	inputs, err := decodedList(req["updates"], MaxUpdates, MaxStateBytes-len(baseline[0]))
	if err != nil {
		return nil, err
	}
	if len(baseline[0]) != 0 {
		inputs = append(baseline, inputs...)
	}
	d, before, err := contentDoc(inputs)
	if err != nil || !reflect.DeepEqual(before, req["expected_base"]) {
		return nil, ErrRejected
	}
	next, err := editedView(before, req, nil)
	if err != nil {
		return nil, err
	}
	updates, err := changeContent(d, inputs, before, next, updateBytes-1024)
	if err != nil {
		return nil, err
	}
	batch := object{"kind": "noop"}
	if len(updates) > 0 {
		batch = object{"kind": "updates", "updates": encodedList(updates)}
	}
	return object{"batch": batch, "projection": next}, nil
}

func editedView(before, req object, receipt *colabschema.BlockReceipt) (object, error) {
	source, ok := req["source"].(string)
	if !ok || len(source) > sourceLimit {
		return nil, ErrInvalidInput
	}
	return colabschema.EditContent(before, source, req["publisher_agent"], req["attachments"], asObject(req["layout"]), asObject(req["structured"]), receipt)
}
