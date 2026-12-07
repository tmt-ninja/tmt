package jsondocument

import (
	"bytes"
	"encoding/json/jsontext"
	"io"
	"math"
	"strconv"
)

// Number is native tmt-adapters json_document.rs normalize_numbers
// for one number token: tmt's editable JSON documents were once written by
// JavaScript, so a number means what JSON.parse and JSON.stringify make of it.
// A whole binary64 value becomes an integer, a value outside binary64 becomes
// null, and anything else stays a float.
func Number(raw []byte) (jsontext.Token, error) {
	number, err := strconv.ParseFloat(string(raw), 64)
	if math.IsInf(number, 0) {
		return jsontext.Null, nil
	}
	if err != nil {
		return jsontext.Token{}, err
	}
	switch {
	case math.Trunc(number) == number && number >= 0 && number < float64(math.MaxUint64):
		return jsontext.Uint(uint64(number)), nil
	case math.Trunc(number) == number && number < 0 && number >= float64(math.MinInt64):
		return jsontext.Int(int64(number)), nil
	default:
		return jsontext.Float(number), nil
	}
}

// Normalize is native json_document.rs parse for a document that
// is decoded afterwards: the same text with every number replaced by
// Number. Member order and duplicate names are kept for the
// decoder that follows to judge. Native applies it to editable documents only
// (config, workspace snapshots and indexes, pane metadata), never to retained
// request or response bodies.
func Normalize(data []byte) ([]byte, error) {
	decoder := jsontext.NewDecoder(bytes.NewReader(data), jsontext.AllowDuplicateNames(true))
	var out bytes.Buffer
	encoder := jsontext.NewEncoder(&out, jsontext.AllowDuplicateNames(true))
	for depth := 0; ; {
		kind := decoder.PeekKind()
		if kind == '0' {
			raw, err := decoder.ReadValue()
			if err != nil {
				return nil, err
			}
			token, err := Number(raw)
			if err != nil {
				return nil, err
			}
			if err := encoder.WriteToken(token); err != nil {
				return nil, err
			}
		} else {
			token, err := decoder.ReadToken()
			if err != nil {
				return nil, err
			}
			switch token.Kind() {
			case '{', '[':
				depth++
			case '}', ']':
				depth--
			}
			if err := encoder.WriteToken(token); err != nil {
				return nil, err
			}
		}
		if depth == 0 {
			break
		}
	}
	// Exactly one value: only the end of input may follow it. A second value
	// and malformed trailing text are both not a JSON document.
	if _, err := decoder.ReadToken(); err != io.EOF {
		return nil, strconv.ErrSyntax
	}
	return bytes.TrimSuffix(out.Bytes(), []byte("\n")), nil
}
