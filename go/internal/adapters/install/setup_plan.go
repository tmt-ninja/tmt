package install

import (
	"bytes"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"io"
	"path/filepath"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

var setupSettingsTooLarge = errors.New("Provider settings exceed the 1 MiB setup limit.")
var invalidSetupLauncher = errors.New("Setup needs an absolute stable TMT launcher path without control characters.")

type setupSpan struct{ start, end int }

type setupObjectLayout struct {
	fields map[string]setupSpan
	close  int
}

func setupObjectSpans(body []byte) (setupObjectLayout, error) {
	layout := setupObjectLayout{fields: make(map[string]setupSpan)}
	d := jsontext.NewDecoder(bytes.NewReader(body), jsontext.AllowDuplicateNames(true))
	start, err := d.ReadToken()
	if err != nil || start.Kind() != '{' {
		return layout, invalidSetupSettings
	}
	for d.PeekKind() != '}' {
		key, err := d.ReadToken()
		if err != nil || key.Kind() != '"' {
			return layout, invalidSetupSettings
		}
		name := key.String()
		if _, repeated := layout.fields[name]; repeated {
			return layout, invalidSetupSettings
		}
		value, err := d.ReadValue()
		if err != nil {
			return layout, invalidSetupSettings
		}
		end := int(d.InputOffset())
		layout.fields[name] = setupSpan{start: end - len(value), end: end}
	}
	if _, err := d.ReadToken(); err != nil {
		return layout, invalidSetupSettings
	}
	layout.close = int(d.InputOffset()) - 1
	if _, err := d.ReadToken(); !errors.Is(err, io.EOF) {
		return layout, invalidSetupSettings
	}
	return layout, nil
}

func setSetupField(body []byte, key string, value []byte) ([]byte, error) {
	layout, err := setupObjectSpans(body)
	if err != nil {
		return nil, err
	}
	if span, ok := layout.fields[key]; ok {
		return bytes.Join([][]byte{body[:span.start], value, body[span.end:]}, nil), nil
	}
	name, err := json.Marshal(key)
	if err != nil {
		return nil, err
	}
	comma := []byte{}
	if len(layout.fields) != 0 {
		comma = []byte(",")
	}
	return bytes.Join([][]byte{body[:layout.close], comma, []byte("\n  "), name, []byte(": "), value,
		[]byte("\n"), body[layout.close:]}, nil), nil
}

func unsetSetupInserted(body []byte, key string) []byte {
	layout, err := setupObjectSpans(body)
	if err != nil {
		return body
	}
	span, ok := layout.fields[key]
	if !ok || !bytes.Equal(body[span.end:layout.close], []byte("\n")) {
		return body
	}
	name, err := json.Marshal(key)
	if err != nil {
		return body
	}
	prefix := bytes.Join([][]byte{[]byte("\n  "), name, []byte(": ")}, nil)
	if !bytes.HasSuffix(body[:span.start], prefix) {
		return body
	}
	start := span.start - len(prefix)
	if start > 0 && body[start-1] == ',' {
		start--
	} else if len(layout.fields) != 1 {
		return body
	}
	return bytes.Join([][]byte{body[:start], body[layout.close:]}, nil)
}

type setupCommand struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Timeout int    `json:"timeout"`
}

func makeSetupEntry(provider, launcher, matcher string) ([]byte, error) {
	command := setupCommand{Type: "command", Command: core.CommandWord(launcher) + " __hook " + provider, Timeout: 3}
	if provider == "agy" && matcher == "" {
		return json.Marshal(command)
	}
	return json.Marshal(struct {
		Matcher string         `json:"matcher,omitempty"`
		Hooks   []setupCommand `json:"hooks"`
	}{Matcher: matcher, Hooks: []setupCommand{command}})
}

