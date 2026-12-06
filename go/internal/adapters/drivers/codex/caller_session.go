package codex

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

// Native drivers/codex/caller_session.rs: Codex's environment, index and
// header formats are implementation evidence only. Unknown versions and
// missing, held or incompatible state refuse.

const callerConfigLimit = 64 * 1024

// CallerSessionMarker reads Codex's CODEX_THREAD_ID: a canonical UUID.
func CallerSessionMarker(lookup func(string) (string, bool)) core.CallerSessionMarker {
	session, present := lookup("CODEX_THREAD_ID")
	var coordinates *core.CallerSession
	if present && core.ValidUUID(session) {
		coordinates = &core.CallerSession{Session: session}
	}
	return core.ClassifyCallerSession(present, coordinates)
}

// VerifyCallerSessionRoot is native caller_session::root: the exact thread is
// a root CLI or exec thread in Codex's index, and its rollout header names
// the same main session. It returns the refusal layer otherwise. readIndex
// is storage.ReadCodexThreadRollout, which storage owns as a SQLite open.
func VerifyCallerSessionRoot(ctx context.Context, session core.CallerSession, env runtime.ProviderEnvironment, deadline time.Time,
	readIndex func(ctx context.Context, database, session string) (string, error),
) error {
	home, ok := callerSQLiteHome(env)
	if !ok {
		return core.CallerSessionConfiguration
	}
	if !time.Now().Before(deadline) {
		return core.CallerSessionHeaderUnavailable
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	rollout, err := readIndex(ctx, filepath.Join(home, "state_5.sqlite"), session.Session)
	if err != nil {
		var refusal core.CallerSessionRefusal
		if errors.As(err, &refusal) {
			return refusal
		}
		return core.CallerSessionIndexUnavailable
	}
	line, ok := runtime.ReadCallerHeader(filepath.Join(callerCodexHome(env), "sessions"), rollout, deadline)
	if !ok {
		return core.CallerSessionHeaderUnavailable
	}
	var header struct {
		Kind    *string `json:"type"`
		Payload *struct {
			ID           *string        `json:"id"`
			SessionID    *string        `json:"session_id"`
			Source       jsontext.Value `json:"source"`
			ParentThread jsontext.Value `json:"parent_thread_id"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &header) != nil || header.Kind == nil || header.Payload == nil ||
		header.Payload.ID == nil || header.Payload.SessionID == nil || len(header.Payload.Source) == 0 ||
		!nullOrString(header.Payload.ParentThread) || *header.Kind != "session_meta" {
		return core.CallerSessionHeaderShape
	}
	var source string
	if *header.Payload.ID != session.Session || *header.Payload.SessionID != session.Session ||
		json.Unmarshal(header.Payload.Source, &source) != nil || source != "cli" && source != "exec" ||
		len(header.Payload.ParentThread) != 0 && string(header.Payload.ParentThread) != "null" {
		return core.CallerSessionNotRoot
	}
	return nil
}

func nullOrString(value jsontext.Value) bool {
	if len(value) == 0 || string(value) == "null" {
		return true
	}
	var text string
	return json.Unmarshal(value, &text) == nil
}

func callerCodexHome(env runtime.ProviderEnvironment) string {
	if home, ok := env.Var("CODEX_HOME"); ok {
		return env.Resolve(home)
	}
	return filepath.Join(env.Home, ".codex")
}

// callerSQLiteHome is native sqlite_home: config.toml's absolute sqlite_home
// precedes CODEX_SQLITE_HOME; profiles or another shape refuse.
func callerSQLiteHome(env runtime.ProviderEnvironment) (string, bool) {
	body, err := readCodexFile(callerCodexHome(env), "config.toml", callerConfigLimit)
	if err != nil {
		return "", false
	}
	if body == nil {
		return callerSQLiteDefault(env), true
	}
	var document map[string]any
	if toml.Unmarshal(body, &document) != nil {
		return "", false
	}
	if _, profiles := document["profiles"]; profiles {
		return "", false
	}
	configured, present := document["sqlite_home"]
	if !present {
		return callerSQLiteDefault(env), true
	}
	path, ok := configured.(string)
	return path, ok && filepath.IsAbs(path)
}

// callerSQLiteDefault trims CODEX_SQLITE_HOME and resolves a relative value
// against the caller's working directory.
func callerSQLiteDefault(env runtime.ProviderEnvironment) string {
	if value, ok := env.Var("CODEX_SQLITE_HOME"); ok {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return env.Resolve(trimmed)
		}
	}
	return callerCodexHome(env)
}
