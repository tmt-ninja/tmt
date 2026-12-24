package extserve

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// Private startup records: a tag, a four-byte big-endian length and a JSON
// payload, read under one absolute deadline so a byte-at-a-time peer cannot
// renew the budget.
const (
	pulse  = 20 * time.Millisecond
	header = 5

	Ready    byte = 1
	Failed   byte = 2
	Accept   byte = 3
	Accepted byte = 4
	Cancel   byte = 5
)

// ErrBroken is a record that could not be exchanged intact in time.
var ErrBroken = errors.New("startup record broken")

var errStopped = errors.New("startup stopped")

// readExactUntil fills buf before deadline, polling stop every pulse. The
// deadline covers partial headers and payloads alike.
func readExactUntil(conn *net.UnixConn, buf []byte, deadline time.Time, stop *atomic.Bool) error {
	for offset := 0; offset < len(buf); {
		now := time.Now()
		if stop.Load() {
			return errStopped
		}
		if !now.Before(deadline) {
			return os.ErrDeadlineExceeded
		}
		if err := conn.SetReadDeadline(minTime(deadline, now.Add(pulse))); err != nil {
			return err
		}
		n, err := conn.Read(buf[offset:])
		offset += n
		switch {
		case err == nil:
		case errors.Is(err, os.ErrDeadlineExceeded):
		case n == 0 && errors.Is(err, io.EOF):
			return io.ErrUnexpectedEOF
		case errors.Is(err, io.EOF):
		default:
			return err
		}
	}
	return nil
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// encodePayload is serde_json's compact encoding of value: no HTML escapes
// and no trailing newline.
func encodePayload(value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buffer.Bytes(), []byte("\n")), nil
}

// WriteFrame writes one record of at most limit bytes, header included.
func WriteFrame(conn *net.UnixConn, tag byte, value any, limit int) error {
	frame, err := encodeFrame(tag, value, limit)
	if err != nil {
		return err
	}
	if _, err := conn.Write(frame); err != nil {
		return ErrBroken
	}
	return nil
}

func encodeFrame(tag byte, value any, limit int) ([]byte, error) {
	payload, err := encodePayload(value)
	if err != nil || len(payload) > limit-header {
		return nil, ErrBroken
	}
	frame := make([]byte, header, header+len(payload))
	frame[0] = tag
	binary.BigEndian.PutUint32(frame[1:], uint32(len(payload)))
	return append(frame, payload...), nil
}

// ReadyFits reports whether Ready can send value in one record. A product asks
// before it adds something that its readiness does not need.
func (h *Handshake) ReadyFits(value any) bool {
	_, err := encodeFrame(Ready, value, h.Timing.RecordBytes)
	return err == nil
}

// ReadFrame reads one Ready or Failed record before deadline. Its payload is
// a non-empty, valid JSON text of at most limit bytes with the header.
func ReadFrame(conn *net.UnixConn, deadline time.Time, stop *atomic.Bool, limit int) (byte, json.RawMessage, error) {
	var head [header]byte
	if readExactUntil(conn, head[:], deadline, stop) != nil {
		return 0, nil, ErrBroken
	}
	if head[0] != Ready && head[0] != Failed {
		return 0, nil, ErrBroken
	}
	length := int(binary.BigEndian.Uint32(head[1:]))
	if length == 0 || length > limit-header {
		return 0, nil, ErrBroken
	}
	payload := make([]byte, length)
	if readExactUntil(conn, payload, deadline, stop) != nil || !utf8.Valid(payload) || !json.Valid(payload) {
		return 0, nil, ErrBroken
	}
	return head[0], payload, nil
}