func editSetupEvent(body []byte, provider, launcher, matcher string, removing bool) ([]byte, error) {
	var entries []jsontext.Value
	if json.Unmarshal(body, &entries, jsontext.AllowDuplicateNames(true)) != nil || entries == nil {
		return nil, invalidSetupSettings
	}
	desired, err := makeSetupEntry(provider, launcher, matcher)
	if err != nil {
		return nil, err
	}
	seen, changed := false, false
	values := make([][]byte, 0, len(entries)+1)
	for _, entry := range entries {
		beforeLauncher, err := setupEntryLauncher(entry, provider, matcher)
		if err != nil {
			return nil, err
		}
		if beforeLauncher == "" {
			values = append(values, entry)
			continue
		}
		if seen {
			return nil, editedSetupHook
		}
		seen = true
		if removing {
			changed = true
			continue
		}
		// Native event_array keeps an owned entry when it is Value-equal to
		// the entry it would generate (setup/document.rs :239-246). Comparing
		// the launcher is the same test only while each hook format has ONE
		// shipped form, which the generator still produces
		// (setup/shipped_hooks.rs :13-37): a second shipped form would have to
		// be rewritten here to the current one, as native would.
		if beforeLauncher == launcher {
			values = append(values, entry)
		} else {
			values = append(values, desired)
			changed = true
		}
	}
	if !seen && !removing {
		values = append(values, desired)
		changed = true
	}
	if !changed {
		return body, nil
	}
	return bytes.Join([][]byte{[]byte("["), bytes.Join(values, []byte(",")), []byte("]")}, nil), nil
}

func planSetupDocument(body []byte, provider, launcher string, removing, keepUsage bool) ([]byte, bool, error) {
	if !filepath.IsAbs(launcher) || !utf8.ValidString(launcher) || bytes.ContainsFunc([]byte(launcher), unicode.IsControl) {
		return nil, false, invalidSetupLauncher
	}
	if len(body) > setupSettingsLimit {
		return nil, false, setupSettingsTooLarge
	}
	before := body
	if body == nil {
		body = []byte("{}")
	}
	fields, err := setupHookObject(body)
	if err != nil {
		return nil, false, err
	}
	container, events := setupHookEvents(provider)
	if container == "" {
		return nil, false, errors.New("This provider does not support lifecycle setup.")
	}
	originalHooks := fields[container]
	if originalHooks == nil && removing {
		return before, false, nil
	}
	hookBody := []byte(originalHooks)
	if hookBody == nil {
		hookBody = []byte("{}")
	}
	hooks, err := setupHookObject(hookBody)
	if err != nil {
		return nil, false, err
	}
	stopBefore, _ := setupEventOwned(hooks["Stop"], provider, "")
	if removing || !keepUsage || stopBefore {
		events = append(events, setupHookEvent{name: "Stop"})
	}
	for _, event := range events {
		old := []byte(hooks[event.name])
		if old == nil {
			if removing {
				continue
			}
			old = []byte("[]")
		}
		next, err := editSetupEvent(old, provider, launcher, event.matcher, removing)
		if err != nil {
			return nil, false, err
		}
		hookBody, err = setSetupField(hookBody, event.name, next)
		if err != nil {
			return nil, false, err
		}
	}
	if removing {
		for i := len(events) - 1; i >= 0; i-- {
			event := events[i].name
			fields, err := setupHookObject(hookBody)
			if err != nil {
				return nil, false, err
			}
			old := hooks[event]
			if old != nil && !bytes.Equal(old, []byte("[]")) && bytes.Equal(fields[event], []byte("[]")) {
				hookBody = unsetSetupInserted(hookBody, event)
			}
		}
	}
	next, err := setSetupField(body, container, hookBody)
	if err != nil {
		return nil, false, err
	}
	if removing && bytes.Equal(hookBody, []byte("{}")) && !bytes.Equal(originalHooks, hookBody) {
		next = unsetSetupInserted(next, container)
	}
	if len(next) > setupSettingsLimit {
		return nil, false, setupSettingsTooLarge
	}
	return next, stopBefore, nil
}
