//go:build darwin || linux

package pty

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

func TestServeMemberRollsBackFailedReadiness(t *testing.T) {
	root := shortMemberRoot(t)
	dir := filepath.Join(root.Dir, "pty")
	const member = "serve"
	outputFailed := errors.New("fixture readiness pipe closed")
	err := ServeMember(t.Context(), root, member, ptyprotocol.Size{Cols: 80, Rows: 24}, ports.ProcessSpec{
		Path: "/bin/sh", Args: []string{"-c", "read line"},
	}, func(pid uint32) error {
		if pid == 0 || !privateTerminalPath(filepath.Join(dir, member+".sock"), os.ModeSocket) ||
			!privateTerminalPath(filepath.Join(dir, member+".lock"), 0) {
			t.Error("readiness without an owned child and its socket")
		}
		return outputFailed
	})
	if !errors.Is(err, outputFailed) {
		t.Fatalf("failed readiness returned %v", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("failed readiness left state %v, %v", entries, err)
	}
}
