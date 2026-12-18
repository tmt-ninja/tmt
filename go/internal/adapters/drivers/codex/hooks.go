//go:build darwin || linux

package codex

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/output"
)

type hookDocument map[string]json.RawMessage

func decodeHookDocument(data []byte) (hookDocument, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	if open, err := decoder.Token(); err != nil || open != json.Delim('{') {
		return nil, ErrHookSources
	}
	doc := make(hookDocument)
	for decoder.More() {
		key, err := decoder.Token()
		name, ok := key.(string)
		var value json.RawMessage
		if _, duplicate := doc[name]; err != nil || !ok || duplicate || decoder.Decode(&value) != nil {
			return nil, ErrHookSources
		}
		doc[name] = value
	}
	if close, err := decoder.Token(); err != nil || close != json.Delim('}') {
		return nil, ErrHookSources
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, ErrHookSources
	}
	return doc, nil
}

// The two reasons native's Codex launch takes from setup, word for word:
// drivers/codex/digest.rs compose (:52, :56) passes setup::owned_event's
// PlanError through with its own Display (setup/mod.rs :112-121). Every
// other refusal there is ErrHookSources, native's unavailable() (:17-19).
var (
	errInvalidHookSettings = errors.New("Provider settings must be valid JSON with unambiguous hook objects and arrays.")
	errEditedHook          = errors.New("A TMT hook was edited or duplicated; preserve it and resolve the conflict before setup.")
)

// ownedHookCount is native setup/document.rs owned_event (:132-154) on one
// hook source: what cannot be read is invalid settings, a hook that is not
// the shipped shape or appears twice is an edited hook.
func ownedHookCount(doc hookDocument, event string) (int, error) {
	raw, present := doc["hooks"]
	if !present {
		return 0, nil
	}
	events, err := decodeHookDocument(raw)
	if err != nil {
		return 0, errInvalidHookSettings
	}
	raw, present = events[event]
	if !present {
		return 0, nil
	}
	var groups []json.RawMessage
	if json.Unmarshal(raw, &groups) != nil || groups == nil {
		return 0, errInvalidHookSettings
	}
	count := 0
	for _, group := range groups {
		entry, err := decodeHookDocument(group)
		if err != nil {
			return 0, errInvalidHookSettings
		}
		var handlers []json.RawMessage
		if json.Unmarshal(entry["hooks"], &handlers) != nil || handlers == nil {
			return 0, errInvalidHookSettings
		}
		// Native owned (:171-190) reads every handler of the entry before
		// it judges a candidate, so what cannot be read comes first.
		type candidate struct {
			fields  hookDocument
			command string
		}
		var candidates []candidate
		for _, handler := range handlers {
			fields, err := decodeHookDocument(handler)
			if err != nil {
				return 0, errInvalidHookSettings
			}
			if _, present := fields["command"]; !present {
				continue
			}
			var command string
			if bytes.Equal(fields["command"], []byte("null")) || json.Unmarshal(fields["command"], &command) != nil {
				return 0, errInvalidHookSettings
			}
			if strings.Contains(command, "__hook codex") {
				candidates = append(candidates, candidate{fields, command})
			}
		}
		for _, found := range candidates {
			fields, command := found.fields, found.command
			quoted, suffix := strings.CutSuffix(command, " __hook codex")
			inner, prefix := strings.CutPrefix(quoted, "'")
			inner, trailing := strings.CutSuffix(inner, "'")
			launcher := strings.ReplaceAll(inner, "'\\''", "'")
			var kind string
			var timeout int
			if !suffix || !prefix || !trailing || !filepath.IsAbs(launcher) || quoteLauncher(launcher) != quoted ||
				len(entry) != 1 || len(handlers) != 1 || len(fields) != 3 ||
				json.Unmarshal(fields["type"], &kind) != nil || kind != "command" ||
				json.Unmarshal(fields["timeout"], &timeout) != nil || timeout != 3 {
				return 0, errEditedHook
			}
			count++
		}
	}
	if count > 1 {
		return 0, errEditedHook
	}
	return count, nil
}

func quoteLauncher(path string) string {
	return "'" + strings.ReplaceAll(path, "'", "'\\''") + "'"
}

// orderedTable is an inline table written in its insertion order. Native
// builds hook settings with serde_json's preserve_order, so a table keeps the
// order its keys were added in (hook_protocol::flat_command_entry: type,
// command, timeout; drivers/codex/digest.rs compose: events as appended).
type orderedTable []tableEntry

type tableEntry struct {
	key   string
	value any
}

