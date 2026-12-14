package control

import (
	"bufio"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"net"
	"os"
	"strconv"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// Conversation owns the interactive client's one control connection.
type Conversation struct {
	socket *net.UnixConn
	events *bufio.Reader
	pair   bool
	until  time.Time
}

func (c Client) Begin(ctx context.Context, op, id string) (*Conversation, error) {
	request := row{"op": op}
	switch op {
	case "approve", "cancel":
		request["operationId"] = id
	case "pair":
	default:
		return nil, invalid()
	}
	conn, err := c.Connect(ctx)
	if err != nil {
		return nil, err
	}
	socket, ok := conn.(*net.UnixConn)
	if !ok {
		conn.Close()
		return nil, invalid()
	}
	if err := writeLine(conn, request, deadline(ctx)); err != nil {
		conn.Close()
		return nil, socketError(err)
	}
	// The owner bounds its offer and held-answer windows to ten minutes.
	// Bound even a silent peer or a partially written final event.
	until := time.Now().Add(10*time.Minute + RequestWait)
	if err := socket.SetReadDeadline(until); err != nil {
		conn.Close()
		return nil, socketError(err)
	}
	return &Conversation{socket: socket, events: bufio.NewReaderSize(conn, LineBytes+1), pair: op == "pair", until: until}, nil
}
func (s *Conversation) Close() error { return s.socket.Close() }
func (s *Conversation) Next() (map[string]jsontext.Value, error) {
	d, err := readLine(s.events)
	if err != nil {
		if s.pair && errors.Is(err, io.EOF) {
			return nil, remoteprotocol.NewError("REMOTE_PAIRING_ENDED", "Pairing ended.")
		}
		return nil, socketError("missing or invalid owner event")
	}
	if s.pair && d.text("event") == "offer" && string(d["ownerPolicyVersion"]) != strconv.Itoa(remoteprotocol.OwnerPolicyVersion) {
		return nil, outdated()
	}
	return checkedReply(d)
}

// AnswerLine gives the owner stream priority over stdin, including when a
// partial answer is pending. No reader can outlive the offer or consume input
// intended for the next command. A false result means read the next event.
func (s *Conversation) AnswerLine(input *os.File) (string, bool, error) {
	var line []byte
	for s.events.Buffered() == 0 {
		remaining := time.Until(s.until)
		if remaining <= 0 {
			return "", false, socketError("owner confirmation expired")
		}
		ready, err := sys.PollSockets(s.socket, input, [2]sys.SocketInterest{{Read: true}, {Read: true}}, remaining)
		if err != nil {
			return "", false, err
		}
		if ready[0].Read {
			break
		}
		if !ready[1].Read {
			continue
		}
		var b [1]byte
		n, err := input.Read(b[:])
		if err != nil && !errors.Is(err, io.EOF) {
			return "", false, err
		}
		if n == 0 || b[0] == '\n' {
			return string(line), true, nil
		}
		if len(line) >= LineBytes {
			return "", true, nil
		}
		line = append(line, b[0])
	}
	return "", false, nil
}
func (s *Conversation) Answer(confirm bool, policy *remoteprotocol.OwnerPolicy) error {
	reply := row{"op": "refuse"}
	if confirm {
		reply["op"] = "confirm"
		if policy != nil {
			// An absent allowlist is null. An explicit empty list is invalid.
			raw, err := json.Marshal(policy, json.FormatNilSliceAsNull(true))
			if err != nil {
				return err
			}
			reply["policy"] = jsontext.Value(raw)
		}
	}
	if err := writeLine(s.socket, reply, time.Now().Add(RequestWait)); err != nil {
		return socketError(err)
	}
	return nil
}
