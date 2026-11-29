//go:build darwin || linux

package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestClaudeChannelPreflightPreservesCommandAndKeepsUntestedAdvisory(t *testing.T) {
	root := shortClaudeChannelRoot(t)
	bin := t.TempDir()
	for _, tc := range []struct {
		name, version, note, code string
	}{
		{name: "tested", version: "2.1.285 (Claude Code)"},
		{name: "untested", version: "2.1.286 (Claude Code)", note: "has not been tested with message channels"},
		{name: "unsupported", version: "2.1.284 (Claude Code)", code: "CHANNEL_PROVIDER_UNSUPPORTED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			executable := filepath.Join(bin, tc.name)
			source := "#!/bin/sh\n[ \"$#\" = 1 ] && [ \"$1\" = --version ] || exit 42\nprintf '%s\\n' '" + tc.version + "'\n"
			if err := os.WriteFile(executable+".tmp", []byte(source), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(executable+".tmp", executable); err != nil {
				t.Fatal(err)
			}
			command := ports.ProcessSpec{
				Path: executable, Dir: bin, Args: []string{"--model", "sonnet"}, Env: []string{"FIXTURE=1"},
			}
			got, note, failure := preflightClaudeLaunch(t.Context(), root, command)
			if tc.code != "" {
				if failure == nil || failure.Code != tc.code || got.Path != "" || note != "" {
					t.Fatalf("unsupported preflight = %+v, %q, %+v", got, note, failure)
				}
				return
			}
			if failure != nil || !reflect.DeepEqual(got, command) ||
				tc.note == "" && note != "" || tc.note != "" && !strings.Contains(note, tc.note) {
				t.Fatalf("Claude preflight = %+v, %q, %+v", got, note, failure)
			}
		})
	}
	if _, err := os.Lstat(channel.ClaudeDirectory(root)); !os.IsNotExist(err) {
		t.Fatalf("preflight created enrollment state: %v", err)
	}
}

func TestClaudeChannelEnrollmentAndServerRefuseUnscopedRequests(t *testing.T) {
	root := shortClaudeChannelRoot(t)
	ctx := t.Context()
	id := core.IdentityID("60000000-0000-4000-8000-000000000001")
	bindingID := core.BindingID("60000000-0000-4000-8000-000000000002")
	entry := bindingEntry{identity: &core.Identity{ID: id}, binding: &core.Binding{ID: bindingID, IdentityID: id}}
	moved := *entry.binding
	moved.PaneID = "%90"
	for _, intent := range []*hookLaunchIntent{
		nil,
		{Driver: core.DriverCodex, Expected: *entry.binding},
		{Driver: core.DriverClaude, Expected: core.Binding{IdentityID: id}},
		{Driver: core.DriverClaude, Expected: moved},
	} {
		if lease, err := enrollClaudeLaunch(ctx, nil, root, entry, core.EndpointProbe{}, intent, ports.ProcessSpec{}); lease != nil || !errors.Is(err, channel.ErrEnrollment) {
			t.Fatalf("unscoped enrollment = %v, %v", lease, err)
		}
	}
	input, err := os.CreateTemp(root.Dir, "channel-input")
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	out, err := os.CreateTemp(root.Dir, "channel-output")
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	app := application{stdin: input}
	args := []string{"claude", string(bindingID), "60000000-0000-4000-8000-000000000003", filepath.Join(root.Dir, "wrong")}
	if status := app.serveClaudeChannel(ctx, root, args, out); status != 1 {
		t.Fatalf("wrong scope = exit %d", status)
	}
	if status := app.serveClaudeChannel(ctx, root, args, &bytes.Buffer{}); status != 1 {
		t.Fatalf("non-descriptor stdout = exit %d", status)
	}
	if info, err := out.Stat(); err != nil || info.Size() != 0 {
		t.Fatalf("refused server wrote protocol output: %v, %v", info, err)
	}
	if _, err := os.Lstat(channel.ClaudeDirectory(root)); !os.IsNotExist(err) {
		t.Fatalf("refused request created enrollment state: %v", err)
	}
}

func shortClaudeChannelRoot(t *testing.T) home.Root {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "tmt-go-claude-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return home.Root{Dir: dir}
}
