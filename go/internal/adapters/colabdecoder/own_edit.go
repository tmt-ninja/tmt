package colabdecoder

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"

	"github.com/reearth/ygo/crdt"
	"github.com/reearth/ygo/encoding"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

const ownRecordsPerEdit = 32

type ownRecord struct {
	Root, Key string
	Value     any
}

// parseOwnRecords reads the request's records: one to 32 {root, key, value},
// each a distinct cell of an own root and valid where it would be stored.
func parseOwnRecords(raw []byte) ([]ownRecord, error) {
	value, err := decodeProjectionJSON(raw)
	list, ok := value.([]any)
	if err != nil || !ok || len(list) == 0 || len(list) > ownRecordsPerEdit {
		return nil, ErrInvalidInput
	}
	seen := make(map[[2]string]bool)
	records := make([]ownRecord, 0, len(list))
	for _, item := range list {
		fields, ok := item.(map[string]any)
		if !ok || len(fields) != 3 {
			return nil, ErrInvalidInput
		}
		root, rootOK := fields["root"].(string)
		key, keyOK := fields["key"].(string)
		value, valueOK := fields["value"]
		cell := [2]string{root, key}
		if !rootOK || !keyOK || !valueOK || !isOwnRoot(root) || seen[cell] ||
			colabschema.ValidateOwnRecord(root, key, value) != nil {
			return nil, ErrInvalidInput
		}
		seen[cell] = true
		records = append(records, ownRecord{root, key, value})
	}
	return records, nil
}

func validateOwnRecords(raw []byte) error {
	_, err := parseOwnRecords(raw)
	return err
}

// editOwn writes only the admitted records, as one update after the
// document's state, and projects the result. A retired record is not free
// space, and a visible record changes only by advancing its lock.
func editOwn(doc *crdt.Doc, before map[string]any, raw []byte) ([]byte, any, error) {
	records, err := parseOwnRecords(raw)
	if err != nil {
		return nil, nil, err
	}
	writes := make([]ownRecord, 0, len(records))
	for _, record := range records {
		existing, visible := before[record.Root].(map[string]any)[record.Key]
		if !visible && doc.GetMap(record.Root).Has(record.Key) {
			return nil, nil, ErrRejected
		}
		if visible {
			if string(appendJSON(nil, existing)) == string(appendJSON(nil, record.Value)) {
				continue
			}
			if !colabschema.EditLockAdvances(existing, record.Value, record.Root, record.Key) {
				return nil, nil, ErrRejected
			}
		}
		writes = append(writes, record)
	}
	vector := doc.StateVector()
	var failed bool
	doc.Transact(func(txn *crdt.Transaction) {
		for _, record := range writes {
			value, ok := anyFromJSON(record.Value)
			if !ok {
				failed = true
				return
			}
			txn.GetMap(record.Root).Set(txn, record.Key, value)
		}
	})
	if failed {
		return nil, nil, ErrRejected
	}
	merged := crdt.EncodeStateAsUpdateV1(doc, vector)
	projection, err := project(doc, "own")
	if err != nil {
		return nil, nil, err
	}
	return merged, projection, nil
}

// anyFromJSON is yrs Any::from_json with yrs's number encoding: an integer
// within 32 bits is a varint, else the narrowest exact float, else a BigInt.
func anyFromJSON(value any) (any, bool) {
	switch v := value.(type) {
	case nil, bool, string:
		return v, true
	case json.Number:
		literal := string(v)
		if !strings.ContainsAny(literal, ".eE") {
			n, err := strconv.ParseInt(literal, 10, 64)
			return encodedInt(n), err == nil
		}
		f, err := strconv.ParseFloat(literal, 64)
		if err != nil || math.IsInf(f, 0) {
			return nil, false
		}
		const safe = 1<<53 - 1
		if f <= safe && f > -safe && math.Trunc(f) == f {
			return encodedInt(int64(f)), true
		}
		return f, true
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			converted, ok := anyFromJSON(item)
			if !ok {
				return nil, false
			}
			out[i] = converted
		}
		return out, true
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			converted, ok := anyFromJSON(item)
			if !ok {
				return nil, false
			}
			out[key] = converted
		}
		return out, true
	}
	return nil, false
}

func encodedInt(n int64) any {
	switch {
	case n >= -0x7FFFFFFF && n <= 0x7FFFFFFF:
		return n
	case saturatingInt(float64(float32(n))) == n:
		return float32(n)
	case saturatingInt(float64(n)) == n:
		return float64(n)
	}
	return encoding.BigInt(n)
}

// saturatingInt is Rust's float-to-i64 `as` cast.
func saturatingInt(f float64) int64 {
	i, _ := losslessInt(f)
	return i
}
