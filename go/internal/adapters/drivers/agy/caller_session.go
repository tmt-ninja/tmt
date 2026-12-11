package agy

import (
	"context"
	"os"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

// CallerSessionMarker is native drivers/agy.rs caller_session:
// ANTIGRAVITY_CONVERSATION_ID, a canonical UUID.
func CallerSessionMarker(lookup func(string) (string, bool)) core.CallerSessionMarker {
	session, present := lookup("ANTIGRAVITY_CONVERSATION_ID")
	var coordinates *core.CallerSession
	if present && core.ValidUUID(session) {
		coordinates = &core.CallerSession{Session: session}
	}
	return core.ClassifyCallerSession(present, coordinates)
}

// VerifyCallerSessionRoot is native verify_root: a recorded child
// conversation is not root; a missing or unreadable summary database proves
// nothing and passes, but a summary path that is not a regular file refuses.
// isChild is storage.AgyConversationIsChild.
func VerifyCallerSessionRoot(ctx context.Context, session core.CallerSession, env runtime.ProviderEnvironment,
	isChild func(ctx context.Context, database, conversation string) bool,
) error {
	appData := filepath.Join(env.Home, ".gemini", "antigravity-cli")
	if configured, ok := env.Var("ANTIGRAVITY_APP_DATA_DIR"); ok {
		appData = env.Resolve(configured)
	}
	database := filepath.Join(appData, "conversation_summaries.db")
	info, err := os.Lstat(database)
	if err != nil {
		return nil
	}
	if !info.Mode().IsRegular() {
		return core.CallerSessionIndexUnavailable
	}
	if isChild(ctx, database, session.Session) {
		return core.CallerSessionNotRoot
	}
	return nil
}
