// Package colabdecoder owns the byte and memory boundary of the Colab decoder child.
package colabdecoder

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json/jsontext"
	"errors"
	"io"
	"strings"
)

const (
	MaxStateBytes = 24 * 1024 * 1024
	MaxUpdates    = 5000
	// Keep the archived native request and reply frame limits.
	MaxFrameBytes = MaxStateBytes*6 + ((MaxStateBytes+2)/3)*4*2 + 1024
)

var ErrInvalidInput = errors.New("invalid Colab decoder input")

type Request struct {
	Namespace string
	Baseline  []byte
	Updates   [][]byte
	Records   jsontext.Value
	MergeOnly bool
	Rebuild   bool
	// ProjectOnly leaves the merged state out of the reply.
	ProjectOnly bool
	InputHash   [32]byte
}

func readRequest(input io.Reader) (Request, error) {
	source := &io.LimitedReader{R: input, N: MaxFrameBytes + 1}
	hash := sha256.New()
	d := jsontext.NewDecoder(io.TeeReader(source, hash))
	if err := readKind(d, '{'); err != nil {
		return Request{}, err
	}
	var request Request
	remaining := MaxStateBytes
	version := false
	for d.PeekKind() != '}' {
		name, err := readString(d)
		if err != nil {
			return Request{}, err
		}
		switch name {
		case "version":
			token, err := d.ReadToken()
			if err != nil || token.Kind() != '0' || token.String() != "1" {
				return Request{}, ErrInvalidInput
			}
			version = true
		case "namespace":
			request.Namespace, err = readString(d)
		case "baseline":
			request.Baseline, err = readState(d, &remaining)
		case "updates":
			request.Updates, err = readUpdates(d, &remaining)
		case "records":
			var raw jsontext.Value
			raw, err = d.ReadValue()
			if err == nil && raw.Kind() != 'n' {
				if raw.Kind() != '[' {
					return Request{}, ErrInvalidInput
				}
				request.Records = raw.Clone()
			}
		case "merge_only":
			request.MergeOnly, err = readBool(d)
		case "project_only":
			request.ProjectOnly, err = readBool(d)
		case "rebuild":
			request.Rebuild, err = readBool(d)
		default:
			// The native wire batch ignores members it does not name.
			_, err = d.ReadValue()
		}
		if err != nil {
			return Request{}, err
		}
	}
	if err := readKind(d, '}'); err != nil {
		return Request{}, err
	}
	if _, err := d.ReadToken(); err != io.EOF || source.N == 0 {
		return Request{}, ErrInvalidInput
	}
	if !version || request.Baseline == nil || request.Updates == nil ||
		(request.Namespace != "content" && request.Namespace != "own") ||
		(request.Records != nil && request.Namespace != "own") ||
		(request.ProjectOnly && (request.MergeOnly || request.Records != nil)) ||
		(request.Rebuild && (!request.MergeOnly || request.Namespace != "content" || len(request.Baseline) != 0)) {
		return Request{}, ErrInvalidInput
	}
	request.InputHash = [32]byte(hash.Sum(nil))
	return request, nil
}

func readKind(d *jsontext.Decoder, kind jsontext.Kind) error {
	token, err := d.ReadToken()
	if err != nil || token.Kind() != kind {
		return ErrInvalidInput
	}
	return nil
}

func readString(d *jsontext.Decoder) (string, error) {
	token, err := d.ReadToken()
	if err != nil || token.Kind() != '"' {
		return "", ErrInvalidInput
	}
	return token.String(), nil
}

func readBool(d *jsontext.Decoder) (bool, error) {
	token, err := d.ReadToken()
	if err != nil || token.Kind() != 't' && token.Kind() != 'f' {
		return false, ErrInvalidInput
	}
	return token.Bool(), nil
}

func readState(d *jsontext.Decoder, remaining *int) ([]byte, error) {
	text, err := readString(d)
	codec := base64.RawURLEncoding.Strict()
	if err != nil || len(text) > codec.EncodedLen(*remaining) || strings.ContainsAny(text, "\r\n") {
		return nil, ErrInvalidInput
	}
	raw, err := codec.DecodeString(text)
	if err != nil || len(raw) > *remaining {
		return nil, ErrInvalidInput
	}
	*remaining -= len(raw)
	return raw, nil
}

func readUpdates(d *jsontext.Decoder, remaining *int) ([][]byte, error) {
	if err := readKind(d, '['); err != nil {
		return nil, err
	}
	updates := make([][]byte, 0)
	for d.PeekKind() != ']' {
		if len(updates) == MaxUpdates {
			return nil, ErrInvalidInput
		}
		update, err := readState(d, remaining)
		if err != nil {
			return nil, err
		}
		updates = append(updates, update)
	}
	if err := readKind(d, ']'); err != nil {
		return nil, err
	}
	return updates, nil
}
