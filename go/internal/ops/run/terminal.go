package run

import (
	"context"
	"errors"
	"net"
	"os"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ops"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// One reader and one writer per open terminal. Detaching closes only our
// connection, never the supervisor. No queued input transfers to a new link.
type terminalWorker struct {
	// executable is Core, which shows a member of another host.
	executable string
	link       *ops.TerminalLink
	events     chan ops.BoardEvent
	cancel     context.CancelFunc
	done       chan struct{}
}

func (w *terminalWorker) stop() {
	if w.link != nil {
		w.cancel()
		<-w.done
		*w = terminalWorker{executable: w.executable}
	}
}

func (w *terminalWorker) sync(link *ops.TerminalLink) {
	if w.link == link {
		return
	}
	w.stop()
	if link == nil {
		return
	}
	executable := w.executable
	ctx, cancel := context.WithCancel(context.Background())
	w.link, w.cancel, w.events, w.done = link, cancel, make(chan ops.BoardEvent, 1), make(chan struct{})
	go func() {
		defer close(w.done)
		deliver := func(event ops.BoardEvent) bool {
			select {
			case w.events <- event:
				return true
			case <-ctx.Done():
				return false
			}
		}
		if link.Focus != "" {
			deliver(link.Left(serveClient(ctx, []string{executable, "attach", "--", link.Focus}, link, deliver)))
			return
		}
		if err := serveTerminal(ctx, link, deliver); err != nil {
			deliver(link.Ended(ptyprotocol.ServerMessage{}))
		}
	}()
}

const terminalTimeout = 3 * time.Second

func serveTerminal(ctx context.Context, link *ops.TerminalLink, deliver func(ops.BoardEvent) bool) error {
	dialer := net.Dialer{Timeout: terminalTimeout}
	conn, err := dialer.DialContext(ctx, "unix", link.Socket)
	if err != nil {
		return err
	}
	defer conn.Close()
	uid, _, err := sys.UnixPeer(conn.(*net.UnixConn))
	if err != nil || uid != uint32(os.Getuid()) {
		return errors.New("terminal owner mismatch")
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if err := writeTerminal(conn, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientHello, Version: ptyprotocol.Version}); err != nil {
		return err
	}
	if err := conn.SetReadDeadline(time.Now().Add(terminalTimeout)); err != nil {
		return err
	}
	writer, finish := context.WithCancel(ctx)
	ready := make(chan struct{})
	done := make(chan struct{})
	defer func() { finish(); conn.Close(); <-done }()
	go func() {
		defer close(done)
		select {
		case <-writer.Done():
			return
		case <-ready:
		}
		for {
			select {
			case <-writer.Done():
				return
			case msg := <-link.Writes():
				if err := writeTerminal(conn, msg); err != nil {
					conn.Close()
					return
				}
			}
		}
	}()
	decoder := ptyprotocol.NewDecoder()
	chunk := make([]byte, ptyprotocol.MaxOutput)
	var snapshot []byte
	var welcomed, collecting, shown bool
	for {
		n, err := conn.Read(chunk)
		if err != nil {
			return err
		}
		if err := decoder.Push(chunk[:n]); err != nil {
			return err
		}
		dirty := false
		for {
			msg, ok, err := decoder.NextServer()
			if err != nil {
				return err
			}
			if !ok {
				break
			}
			if !welcomed && msg.Tag != ptyprotocol.ServerWelcome && msg.Tag != ptyprotocol.ServerRefused {
				return errors.New("missing terminal welcome")
			}
			switch msg.Tag {
			case ptyprotocol.ServerWelcome:
				if welcomed || msg.Version != ptyprotocol.Version {
					return errors.New("unexpected terminal welcome")
				}
				welcomed = true
				// Fit the initial snapshot to the painted body. No input
				// is admitted before the first screen reaches the board.
				select {
				case initial := <-link.Writes():
					if initial.Tag != ptyprotocol.ClientResize {
						return errors.New("terminal input before snapshot")
					}
					if err := writeTerminal(conn, initial); err != nil {
						return err
					}
				default:
				}
				if err := writeTerminal(conn, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientSnapshot}); err != nil {
					return err
				}
				close(ready)
			case ptyprotocol.ServerSnapshotStart:
				collecting = true
				snapshot = nil
			case ptyprotocol.ServerSnapshotData:
				if !collecting || len(snapshot)+len(msg.Data) > 16<<20 {
					return errors.New("invalid terminal snapshot")
				}
				snapshot = append(snapshot, msg.Data...)
			case ptyprotocol.ServerSnapshotEnd:
				if !collecting {
					return errors.New("missing terminal snapshot start")
				}
				link.Snapshot(msg.Size, snapshot)
				snapshot, collecting, dirty, shown = nil, false, true, true
				if err := conn.SetReadDeadline(time.Time{}); err != nil {
					return err
				}
			case ptyprotocol.ServerOutput:
				if shown && !collecting {
					link.Output(msg.Data)
					dirty = true
				}
			case ptyprotocol.ServerResized:
				if shown && !collecting {
					link.Resized(msg.Size)
					dirty = true
				}
			case ptyprotocol.ServerExited:
				// The kept terminal stays connected: what runs there next
				// draws on this screen. An older supervisor closes instead.
				if dirty && !deliver(link.Show()) || !deliver(link.Ended(msg)) {
					return nil
				}
				dirty = false
			case ptyprotocol.ServerEvicted, ptyprotocol.ServerRefused:
				if dirty {
					deliver(link.Show())
				}
				deliver(link.Ended(msg))
				return nil
			default:
				return errors.New("unexpected terminal message")
			}
		}
		if dirty {
			if !deliver(link.Show()) {
				return nil
			}
		}
	}
}

func writeTerminal(conn net.Conn, msg ptyprotocol.ClientMessage) error {
	if err := conn.SetWriteDeadline(time.Now().Add(terminalTimeout)); err != nil {
		return err
	}
	_, err := conn.Write(msg.Encode())
	return err
}
