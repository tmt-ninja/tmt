package storage

import (
	"context"
	"database/sql"
	"net/url"
)

// AgyConversationIsChild is native drivers/agy.rs caller_session::verify_root's
// read: whether Antigravity's conversation summaries record the exact
// conversation with a parent or a nesting depth. A database it cannot open or
// query proves nothing either way, so it reports false, as native does.
func AgyConversationIsChild(ctx context.Context, database, conversation string) bool {
	params := url.Values{"mode": {"ro"}, "_pragma": {"busy_timeout(100)"}}
	dsn := url.URL{Scheme: "file", Path: database, RawQuery: params.Encode()}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return false
	}
	defer db.Close()
	var parent string
	var depth int64
	err = db.QueryRowContext(ctx, `SELECT COALESCE(parent_conversation_id, ''), COALESCE(nesting_depth, 0)
		FROM conversation_summaries WHERE conversation_id = ?1 LIMIT 1`, conversation).Scan(&parent, &depth)
	return err == nil && (parent != "" || depth > 0)
}
