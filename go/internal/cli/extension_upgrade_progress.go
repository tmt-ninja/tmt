package cli

import (
	"bytes"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"io"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

const (
	extensionProgressCapability = "{\"upgradeProgress\":1}\n"
	extensionProgressLimit      = 1 << 20
	extensionProgressLineLimit  = 1024
	extensionProgressInterval   = 100 * time.Millisecond
)

type extensionProgressRecord struct {
	Version int                    `json:"version"`
	Product string                 `json:"product"`
	Event   extensionProgressEvent `json:"event"`
}

type extensionProgressEvent struct {
	Kind          string   `json:"kind"`
	Version       string   `json:"version,omitempty"`
	ArchiveBytes  *uint64  `json:"archive_bytes,omitempty"`
	ReceivedBytes *uint64  `json:"received_bytes,omitempty"`
	TotalBytes    **uint64 `json:"total_bytes,omitempty"`
	Warning       *bool    `json:"warning,omitempty"`
}

// The native child owns a fresh sender for each product. Progress is
// advisory: a closed stream or exceeded bound cannot change the result.
type extensionProgressSender struct {
	output       io.Writer
	product      string
	written      int
	disabled     bool
	lastDownload time.Time
	pending      *extensionProgressEvent
	// A block that showed a line and no final one is still open.
	started, finished bool
}

// filtered drops the replay of a download that was already shown while it
// ran ahead of the activation (complete.rs Run::apply, `streamed`).
func (s *extensionProgressSender) filtered(streamed bool) func(release.NativeProgress) {
	if s == nil || s.output == nil {
		return nil
	}
	return func(progress release.NativeProgress) {
		if streamed && (progress.Kind == "selected" || progress.Kind == "download" || progress.Kind == "downloaded") {
			return
		}
		s.observe(progress)
	}
}

// closeOpen sends a stopped line for a block left open (complete.rs close).
func (s *extensionProgressSender) closeOpen() {
	if s.started && !s.finished {
		s.settle(true, false)
	}
}

// lockedProgressWriter serializes whole progress lines: downloads report
// from their own goroutines while an activation reports from the caller's.
type lockedProgressWriter struct {
	mu     sync.Mutex
	output io.Writer
}

func (w *lockedProgressWriter) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n, err := w.output.Write(data)
	if err == nil && n == len(data) {
		if flusher, ok := w.output.(interface{ Flush() error }); ok {
			err = flusher.Flush()
		}
	}
	return n, err
}

func (s *extensionProgressSender) observe(progress release.NativeProgress) {
	s.observeAt(progress, time.Now())
}

func (s *extensionProgressSender) observeAt(progress release.NativeProgress, now time.Time) {
	event := extensionProgressEvent{Kind: progress.Kind}
	switch progress.Kind {
	case "selected":
		s.pending = nil
		s.lastDownload = time.Time{}
		event.Version, event.ArchiveBytes = progress.Version, &progress.ArchiveBytes
	case "download":
		event.ReceivedBytes = &progress.ReceivedBytes
		event.TotalBytes = &progress.TotalBytes
		complete := progress.TotalBytes != nil && *progress.TotalBytes == progress.ReceivedBytes
		if !complete && !s.lastDownload.IsZero() && now.Sub(s.lastDownload) < extensionProgressInterval {
			s.pending = &event
			return
		}
		s.lastDownload = now
		s.pending = nil
	case "downloaded", "verifying", "verified", "activating", "activated":
		s.flushDownload()
	default:
		return
	}
	s.send(event)
}

func (s *extensionProgressSender) settle(failed, warning bool) {
	s.flushDownload()
	if failed {
		s.send(extensionProgressEvent{Kind: "failed"})
		return
	}
	s.send(extensionProgressEvent{Kind: "settled", Warning: &warning})
}

func (s *extensionProgressSender) flushDownload() {
	if s.pending != nil {
		s.send(*s.pending)
		s.pending = nil
	}
}

