//go:build darwin || linux

package channel

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// Native makes the channels directory with the caller's umask, 0755 by
// default, and its readers ask nothing of that mode: inspect opens the record
// by path (claude/channel/recovery.rs :23-30, read :95-112) and the pane scan
// lists the directory (claude/channel.rs pane_enrolled :734-760). Go's Claude
// reader refused the directory first, so on an installation native made the
// inspection named a Claude record that did not exist as invalid, with the
// advice to remove it, and never asked Codex; and the pane evidence was
// unverifiable, which refuses every paste to the pane; and the driver of a
// Codex enrollment was never selected, which denies Digest delivery to it
// (native enrolled :299-301 is the same read by path). In the
// native-compatible build the three readers accept that parent; a parent
// another user can write, or one that is a link, is still refused, and so is
// the native parent in the default build.
func TestChannelReadersAcceptTheNativeChannelsParent(t *testing.T) {
	for _, row := range []struct {
		name   string
		mode   fs.FileMode
		link   bool
		native bool
	}{
		{"private", 0700, false, false},
		{"native default umask", 0755, false, true},
		{"native umask 027", 0750, false, true},
		{"group writable", 0775, false, false},
		{"other writable", 0757, false, false},
		{"linked", 0755, true, false},
	} {
		for _, claude := range []bool{false, true} {
			name := row.name + ", no Claude record"
			if claude {
				name = row.name + ", a Claude record"
			}
			t.Run(name, func(t *testing.T) {
				in := fixtureEnrollment(t)
				in.Binding.Server.ID = "40000000-0000-4000-8000-000000000001"
				if claude {
					fixtureChannelRecord(t, in)
				}
				dir, err := openCodexDir(in.Root, true)
				if err != nil {
					t.Fatal(err)
				}
				err = dir.writeCodex(newCodexRecord(in.Identity, in.Binding, in.LaunchOwner))
				dir.close()
				if err != nil {
					t.Fatal(err)
				}
				parent := filepath.Join(in.Root.Dir, channelDirectory)
				if err := os.Chmod(parent, row.mode); err != nil {
					t.Fatal(err)
				}
				if row.link {
					target := filepath.Join(in.Root.Dir, "channel-target")
					if err := os.Rename(parent, target); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(target, parent); err != nil {
						t.Fatal(err)
					}
				}
				accepted := row.mode == 0700 && !row.link || row.native && flavor.NativeCompatible
				runner := reusedProcess()

				reports, err := InspectEnrollments(t.Context(), runner, in.Root, testBinding)
				var drivers []string
				for _, report := range reports {
					drivers = append(drivers, report.Driver)
				}
				want := []string{"codex"}
				if claude {
					want = []string{"claude", "codex"}
				}
				var evidence *EvidenceError
				if accepted {
					if err != nil || !slices.Equal(drivers, want) {
						t.Errorf("inspect = %v, %v, want the reports of %v", drivers, err, want)
					}
				} else if !errors.As(err, &evidence) || len(reports) != 0 {
					t.Errorf("inspect = %v, %v, want a refusal", drivers, err)
				}

				// The driver Digest delivers through: with the Codex record
				// alone it is Codex; with a Claude record beside it the two
				// are read and refused as a mismatch, never as unreadable.
				driver, err := EnrolledDriver(in.Root, in.Binding.ID)
				switch {
				case accepted && !claude:
					if err != nil || driver != core.DriverCodex {
						t.Errorf("enrolled driver = %q, %v, want Codex selected", driver, err)
					}
				case accepted:
					if !errors.As(err, &evidence) || evidence.Fault != ChannelMismatch {
						t.Errorf("enrolled driver = %q, %v, want both records read and a mismatch", driver, err)
					}
				default:
					if !errors.As(err, &evidence) || evidence.Fault != ChannelInvalidRecord || driver != "" {
						t.Errorf("enrolled driver = %q, %v, want a refusal", driver, err)
					}
				}

				// A pane on another server: no record is about it, so the
				// answer is whether the directory could be read at all.
				other := PaneAddress{Server: in.Binding.Server, PaneID: in.Binding.PaneID, PanePID: in.Binding.PanePID}
				other.Server.StartTime += "1"
				got, err := ClaudePaneEvidence(t.Context(), runner, in.Root, other, "")
				if accepted {
					if err != nil || got.Enrolled {
						t.Errorf("Claude pane evidence = %+v, %v, want the directory read and no enrollment", got, err)
					}
				} else if !errors.As(err, &evidence) || evidence.Fault != ChannelUnverifiable {
					t.Errorf("Claude pane evidence = %+v, %v, want unverifiable", got, err)
				}
				both, err := CheckPaneEvidence(t.Context(), runner, in.Root, other, "")
				if accepted {
					if err != nil || both.Enrolled {
						t.Errorf("pane evidence = %+v, %v, want both providers read and no enrollment", both, err)
					}
				} else if !errors.As(err, &evidence) || evidence.Fault != ChannelUnverifiable {
					t.Errorf("pane evidence = %+v, %v, want unverifiable", both, err)
				}
			})
		}
	}
}
