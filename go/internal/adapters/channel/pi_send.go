//go:build darwin || linux

package channel

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const (
	piHandshake  = 2 * time.Second
	piLineLimit  = 4096
	piFrameLimit = 7 * 1024 * 1024
)

// PiRequest correlates one request attempt with the receipt window that the
// caller reserved for it (native send's request tuple).
type PiRequest struct {
	Attempt    string
	Urgent     bool
	DeadlineMs *uint64
}

// PiDelivery is one already-claimed delivery to the exact Pi binding.
type PiDelivery struct {
	Root     home.Root
	Identity core.Identity
	Binding  *core.Binding
	Content  string
	Request  *PiRequest
	NowMs    func() uint64
}

// PiSendResult adds native DeliveryAcceptance::MessageStarted: the extension
// receipt proves Pi started this exact message in this session.
type PiSendResult struct {
	SendResult
	Started bool
}

type piHello struct {
	Version uint8  `json:"version"`
	Session string `json:"session"`
	PID     uint64 `json:"pid"`
}

type piFrame struct {
	Version    uint8  `json:"version"`
	Generation string `json:"generation"`
	Session    string `json:"session"`
	Attempt    string `json:"attempt"`
	Urgent     bool   `json:"urgent"`
	Deadline   uint64 `json:"deadline"`
	Content    string `json:"content"`
}

func piDenied(fault SendFault) PiSendResult { return PiSendResult{SendResult: denied(fault)} }

func piUnacknowledged() PiSendResult {
	return PiSendResult{SendResult: SendResult{Outcome: SendUnacknowledged}}
}

// SendPi is native drivers/pi/channel.rs send. Unsupported permits only the
// separate pane-level paste guard; every other outcome forbids paste.
func SendPi(ctx context.Context, runner ports.Process, in PiDelivery) PiSendResult {
	b := in.Binding
	if b == nil {
		return PiSendResult{SendResult: SendResult{Outcome: SendUnsupported}}
	}
	if !filepath.IsAbs(in.Root.Dir) {
		return piDenied(ChannelUnverifiable)
	}
	directory := piChannelDirectory(in.Root)
	record, err := readPiRecord(directory, string(b.ID))
	if err != nil {
		return piDenied(ChannelInvalidRecord)
	}
	if record == nil {
		return PiSendResult{SendResult: SendResult{Outcome: SendUnsupported}}
	}
	if !piDirectoryPrivate(directory) || record.Version != 1 || record.BindingID != string(b.ID) ||
		record.IdentityID == "" || record.IdentityID != string(in.Identity.ID) || !piPaneMatches(record.Pane, *b) {
		return piDenied(ChannelMismatch)
	}
	owner := record.LaunchOwner.incarnation()
	if !owner.Valid() {
		return piDenied(ChannelInvalidRecord)
	}
	ownerProcess := core.ProcessIncarnation{PID: uint64(owner.PID), StartIdentity: owner.Start}
	if launch := b.Session.LaunchOwner; launch == nil || *launch != ownerProcess {
		if launch != nil && piLiveness(ctx, runner, *launch) == runtime.Alive {
			return PiSendResult{SendResult: SendResult{Outcome: SendUnsupported}}
		}
		return piDenied(ChannelMismatch)
	}
	if piLiveness(ctx, runner, ownerProcess) != runtime.Alive {
		return piDenied(ChannelStale)
	}
	key, session := b.Session.Runtime, b.Session.ProviderSessionID
	if key == nil || session == nil {
		return piDenied(ChannelNotReady)
	}
	if b.Session.RuntimeState != "running" || record.Foreground == nil || !record.Foreground.incarnation().Valid() ||
		*record.Foreground != storedProcess(*key) || piLiveness(ctx, runner, *key) != runtime.Alive {
		return piDenied(ChannelNotReady)
	}
	if in.Request == nil || in.Request.DeadlineMs == nil {
		return piDenied(ChannelRefused)
	}
	conn, err := net.Dial("unix", filepath.Join(directory, string(b.ID)+".sock"))
	if err != nil {
		return piDenied(ChannelUnreachable)
	}
	defer conn.Close()
	unix, _ := conn.(*net.UnixConn)
	if _, pid, err := sys.UnixPeer(unix); err != nil || pid <= 0 || uint64(pid) != key.PID ||
		piLiveness(ctx, runner, *key) != runtime.Alive {
		return piDenied(ChannelMismatch)
	}
	line, err := piReadLine(conn, time.Now().Add(piHandshake))
	var hello piHello
	if err != nil || !bytes.HasSuffix(line, []byte("\n")) || !piStrict(line, &hello, "version", "session", "pid") ||
		hello.Version != 1 || hello.PID != key.PID || hello.Session != *session {
		return piDenied(ChannelMismatch)
	}
	deadline := *in.Request.DeadlineMs
	now := in.NowMs()
	remaining := uint64(0)
	if deadline > now {
		remaining = deadline - now
	}
	if remaining == 0 || remaining > uint64(PiReceiptWindow.Milliseconds()) {
		return piDenied(ChannelNotReady)
	}
	limit := time.Now().Add(time.Duration(remaining) * time.Millisecond)
	frame, err := output.Marshal(piFrame{Version: 1, Generation: record.Generation, Session: *session,
		Attempt: in.Request.Attempt, Urgent: in.Request.Urgent, Deadline: deadline, Content: in.Content})
	if err != nil {
		return piDenied(ChannelRefused)
	}
	frame = append(frame, '\n')
	if len(frame) > piFrameLimit {
		return piDenied(ChannelTooLarge)
	}
	if conn.SetWriteDeadline(limit) != nil {
		return piUnacknowledged()
	}
	if refused, ok := checkSend(ctx); !ok {
		return PiSendResult{SendResult: refused}
	}
	if _, err := conn.Write(frame); err != nil {
		return piUnacknowledged()
	}
	reply, err := piReadLine(conn, limit)
	if err != nil || !bytes.HasSuffix(reply, []byte("\n")) {
		return piUnacknowledged()
	}
	var refused struct {
		Outcome string `json:"outcome"`
	}
	if piStrict(reply, &refused, "outcome") && refused.Outcome == "refused" {
		return piDenied(ChannelRefused)
	}
	var started struct {
		Outcome    string `json:"outcome"`
		Attempt    string `json:"attempt"`
		Generation string `json:"generation"`
		Session    string `json:"session"`
		SHA256     string `json:"sha256"`
	}
	digest := sha256.Sum256([]byte(in.Content))
	if piStrict(reply, &started, "outcome", "attempt", "generation", "session", "sha256") && started.Outcome == "started" &&
		started.Attempt == in.Request.Attempt && started.Session == *session && started.Generation == record.Generation &&
		started.SHA256 == hex.EncodeToString(digest[:]) {
		return PiSendResult{SendResult: SendResult{Outcome: SendQueued}, Started: true}
	}
	return piUnacknowledged()
}