func (s *extensionProgressSender) send(event extensionProgressEvent) {
	s.started = true
	s.finished = s.finished || event.Kind == "settled" || event.Kind == "failed"
	if s.output == nil || s.disabled {
		return
	}
	data, err := output.Marshal(extensionProgressRecord{Version: 1, Product: s.product, Event: event})
	data = append(data, '\n')
	if err != nil || len(data) > extensionProgressLineLimit || s.written+len(data) > extensionProgressLimit {
		s.disabled = true
		return
	}
	s.written += len(data)
	n, err := s.output.Write(data)
	if err == nil && n == len(data) {
		if flusher, ok := s.output.(interface{ Flush() error }); ok {
			err = flusher.Flush()
		}
	}
	s.disabled = err != nil || n != len(data)
}

// extensionProgressDecoder mirrors native_progress.rs::child::Decoder. A
// malformed frame or bound violation permanently disables delivery.
type extensionProgressDecoder struct {
	pending  []byte
	received int
	invalid  bool
}

func (d *extensionProgressDecoder) feed(chunk []byte, observe func(extensionProgressRecord)) {
	if d.invalid {
		return
	}
	if len(chunk) > extensionProgressLimit-d.received {
		d.invalid = true
		return
	}
	d.received += len(chunk)
	for len(chunk) != 0 {
		line, tail, complete := bytes.Cut(chunk, []byte{'\n'})
		size := len(d.pending) + len(line)
		if complete {
			size++ // The native line bound includes the delimiter.
		}
		if size > extensionProgressLineLimit {
			d.invalid = true
			return
		}
		d.pending = append(d.pending, line...)
		if !complete {
			return
		}
		record, valid := decodeExtensionProgressRecord(d.pending)
		if !valid {
			d.invalid = true
			return
		}
		d.pending = d.pending[:0]
		observe(record)
		chunk = tail
	}
}

func (d *extensionProgressDecoder) complete() bool {
	return !d.invalid && len(d.pending) == 0
}

func decodeExtensionProgressRecord(data []byte) (extensionProgressRecord, bool) {
	var fields, eventFields map[string]jsontext.Value
	// Native reads a serde_json::Value. An object keeps the last member with
	// a given key before the protocol checks its field count and types.
	duplicateKeys := jsontext.AllowDuplicateNames(true)
	if jsonv2.Unmarshal(data, &fields, duplicateKeys) != nil || len(fields) != 3 ||
		string(fields["version"]) != "1" || fields["event"].Kind() != '{' ||
		jsonv2.Unmarshal(fields["event"], &eventFields, duplicateKeys) != nil {
		return extensionProgressRecord{}, false
	}
	product := extensionPlanString(fields["product"])
	if !slices.ContainsFunc(officialExtensions, func(ext extensionProduct) bool { return ext.name == product }) {
		return extensionProgressRecord{}, false
	}
	event, valid := decodeExtensionProgressEvent(eventFields)
	return extensionProgressRecord{Version: 1, Product: product, Event: event}, valid
}

func decodeExtensionProgressEvent(fields map[string]jsontext.Value) (extensionProgressEvent, bool) {
	event := extensionProgressEvent{Kind: extensionPlanString(fields["kind"])}
	switch event.Kind {
	case "selected":
		event.Version = extensionPlanString(fields["version"])
		event.ArchiveBytes = extensionProgressUint(fields["archive_bytes"])
		return event, len(fields) == 3 && len(event.Version) > 0 && len(event.Version) <= 128 && event.ArchiveBytes != nil
	case "download":
		event.ReceivedBytes = extensionProgressUint(fields["received_bytes"])
		raw := fields["total_bytes"]
		total := extensionProgressUint(raw)
		event.TotalBytes = &total
		return event, len(fields) == 3 && event.ReceivedBytes != nil && (raw.Kind() == 'n' || total != nil)
	case "settled":
		raw := fields["warning"]
		warning := raw.Kind() == 't'
		event.Warning = &warning
		return event, len(fields) == 2 && (raw.Kind() == 't' || raw.Kind() == 'f')
	case "downloaded", "verifying", "verified", "activating", "activated", "failed":
		return event, len(fields) == 1
	default:
		return extensionProgressEvent{}, false
	}
}

func extensionProgressUint(raw jsontext.Value) *uint64 {
	if raw.Kind() != '0' {
		return nil
	}
	value, err := strconv.ParseUint(string(raw), 10, 64)
	if err != nil {
		return nil
	}
	return &value
}
