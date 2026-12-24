//go:build darwin || linux

package runtime

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// SessionFolder is what the provider's own files say about one folder: Present
// when a start there finds the conversation, Missing when it would not. Only
// Claude keeps a conversation with the folder it began in; for the others, and
// when it cannot be told, it is Unknown. It reads names, never a conversation.
func SessionFolder(ctx context.Context, driver core.DriverName, session, folder string, lookup func(string) (string, bool)) SessionPresence {
	if driver != core.DriverClaude || lookup == nil || !filepath.IsAbs(folder) || !validPresenceUUID(session) {
		return SessionUnknown
	}
	root := providerPresenceRoot(lookup, "CLAUDE_CONFIG_DIR", ".claude")
	if root == "" {
		return SessionUnknown
	}
	// Claude names the project by the real path of the folder.
	real, err := filepath.EvalSymlinks(folder)
	if err != nil {
		real = filepath.Clean(folder)
	}
	project := claudeProject(real)
	if len(project) > maxClaudeProject {
		return SessionUnknown
	}
	ctx, cancel := context.WithTimeout(ctx, sessionPresenceBudget)
	defer cancel()
	return probeExactSession(ctx, filepath.Join(root, "projects"), []string{project}, session+".jsonl")
}

// maxClaudeProject: Claude shortens a longer name in a way that TMT does not know.
const maxClaudeProject = 200

func claudeProject(folder string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, folder)
}
