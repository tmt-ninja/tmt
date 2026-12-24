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
	output, err := c.run(ctx, socket, workspaceSessionBytes, nil, "list-sessions", "-F", workspaceSessionFormat)
	if err != nil {
		return nil, err
	}
	return parseWorkspaceSessionNames(output)
}

func parseWorkspaceSessionNames(output string) ([]string, error) {
	names := []string{}
	if output == "" {
		return names, nil
	}
	for row := range strings.SplitSeq(strings.TrimSuffix(output, "\n"), "\n") {
		controls, name, found := strings.Cut(row, workspaceSessionSeparator)
		if !found || controls != "0" || name == "" || len(names) >= workspaceSessionLimit ||
			!utf8.ValidString(name) || strings.ContainsRune(name, utf8.RuneError) ||
			strings.ContainsFunc(name, unicode.IsControl) {
			return nil, errWorkspaceSessionNames
		}
		if !isView(name) {
			names = append(names, name)
		}
	}
	return names, nil
}
