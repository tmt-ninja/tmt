package tmux

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// viewPrefix names the sessions that View opens. A view is a second window list
// over the panes of a real session, which the scans report instead. Only when a
// person closed that session, a view counts for it, see viewSessions.
const viewPrefix = flavor.Binary + "-view-"

// viewOfOption is the name of the session that a view was opened on. A view that
// became an ordinary session keeps it, so a restore knows its windows again.
const viewOfOption = flavor.OptionNamespace + "view-of"

func isView(session string) bool { return strings.HasPrefix(session, viewPrefix) }

var errViewSessions = errors.New("tmux changed its sessions during the scan")

// viewSessions says for every view the name under which it counts as a session,
// or nothing when it does not count: a session of its group that is no view, or
// an earlier view, holds the same windows.
func (c Client) viewSessions(ctx context.Context, socket string) (map[string]string, error) {
	text, err := c.run(ctx, socket, workspaceSessionBytes, nil, "list-sessions", "-F", fields("session_name", "session_group", viewOfOption))
	if err != nil {
		return nil, err
	}
	return parseViewSessions(text)
}

func parseViewSessions(text string) (map[string]string, error) {
	taken, held := map[string]bool{}, map[string]bool{}
	var views [][]string
	for line := range strings.Lines(text) {
		row, ok := decodeRow(strings.TrimSuffix(line, "\n"), 3)
		if !ok || row[0] == "" {
			return nil, errViewSessions
		}
		taken[row[0]] = true
		if isView(row[0]) {
			views = append(views, row)
		} else if row[1] != "" {
			held[row[1]] = true
		}
	}
	counts := make(map[string]string, len(views))
	for _, view := range views {
		name, group, of := view[0], view[1], view[2]
		if counts[name] = ""; group != "" && held[group] {
			continue
		}
		held[group] = true
		if of == "" || taken[of] || isView(of) || strings.ContainsFunc(of, unicode.IsControl) {
			of = name
		}
		taken[of] = true
		counts[name] = of
	}
	return counts, nil
}

// sessionsOnly leaves out the rows of every view that counts for nothing, and
// gives the others the name of the session that they stand for. at tells a row's
// session, and its window where the scan knows one.
func sessionsOnly[Row any](ctx context.Context, c Client, socket string, rows []Row, at func(*Row) (session *string, window string)) ([]Row, error) {
	own, viewed := map[string]bool{}, false
	for i := range rows {
		session, window := at(&rows[i])
		if isView(*session) {
			viewed = true
		} else {
			own[window] = true
		}
	}
	if !viewed {
		return rows, nil
	}
	counts, err := c.viewSessions(ctx, socket)
	if err != nil {
		return nil, err
	}
	kept := make([]Row, 0, len(rows))
	for _, row := range rows {
		session, window := at(&row)
		if isView(*session) {
			if window != "" && own[window] {
				continue
			}
			name, known := counts[*session]
			if !known && window != "" {
				// It ended or got its name back between the two reads, and nobody
				// else held this window: never report less than there is.
				return nil, errViewSessions
			}
			if name == "" {
				continue
			}
			*session = name
		}
		kept = append(kept, row)
	}
	return kept, nil
}

// ViewKept is the end of a view whose pane's own session was closed meanwhile.
// The view's session is the last one that holds the windows, so it stays, as the
// ordinary session Session.
type ViewKept struct{ Session string }

func (e *ViewKept) Error() string {
	return "the tmux session " + e.Session + " holds the last windows of the view"
}

// endView ends a view's session, which is gone already where tmux itself ends
// it. The view shares its windows with the sessions of its group. When it is the
// last of them its end would end the members in those windows, so it becomes an
// ordinary session again, and endView says its name. tmux checks and ends it in
// one step.
func (c Client) endView(ctx context.Context, server, name string) (kept string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	target := "=" + name + ":"
	left, err := c.run(ctx, server, 4096, nil, "if-shell", "-F", "-t", target, "#{>:#{session_group_size},1}",
		"kill-session -t '="+name+"'", "display-message -p -t '"+target+"' '#{session_id} #{"+viewOfOption+"}'")
	id, of, _ := strings.Cut(strings.TrimSuffix(left, "\n"), " ")
	if err != nil || !workspaceTopologyID(id, '$') {
		return ""
	}
	if of == "" || isView(of) {
		of = flavor.Binary
	}
	// Off, and not as the server has it: nobody looks at this session now.
	_, _ = c.run(ctx, server, 4096, nil, "set-option", "-t", id, "destroy-unattached", "off", ";",
		"set-option", "-u", "-t", id, "detach-on-destroy", ";", "set-option", "-u", "-t", id, "status")
	for number := 1; number < 100; number++ {
		wanted := of
		if number > 1 {
			wanted += "-" + strconv.Itoa(number)
		}
		// rename-session reads a format.
		if _, err := c.run(ctx, server, 4096, nil, "rename-session", "-t", id, "--", tmuxArg(strings.ReplaceAll(wanted, "#", "##"))); err == nil {
			return wanted
		} else if ctx.Err() != nil {
			break
		}
	}
	return name
}

// endLeftViews ends the views that nobody looks at. Only a view whose process
// was killed leaves its session behind, and not where tmux itself ends it.
func (c Client) endLeftViews(ctx context.Context, server string) {
	text, err := c.run(ctx, server, 1<<20, nil, "list-sessions", "-F", "#{session_attached} #{session_name}")
	if err != nil {
		return
	}
	var left []string
	for line := range strings.Lines(text) {
		if attached, name, _ := strings.Cut(strings.TrimSpace(line), " "); attached == "0" && isView(name) {
			left = append(left, name)
		}
	}
	for _, name := range slices.Compact(left) {
		c.endView(ctx, server, name)
	}
}
