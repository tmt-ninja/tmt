package cli

import (
	"encoding/json"
	"io"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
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

func (s *extensionProgressSender) settle(failed bool) {
	s.flushDownload()
	if failed {
		s.send(extensionProgressEvent{Kind: "failed"})
		return
	}
	warning := false
	s.send(extensionProgressEvent{Kind: "settled", Warning: &warning})
}

func (s *extensionProgressSender) flushDownload() {
	if s.pending != nil {
		s.send(*s.pending)
		s.pending = nil
	}
}

func (s *extensionProgressSender) send(event extensionProgressEvent) {
	if s.output == nil || s.disabled {
		return
	}
	data, err := json.Marshal(extensionProgressRecord{Version: 1, Product: s.product, Event: event})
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
