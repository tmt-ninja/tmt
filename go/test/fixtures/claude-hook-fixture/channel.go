package main

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/tmt-ninja/tmt/go/test/fixtures/internal/hookfixture"
)

func mockCommand(mock string, args []string) *exec.Cmd {
	cmd := exec.Command(os.Getenv("TMT_TEST_CLAUDE_NODE"), append([]string{mock}, args...)...)
	cmd.Env = append(os.Environ(), "TMT_TEST_HOOK_QUEUE_SCHEMA="+hookfixture.QueueVersion())
	return cmd
}

// Keep the real MCP server a direct child of this fixture. The delegated
// model-free JavaScript peer talks through a private Unix socket.
func channelMock(args []string, index int, mock string) (int, error) {
	var config struct {
		MCPServers map[string]struct {
			Command string
			Args    []string
		}
	}
	if index+1 >= len(args) {
		return 1, errors.New("missing fixture MCP configuration")
	}
	if err := json.Unmarshal([]byte(args[index+1]), &config); err != nil {
		return 1, err
	}
	server, ok := config.MCPServers["tmt"]
	if !ok || server.Command == "" {
		return 1, errors.New("missing fixture MCP command")
	}
	log := os.Getenv("MOCK_CHANNEL_LOG")
	if !filepath.IsAbs(log) {
		return 1, errors.New("MCP bridge requires a private log path")
	}
	socket := extension(log, ".mcp.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		return 1, err
	}
	defer listener.Close()
	if err := listener.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return 1, err
	}

	serverInput, forwardInput, err := os.Pipe()
	if err != nil {
		return 1, err
	}
	defer serverInput.Close()
	defer forwardInput.Close()
	forwardOutput, serverOutput, err := os.Pipe()
	if err != nil {
		return 1, err
	}
	defer forwardOutput.Close()
	defer serverOutput.Close()

	channel := exec.Command(server.Command, server.Args...)
	channel.Stdin, channel.Stdout, channel.Stderr = serverInput, serverOutput, os.Stderr
	if err := channel.Start(); err != nil {
		return 1, err
	}
	channelWaited := false
	defer func() {
		if !channelWaited {
			_ = channel.Process.Kill()
			_ = channel.Wait()
		}
	}()
	_ = serverInput.Close()
	_ = serverOutput.Close()

	peer := mockCommand(mock, args)
	peer.Env = append(peer.Env, "TMT_TEST_CLAUDE_MCP_SOCKET="+socket)
	peer.Stdin, peer.Stdout, peer.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := peer.Start(); err != nil {
		return 1, err
	}
	peerDone := make(chan error, 1)
	go func() {
		peerDone <- peer.Wait()
		// Interrupt AcceptUnix if the peer exited before handshake.
		_ = listener.Close()
	}()
	connection, err := listener.AcceptUnix()
	if err != nil {
		_ = peer.Process.Kill()
		<-peerDone
		return 1, errors.New("MCP peer did not connect to its native parent")
	}
	defer connection.Close()
	_ = listener.Close()

	inbound, outbound := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := io.Copy(forwardInput, connection)
		inbound <- errors.Join(err, forwardInput.Close())
	}()
	go func() {
		_, err := io.Copy(connection, forwardOutput)
		_ = connection.CloseWrite()
		outbound <- err
	}()
	peerErr := <-peerDone
	_ = connection.CloseRead()
	if peerErr != nil {
		_ = channel.Process.Kill()
	}
	channelErr := channel.Wait()
	channelWaited = true
	inboundErr, outboundErr := <-inbound, <-outbound
	code, err := childExit(peerErr, peer)
	if err != nil || code != 0 {
		return code, err
	}
	// The peer may close a direction while the other goroutine is shutting
	// it down. The actual stream errors on a live socket remain failures.
	if errors.Is(inboundErr, net.ErrClosed) {
		inboundErr = nil
	}
	if errors.Is(outboundErr, net.ErrClosed) {
		outboundErr = nil
	}
	if err := errors.Join(channelErr, inboundErr, outboundErr); err != nil {
		return 1, err
	}
	return 0, nil
}