func (t orderedTable) MarshalJSON() ([]byte, error) {
	var out bytes.Buffer
	out.WriteByte('{')
	for i, entry := range t {
		if i > 0 {
			out.WriteByte(',')
		}
		key, err := output.Marshal(entry.key)
		if err != nil {
			return nil, err
		}
		value, err := output.Marshal(entry.value)
		if err != nil {
			return nil, err
		}
		out.Write(key)
		out.WriteByte(':')
		out.Write(value)
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}

func observerHook(command string) map[string]any {
	return map[string]any{"hooks": []any{orderedTable{{"type", "command"}, {"command", command}, {"timeout", int64(3)}}}}
}

// lookup returns a key's value.
func (t orderedTable) lookup(key string) (any, bool) {
	for _, entry := range t {
		if entry.key == key {
			return entry.value, true
		}
	}
	return nil, false
}

// set replaces a key's value in place, or appends the key (serde_json
// preserve_order insertion).
func (t *orderedTable) set(key string, value any) {
	for i := range *t {
		if (*t)[i].key == key {
			(*t)[i].value = value
			return
		}
	}
	*t = append(*t, tableEntry{key, value})
}

func composeHooks(hooks orderedTable, sources []hookDocument, launcher string, includeDigest, includeRules bool) (string, error) {
	serialized, err := output.Marshal(hooks)
	if err != nil {
		return "", ErrHookSources
	}
	sources = append(slices.Clone(sources), hookDocument{"hooks": serialized})
	hooks = slices.Clone(hooks)
	// The caller's events keep their source order; native appends an event the
	// caller did not configure after them, in the order Core adds it.
	appendHook := func(event string, group map[string]any) error {
		var groups []any
		if previous, present := hooks.lookup(event); present {
			var ok bool
			groups, ok = previous.([]any)
			if !ok {
				return ErrHookSources
			}
		}
		hooks.set(event, append(slices.Clone(groups), group))
		return nil
	}
	quoted := quoteLauncher(launcher)
	for _, event := range []string{"SessionStart", "SessionEnd", "UserPromptSubmit", "Stop", "Interrupt"} {
		count := 0
		for _, doc := range sources {
			owned, err := ownedHookCount(doc, event)
			if err != nil {
				return "", err
			}
			count += owned
		}
		if count > 1 {
			return "", ErrHookSources
		}
		if count == 0 {
			command := quoted + " __hook codex"
			if event == "Stop" {
				command += " --activity-only"
			}
			if err := appendHook(event, observerHook(command)); err != nil {
				return "", err
			}
		}
	}
	if includeDigest {
		if err := appendHook("Stop", observerHook(quoted+" __digest-hook codex --discover-launch")); err != nil {
			return "", err
		}
	}
	if includeRules {
		group := observerHook(quoted + " __rule-hook codex")
		group["matcher"] = "Bash"
		if err := appendHook("PreToolUse", group); err != nil {
			return "", err
		}
	}
	var result strings.Builder
	if err := writeInlineTOML(&result, hooks); err != nil || result.Len() > settingsLimit {
		return "", ErrHookSources
	}
	return result.String(), nil
}

func writeInlineTOML(out *strings.Builder, value any) error {
	switch v := value.(type) {
	case string:
		// JSON basic string escaping is TOML-compatible after handling DEL.
		var escaped strings.Builder
		for _, ch := range v {
			switch {
			case ch == '"' || ch == '\\':
				escaped.WriteByte('\\')
				escaped.WriteRune(ch)
			case ch < 32 || ch == 127:
				escaped.WriteString(`\u00`)
				escaped.WriteByte("0123456789abcdef"[ch>>4])
				escaped.WriteByte("0123456789abcdef"[ch&15])
			default:
				escaped.WriteRune(ch)
			}
		}
		out.WriteByte('"')
		out.WriteString(escaped.String())
		out.WriteByte('"')
	case bool:
		out.WriteString(strconv.FormatBool(v))
	case int64:
		out.WriteString(strconv.FormatInt(v, 10))
	case float64:
		if !finite(v) {
			return ErrHookSources
		}
		number := strconv.FormatFloat(v, 'g', -1, 64)
		if !strings.ContainsAny(number, ".eE") {
			number += ".0"
		}
		out.WriteString(number)
	case []any:
		out.WriteByte('[')
		for i, element := range v {
			if i > 0 {
				out.WriteByte(',')
			}
			if err := writeInlineTOML(out, element); err != nil {
				return err
			}
		}
		out.WriteByte(']')
	case orderedTable:
		out.WriteByte('{')
		for i, entry := range v {
			if i > 0 {
				out.WriteByte(',')
			}
			if err := writeInlineTOML(out, entry.key); err != nil {
				return err
			}
			out.WriteByte('=')
			if err := writeInlineTOML(out, entry.value); err != nil {
				return err
			}
		}
		out.WriteByte('}')
	case map[string]any:
		out.WriteByte('{')
		for i, key := range slices.Sorted(maps.Keys(v)) {
			if i > 0 {
				out.WriteByte(',')
			}
			if err := writeInlineTOML(out, key); err != nil {
				return err
			}
			out.WriteByte('=')
			if err := writeInlineTOML(out, v[key]); err != nil {
				return err
			}
		}
		out.WriteByte('}')
	default:
		return ErrHookSources
	}
	return nil
}
