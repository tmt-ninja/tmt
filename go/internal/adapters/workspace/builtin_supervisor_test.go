package workspace

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

func TestMain(m *testing.M) { os.Exit(clitest.RunGuarded(m, false)) }

func closeBuiltinSupervisor(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSocket == 0 || !privateOwned(info) {
		return errors.New("supervisor socket is not private")
	}
	conn, err := net.DialTimeout("unix", path, time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	unix, ok := conn.(*net.UnixConn)
	if !ok {
		return errors.New("supervisor connection is not a Unix peer")
	}
	uid, _, err := sys.UnixPeer(unix)
	if err != nil || int(uid) != os.Geteuid() {
		return errors.New("supervisor peer owner mismatch")
	}
	deadline := time.Now().Add(3 * time.Second)
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}
	hello := ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientHello, Version: ptyprotocol.Version}
	if _, err := conn.Write(hello.Encode()); err != nil {
		return err
	}
	welcome, err := readBuiltinSupervisorFrame(conn)
	if err != nil {
		return err
	}
	if welcome.Tag != ptyprotocol.ServerWelcome || welcome.Version != ptyprotocol.Version {
		return errors.New("supervisor peer did not welcome the connection")
	}
	closeMember := ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientControl,
		Control: &ptyprotocol.Control{Tag: ptyprotocol.ControlClose}}
	if _, err := conn.Write(closeMember.Encode()); err != nil {
		return err
	}
	for {
		message, err := readBuiltinSupervisorFrame(conn)
		if err != nil {
			return err
		}
		if message.Control != nil {
			if message.Control.Tag != ptyprotocol.ReplyApplied || !message.Control.Applied {
				return errors.New("private supervisor supervisor refused close")
			}
			break
		}
	}
	lock := strings.TrimSuffix(path, ".sock") + ".lock"
	for {
		_, socketErr := os.Lstat(path)
		_, lockErr := os.Lstat(lock)
		if os.IsNotExist(socketErr) && os.IsNotExist(lockErr) {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("private supervisor supervisor kept its socket or lock")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func readBuiltinSupervisorFrame(r io.Reader) (ptyprotocol.ServerMessage, error) {
	var header [5]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return ptyprotocol.ServerMessage{}, err
	}
	size := binary.BigEndian.Uint32(header[1:])
	if size > ptyprotocol.MaxPayload {
		return ptyprotocol.ServerMessage{}, errors.New("oversized supervisor frame")
	}
	payload := make([]byte, size)
	if _, err := io.ReadFull(r, payload); err != nil {
		return ptyprotocol.ServerMessage{}, err
	}
	return ptyprotocol.ReadServerMessage(header[0], payload)
}
