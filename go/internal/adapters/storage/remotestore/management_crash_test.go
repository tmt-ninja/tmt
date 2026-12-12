package remotestore

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// The child exits at the named boundary without unwinding any deferred
// rollback or lease release. Only the parent's fresh opener observes recovery.
func TestManagementProcessDeath(t *testing.T) {
	if phase := os.Getenv("TMT_TEST_MANAGEMENT_PHASE"); phase != "" {
		root := os.Getenv(home.EnvHome)
		if marker, err := os.ReadFile(filepath.Join(root, "crash-fixture")); err != nil || string(marker) != phase {
			t.Fatal("unmarked child root")
		}
		s, err := OpenServing(t.Context(), root)
		if err != nil {
			t.Fatal(err)
		}
		a, _ := fixtureBrowserGrant()
		g, ok, err := s.Grant(t.Context(), a.ClientID)
		if !ok || err != nil {
			t.Fatal(err)
		}
		in := ManagementInput{ID: os.Getenv("TMT_TEST_MANAGEMENT_ID"), Operation: "remote.settings.set", Setting: "open", Value: []byte("false")}
		if strings.HasSuffix(phase, "rename") {
			in.Operation = "remote.devices.rename"
			in.ClientID = g.ClientID
			in.Name = "Changed"
		}
		if strings.HasSuffix(phase, "revoke") {
			in.Operation = "remote.devices.revoke"
			in.ClientID = g.ClientID
		}
		if prev, err := s.adoptManagement(t.Context(), g, in); err != nil || prev != nil {
			t.Fatal(prev, err)
		}
		exit := func(stage string) {
			if strings.Split(phase, "-")[0] == stage {
				os.Exit(42)
			}
		}
		exit("adopted")
		_, err = s.effectObserved(t.Context(), g, in, exit)
		t.Fatal("missed crash point", err)
	}
	for _, phase := range []string{"adopted", "beforeTouch-create", "beforeTouch-truncate", "truncated", "written", "synced", "beforeCommit-rename", "beforeCommit-revoke", "committed-rename", "committed-revoke"} {
		t.Run(phase, func(t *testing.T) {
			f := household(t)
			if _, err := f.Designate(t.Context(), f.a.ClientID, f.a.Origin); err != nil {
				t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
			if phase != "adopted" && phase != "beforeTouch-create" {
				if _, err := SetOpen(f.root, true); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(f.root, "crash-fixture"), []byte(phase), 0600); err != nil {
				t.Fatal(err)
			}
			id := remoteprotocol.NewID()
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestManagementProcessDeath$")
			cmd.Env = append(tmuxtest.GuardEnv(), "TMPDIR="+os.TempDir(), "HOME="+t.TempDir(), home.EnvHome+"="+f.root, "TMT_TEST_MANAGEMENT_PHASE="+phase, "TMT_TEST_MANAGEMENT_ID="+id)
			output, err := clitest.CombinedOutput(cmd)
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 42 {
				t.Fatalf("child %v: %s", err, output)
			}
			f.reopen()
			state := "unknown"
			if strings.HasPrefix(phase, "committed") {
				state = "committed"
			}
			var got string
			var deadline, adopted int64
			if err := f.db.QueryRow("SELECT json_extract(outcome,'$.outcome.state'),deadline_ms,adopted_ms FROM management_receipts WHERE id=?", id).Scan(&got, &deadline, &adopted); err != nil || got != state || deadline-adopted != recoveryHorizon {
				t.Fatal(got, err)
			}
			g, ok, err := f.Grant(t.Context(), f.a.ClientID)
			if err != nil || !ok || g.Disabled != (phase == "committed-revoke") || (g.Name == "Changed") != (phase == "committed-rename") {
				t.Fatal(g, err)
			}
			data, err := os.ReadFile(filepath.Join(f.root, "remote", settingsLeaf))
			switch phase {
			case "adopted", "beforeTouch-create":
				if !os.IsNotExist(err) {
					t.Fatal("created settings before touch")
				}
			case "truncated":
				if err != nil || len(data) != 0 {
					t.Fatal(string(data), err)
				}
			case "synced", "written":
				if err != nil || string(data) != `{"open":false}` {
					t.Fatal(string(data), err)
				}
			default:
				if err != nil || string(data) != `{"open":true}` {
					t.Fatal(string(data), err)
				}
			}
		})
	}
}
