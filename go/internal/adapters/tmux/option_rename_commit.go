//go:build (darwin || linux) && nativecompat && !trial

package tmux

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
)

const retiredBorderPrefix = "#{?" + retiredBadgeOption + ", [#{" + retiredBadgeOption + "}],}"

// CommitOptionRename converts only the exact options captured by the proof.
// The caller must recheck the stored binding and reservations before and after.
func (c Client) CommitOptionRename(ctx context.Context, proof *OptionRename) (bool, error) {
	if proof == nil || proof.raw == "" || !proof.serverProcess.Valid() || !proof.paneProcess.Valid() {
		return false, errors.New("missing retired option rename proof")
	}
	ctx, cancel := context.WithTimeout(ctx, optionRenamePaneBudget)
	defer cancel()

	starts, err := (runtime.Observer{Process: c.Process}).ObserveStarts(ctx, []int{proof.serverProcess.PID, proof.paneProcess.PID})
	if err != nil {
		return false, err
	}
	if !starts[proof.serverProcess.PID].Same(proof.serverProcess) || !starts[proof.paneProcess.PID].Same(proof.paneProcess) {
		return false, nil
	}

	emptyOrEqual := func(key, value string) string {
		return "#{||:" + formatEqual(key, "") + "," + formatEqual(key, value) + "}"
	}
	conditions := []string{
		formatEqual("pane_pid", strconv.Itoa(proof.paneProcess.PID)),
		formatEqual("pid", strconv.Itoa(proof.serverProcess.PID)),
		formatEqual("start_time", proof.server.StartTime),
		formatEqual(retiredOptionNamespace+"server-id", proof.server.ID),
		formatEqual(retiredAgentOption, proof.raw),
		emptyOrEqual(ServerIDOption, proof.server.ID),
		emptyOrEqual(AgentOption, proof.raw),
	}
	setPane := "set-option -p -t " + proof.pane.PaneID + " "
	unsetPane := "set-option -pu -t " + proof.pane.PaneID + " "
	commands := []string{
		"set-option -s " + ServerIDOption + " " + tmuxCommandWord([]byte(proof.server.ID)),
		setPane + AgentOption + " " + tmuxCommandWord([]byte(proof.raw)),
	}
	if proof.badge != nil {
		badge := *proof.badge
		conditions = append(conditions, formatEqual(retiredBadgeOption, badge), emptyOrEqual(BadgeOption, badge))
		commands = append(commands, setPane+BadgeOption+" "+tmuxCommandWord([]byte(badge)), unsetPane+retiredBadgeOption)
	}
	if proof.border != nil {
		border := *proof.border
		local, err := c.readRetiredPaneOption(ctx, proof.pane, badgeBorder)
		if err != nil {
			return false, err
		}
		suffix, owned := strings.CutPrefix(border, retiredBorderPrefix)
		if !owned || local == nil || *local != border {
			return false, nil
		}
		next := badgeBorderPart + suffix
		conditions = append(conditions, formatEqual(retiredBorderOption, border),
			formatEqual(badgeBorder, border), emptyOrEqual(badgeBorderOwner, next))
		value := tmuxCommandWord([]byte(next))
		commands = append(commands, setPane+badgeBorder+" "+value, setPane+badgeBorderOwner+" "+value, unsetPane+retiredBorderOption)
	}
	commands = append(commands, unsetPane+retiredAgentOption)
	if _, err := c.run(ctx, proof.pane.Server, evidenceMaxBytes, nil, "if-shell", "-F", "-t", proof.pane.PaneID,
		andFormats(conditions[0], conditions[1:]...), strings.Join(commands, " ; ")); err != nil {
		return false, err
	}
	// A false if-shell can exit successfully without publishing the marker.
	current, err := c.readRetiredPaneOption(ctx, proof.pane, AgentOption)
	if err != nil || current == nil || *current != proof.raw {
		return false, err
	}
	retired, err := c.readRetiredPaneOption(ctx, proof.pane, retiredAgentOption)
	return err == nil && retired == nil, err
}
