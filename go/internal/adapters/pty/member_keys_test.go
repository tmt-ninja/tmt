//go:build darwin || linux

package pty

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

// TestMemberKeysStopOnceAShellIsInFront: the program takes the first key and
// leaves its shell, which would run what follows.
func TestMemberKeysStopOnceAShellIsInFront(t *testing.T) {
	address := jobFixture(t, ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c",
		`stty raw -echo; printf ready; head -c 3 >/dev/null; printf 'took the key'; stty sane; exec /bin/sh -i`}}, 90*time.Second)
	root, client, identity, binding := publishPrivateJobBinding(t, address)
	waitMemberOutput(t, client, "ready")
	typing, err := openMemberInput(t.Context(), root, identity, binding, false)
	if err != nil {
		t.Fatal(err)
	}
	defer typing.Close()

	keys := []ports.KeyStep{{Key: "Down"}, {Literal: "echo literal-$((1))"}, {Key: "Enter"}}
	looks := 0
	err = typeMemberKeys(t.Context(), typing, keys, func() error {
		looks++
		err := runtime.RefuseShell(t.Context(), binding.PanePID)
		// The first key ends the program: the second look comes once it has.
		for end := time.Now().Add(2 * time.Second); looks > 1 && !errors.Is(err, runtime.ErrShellInFront) && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			err = runtime.RefuseShell(t.Context(), binding.PanePID)
		}
		return err
	})
	if err == nil || errors.Is(err, runtime.ErrShellInFront) || !strings.Contains(err.Error(), "only 1 of 3 keys") || looks != 2 {
		t.Fatalf("after %d looks: %v; want an uncertain result after the first key", looks, err)
	}
	if err := SendMemberKeys(t.Context(), root, identity, binding, keys); !errors.Is(err, runtime.ErrShellInFront) {
		t.Fatalf("a shell before the first key: %v", err)
	}

	sendMemberFrame(t, client, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientInput, Data: []byte("echo last-$((1))\r")})
	var output []byte
	for !bytes.Contains(output, []byte("last-1")) {
		frame, err := client.receive()
		if err != nil {
			t.Fatalf("got %q, then %v", output, err)
		}
		output = append(output, frame.Data...)
	}
	if !bytes.Contains(output, []byte("took the key")) || bytes.Contains(output, []byte("literal-")) {
		t.Fatalf("the terminal shows %q", output)
	}
}
