//go:build darwin || linux

package pty

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

func TestMemberOutputPrecedesExactExit(t *testing.T) {
	for _, test := range []struct {
		name string
		end  string
		exit ptyprotocol.Exit
	}{
		{"code", "exit 143", ptyprotocol.Exit{Kind: ptyprotocol.ExitCode, Value: 143}},
		{"signal", "kill -TERM $$", ptyprotocol.Exit{Kind: ptyprotocol.ExitSignal, Value: 15}},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			member, err := startMemberProcess(ctx, shortMemberRoot(t), "output", ptyprotocol.Size{Cols: 80, Rows: 24},
				ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", "printf 'first\n'; read line; printf 'last:%s\n' \"$line\"; " + test.end}})
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := member.close(); err != nil {
					t.Error(err)
				}
			}()
			var output bytes.Buffer
			var ended, sent bool
			err = member.streamOutput(ctx, func(frame ptyprotocol.ServerMessage) error {
				if ended {
					t.Fatalf("received frame after exit: %+v", frame)
				}
				if frame.Tag == ptyprotocol.ServerExited {
					ended = true
					if frame.Exit != test.exit || !bytes.HasSuffix(output.Bytes(), []byte("last:ready\r\n")) {
						t.Fatalf("exit: %+v after output %q", frame.Exit, output.String())
					}
					return nil
				}
				if frame.Tag != ptyprotocol.ServerOutput {
					t.Fatalf("unexpected frame: %+v", frame)
				}
				output.Write(frame.Data)
				if !sent && bytes.Contains(output.Bytes(), []byte("first\r\n")) {
					sent = true
					if err := member.master.SetWriteDeadline(time.Now().Add(time.Second)); err != nil {
						return err
					}
					_, err := member.master.WriteString("ready\r")
					return err
				}
				return nil
			})
			if err != nil || !ended {
				t.Fatalf("terminal output did not end: %q, %v", output.String(), err)
			}
		})
	}
}
