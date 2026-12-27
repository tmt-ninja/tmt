package tmux

import (
	"context"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	workspaceSessionSeparator = "__TMT_FIELD_4f1c__"
	workspaceSessionFormat    = "#{m/r:[[:cntrl:]],#{session_name}}" + workspaceSessionSeparator + "#{session_name}"
	workspaceSessionLimit     = 1024
	workspaceSessionBytes     = 1024 * 1024
)

var errWorkspaceSessionNames = errors.New("tmux workspace session evidence is invalid")

// WorkspaceSessionNames lists names on one exact socket without starting a server.
// An unavailable server is reported as an error, distinct from an empty list.
func (c Client) WorkspaceSessionNames(ctx context.Context, socket string) ([]string, error) {
	return c.sessionNames(ctx, socket, workspaceSessionLimit)
}

func (c Client) sessionNames(ctx context.Context, socket string, limit int) ([]string, error) {
	output, err := c.run(ctx, socket, workspaceSessionBytes, nil, "list-sessions", "-F", workspaceSessionFormat)
	if err != nil {
		return nil, err
	}
	names, err := parseSessionNames(output, limit)
	if err != nil {
		return nil, err
	}
	return sessionsOnly(ctx, c, socket, names, func(name *string) (*string, string) { return name, "" })
}

func parseWorkspaceSessionNames(output string) ([]string, error) {
	return parseSessionNames(output, workspaceSessionLimit)
}

func parseSessionNames(output string, limit int) ([]string, error) {
	names := []string{}
	if output == "" {
		return names, nil
	}
	for row := range strings.SplitSeq(strings.TrimSuffix(output, "\n"), "\n") {
		controls, name, found := strings.Cut(row, workspaceSessionSeparator)
		if !found || controls != "0" || name == "" || len(names) >= limit ||
			!utf8.ValidString(name) || strings.ContainsRune(name, utf8.RuneError) ||
			strings.ContainsFunc(name, unicode.IsControl) {
			return nil, errWorkspaceSessionNames
		}
		names = append(names, name)
	}
	return names, nil
}

// HostSessions accepts the entire bounded reply so a long list can be
// truncated after private view sessions have been filtered out.
func (c Client) HostSessions(ctx context.Context, socket string) ([]string, bool, error) {
	names, err := c.sessionNames(ctx, socket, workspaceSessionBytes)
	var exit *commandExit
	if errors.As(err, &exit) && exit.status > 0 && ctx.Err() == nil && socketServerGone(ctx, socket) {
		return nil, false, nil
	}
	return names, err == nil, err
}