// piStrict decodes one JSON object with exactly these non-null fields.
func piStrict(line []byte, into any, names ...string) bool {
	object, err := strictObject(bytes.TrimSuffix(line, []byte("\n")), names...)
	if err != nil || len(object) != len(names) || !requiredFields(object, names...) {
		return false
	}
	return into == nil || json.Unmarshal(line, into) == nil
}

// piReadLine is native read_line_until: bytes up to and including the first
// newline, at most piLineLimit, within one deadline.
func piReadLine(conn net.Conn, deadline time.Time) ([]byte, error) {
	if err := conn.SetReadDeadline(deadline); err != nil {
		return nil, err
	}
	line := make([]byte, 0, 256)
	chunk := make([]byte, 8192)
	for len(line) < piLineLimit {
		n, err := conn.Read(chunk[:min(len(chunk), piLineLimit-len(line))])
		line = append(line, chunk[:n]...)
		if end := bytes.IndexByte(line, '\n'); end >= 0 {
			return line[:end+1], nil
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return line, nil
			}
			return nil, err
		}
	}
	return line, nil
}

func piDirectoryPrivate(directory string) bool {
	info, err := os.Lstat(directory)
	return err == nil && info.IsDir() && sys.FileOwnedByEffectiveUser(info) && info.Mode().Perm()&0o077 == 0
}

func piPaneMatches(recorded *paneRecord, b core.Binding) bool {
	pane := recordedPane(b)
	complete := pane.ServerID != "" && pane.SocketPath != "" && pane.ServerPID > 0 && pane.ServerStartTime != "" &&
		pane.PaneID != "" && pane.PanePID > 0
	return complete && recorded != nil && *recorded == pane
}
