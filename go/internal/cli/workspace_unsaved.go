package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// unsavedMembers names, on all hosts together, the members in a pane that no
// restore would bring back. A report without any stays as it was.
type unsavedMembers struct {
	Unsaved []workspace.UnsavedMember `json:"unsaved,omitempty"`
	// Unchecked says why the members could not be compared.
	Unchecked string `json:"unsavedUnknown,omitempty"`
}

func readUnsaved(ctx context.Context, root home.Root) unsavedMembers {
	members, err := workspace.Unsaved(ctx, root)
	if err != nil {
		return unsavedMembers{Unchecked: err.Error()}
	}
	return unsavedMembers{Unsaved: members}
}

func (u unsavedMembers) text() string {
	if u.Unchecked != "" {
		return fmt.Sprintf("Could not check whether every member is saved: %s. Run the command again.\n", clistyle.Escape(u.Unchecked))
	}
	if len(u.Unsaved) == 0 {
		return ""
	}
	var lines strings.Builder
	lines.WriteString("Members in a pane that a restore does not bring back:\n")
	for _, member := range u.Unsaved {
		reason := map[string]string{
			"host_not_saved":      "TMT does not save members of this host",
			"no_snapshot":         "this host has no snapshot",
			"snapshot_unreadable": "the snapshot of this host cannot be read",
		}[member.Reason]
		if reason == "" {
			reason = "it is not in the snapshot"
		}
		next := "it has no session to resume"
		if member.Resumable {
			next = fmt.Sprintf("after a restore, run %s resume %s", flavor.Binary, core.CommandWord(member.Name))
		}
		fmt.Fprintf(&lines, "  %s (%s): %s; %s\n", clistyle.Escape(member.Name), clistyle.Escape(member.Host), reason, next)
	}
	return lines.String()
}
