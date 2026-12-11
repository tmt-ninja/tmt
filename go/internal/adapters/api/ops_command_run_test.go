//go:build darwin || linux

package api

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

func TestOpsRunCommandDecoderPinsTargetFields(t *testing.T) {
	const identity = "11111111-1111-4111-8111-111111111111"
	const binding = "22222222-2222-4222-8222-222222222222"
	member := `{"command":"exit 0","target":{"kind":"member","identityId":"` + identity + `","roomId":null,"cwd":"/here","bindingId":"` + binding + `","paneIncarnation":"known"},"stream":true}`
	in, ok := decodeOpsRunCommand([]byte(member))
	if target, typed := in.target.(opsMemberCommand); !ok || !typed ||
		target.IdentityID != identity || target.BindingID != core.BindingID(binding) || !in.stream {
		t.Fatalf("admitted member = %+v, %t", in, ok)
	}
	for _, invalid := range []string{
		strings.Replace(member, `"stream":true`, `"stream":null`, 1),
		strings.Replace(member, `"cwd":"/here"`, `"cwd":"relative"`, 1),
		strings.Replace(member, `"paneIncarnation":"known"`, `"paneIncarnation":""`, 1),
		`{"command":"exit 0","target":{"kind":"saved","terminalId":"` + identity + `","expectedRevision":1}}`,
		`{"command":"exit 0","target":{"kind":"local","cwd":"/here","bindingId":"` + binding + `"}}`,
	} {
		if parsed, ok := decodeOpsRunCommand([]byte(invalid)); ok {
			t.Fatalf("invalid command parsed: %+v", parsed)
		}
	}
}

func TestOpsRunCommandStreamsOnceAndKeepsExactFinalOutput(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SHELL", "/bin/sh")
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	s := requestSession{root: root}
	t.Cleanup(func() {
		if err := s.close(); err != nil {
			t.Error(err)
		}
	})
	dir := t.TempDir()
	body, err := json.Marshal(map[string]any{"command": "printf '\\033[31mred\\033[0m'; printf err >&2; exit 7",
		"stream": true, "target": opsLocalCommand{Kind: "local", Cwd: dir}})
	if err != nil {
		t.Fatal(err)
	}
	request := Request{Operation: opsTerminalCommandRun, Input: body}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if result, fault, err := s.respondOpsCommandRun(ctx, request, &opsCommandSession{}); result != nil || err != nil ||
		fault == nil || fault.Code != "TERMINAL_COMMAND_SESSION_REQUIRED" {
		t.Fatalf("unframed command = %+v, %v, %v", result, fault, err)
	}
	reader, peer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer peer.Close()
	output, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	defer writer.Close()
	session := opsCommandSession{input: reader, output: writer}
	value, fault, err := s.respondOpsCommandRun(ctx, request, &session)
	result, ok := value.(opsCommandResult)
	if !ok || fault != nil || err != nil || !validOpsReferenceID(result.RunID) ||
		result.Cwd != dir || result.Stdout != "\x1b[31mred\x1b[0m" || result.Stderr != "err" ||
		result.ExitCode == nil || *result.ExitCode != 7 || result.Signal != nil || result.StartedMs > result.EndedMs {
		t.Fatalf("command result = %+v, %v, %v", value, fault, err)
	}
	if value, fault, err := s.respondOpsCommandRun(ctx, request, &session); value != nil || err != nil ||
		fault == nil || fault.Code != "TERMINAL_COMMAND_SESSION_USED" {
		t.Fatalf("repeat command = %+v, %v, %v", value, fault, err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	next := 0
	text := map[string]string{}
	scanner := bufio.NewScanner(output)
	for scanner.Scan() {
		var frame struct {
			CommandOutput struct {
				Sequence int
				Stream   string
				Text     string
			} `json:"commandOutput"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &frame); err != nil || frame.CommandOutput.Sequence != next {
			t.Fatalf("progress frame %d = %s, %v", next, scanner.Bytes(), err)
		}
		text[frame.CommandOutput.Stream] += frame.CommandOutput.Text
		next++
	}
	if err := scanner.Err(); err != nil || text["stdout"] != "red" || text["stderr"] != "err" {
		t.Fatalf("progress streams = %+v, %v", text, err)
	}
	closed := opsCommandSession{input: reader, output: writer}
	if value, fault, err := s.respondOpsCommandRun(ctx, request, &closed); value != nil || fault != nil || err == nil {
		t.Fatalf("failed progress permitted a final frame: %+v, %v, %v", value, fault, err)
	}
}

// The native local command envelope has no attributed or Remote override.
func TestOpsRunCommandRejectsUntrustedEnvelopeAuthority(t *testing.T) {
	for _, fields := range []string{`"identity":"Fixture",`, `"originator":"anonymous",`, `"remote":true,`} {
		body := []byte(`{"version":1,"operation":"terminal.command.run",` + fields +
			`"input":{"command":"exit 0","target":{"kind":"local","cwd":"/tmp"}}}`)
		_, fault := Decode(body)
		if fault == nil || fault.Code != "API_INPUT_INVALID" {
			t.Fatalf("authority field %s = %v", fields, fault)
		}
	}
}
