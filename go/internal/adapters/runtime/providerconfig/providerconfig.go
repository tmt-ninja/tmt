// Package providerconfig ports tmt-adapters runtime/provider_config.rs: the
// read-only global provider launch defaults in providers.toml, shared by
// launch and by `providers show`.
// Owner: go-2.
package providerconfig

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// FileName is the global file read from the tmt data root.
const FileName = "providers.toml"

const maxBytes = 64 * 1024

// Error names the file and, when known, the one-based line and character
// column of the cause. It never echoes a value from the file.
type Error struct {
	Path   string
	Line   int // zero when the cause has no location
	Column int
	Reason string
}

func (e *Error) Error() string {
	if e.Line > 0 {
		return fmt.Sprintf("%s:%d:%d: %s", e.Path, e.Line, e.Column, e.Reason)
	}
	return e.Path + ": " + e.Reason
}

// Config holds the validated per-provider overrides; the zero value has none.
type Config struct {
	overrides map[string]overrides
	file      Location
}

// Location is the file a read looked at and whether it was there.
type Location struct {
	Path   string `json:"path"`
	Exists bool   `json:"exists"`
}

// File reports the file Read looked at; it is zero for a Config not from Read.
func (c Config) File() Location { return c.file }

type overrides struct {
	command []string
	env     map[string]string
}

// Source tells whether a value is the detected default or comes from the file.
type Source string

const (
	Detected Source = "detected"
	File     Source = "file"
)

// Sourced is one shown value with its source, in native field order.
type Sourced[T any] struct {
	Value  T      `json:"value"`
	Source Source `json:"source"`
}

// Defaults is one provider's effective launch defaults, in native field order.
type Defaults struct {
	Provider string                     `json:"provider"`
	Command  Sourced[[]string]          `json:"command"`
	Env      map[string]Sourced[string] `json:"env"`
}

// Read reads dir/providers.toml without following a final symlink. An
// absent file is an empty configuration.
func Read(dir string) (Config, *Error) {
	path := filepath.Join(dir, FileName)
	fail := func(reason string) *Error { return &Error{Path: path, Reason: reason} }
	data, err := readBounded(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return Config{file: Location{Path: path}}, nil
	case errors.Is(err, errTooLarge):
		return Config{}, fail("file exceeds 64 KiB")
	case err != nil:
		return Config{}, fail("could not read a regular file")
	}
	if !utf8.Valid(data) {
		valid := 0
		for valid < len(data) {
			r, size := utf8.DecodeRune(data[valid:])
			if r == utf8.RuneError && size <= 1 {
				break
			}
			valid += size
		}
		line, column := lineColumn(string(data[:valid]))
		return Config{}, &Error{Path: path, Line: line, Column: column, Reason: "file must be UTF-8"}
	}
	config, failure := parse(path, string(data))
	if failure == nil {
		config.file = Location{Path: path, Exists: true}
	}
	return config, failure
}

var errTooLarge = errors.New("file exceeds the input bound")

// readBounded follows native bounded_file::read_no_follow: a regular file at
// most maxBytes long, opened without following a final symlink.
func readBounded(path string) ([]byte, error) {
	file, err := sys.OpenReadOnlyNoFollow(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("input must be a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxBytes {
		return nil, errTooLarge
	}
	return data, nil
}

func parse(path, text string) (Config, *Error) {
	fail := func(offset int, reason string) *Error {
		line, column := lineColumn(text[:offset])
		return &Error{Path: path, Line: line, Column: column, Reason: reason}
	}
	root, offset, err := assemble(text)
	if err != nil {
		return Config{}, fail(offset, "invalid TOML")
	}
	config := Config{overrides: map[string]overrides{}}
	known := drivers.NativeExecutables()
	for _, name := range root.keys {
		item := root.items[name]
		if !slices.Contains(known[:], name) {
			return Config{}, fail(item.keyAt, "unknown provider")
		}
		if item.table == nil {
			return Config{}, fail(item.at, "provider must be a table")
		}
		entry := overrides{env: map[string]string{}}
		for _, key := range item.table.keys {
			field := item.table.items[key]
			switch key {
			case "command":
				if field.value == nil || field.value.kind != arrayValue || len(field.value.elements) == 0 {
					return Config{}, fail(field.at, "command must be a nonempty array")
				}
				command := make([]string, 0, len(field.value.elements))
				for _, word := range field.value.elements {
					if word.kind != stringValue || strings.ContainsRune(word.text, 0) {
						return Config{}, fail(word.at, "command words must be strings without NUL")
					}
					if len(command) == 0 && (word.text == "" || strings.HasPrefix(word.text, "-") ||
						strings.ContainsFunc(word.text, unicode.IsControl)) {
						return Config{}, fail(word.at, "invalid command executable")
					}
					command = append(command, word.text)
				}
				entry.command = command
			case "env":
				if field.table == nil {
					return Config{}, fail(field.at, "env must be a table")
				}
				for _, variable := range field.table.keys {
					value := field.table.items[variable]
					if !validEnvName(variable) {
						return Config{}, fail(value.keyAt, "invalid or reserved environment variable")
					}
					if value.value == nil || value.value.kind != stringValue || strings.ContainsRune(value.value.text, 0) {
						return Config{}, fail(value.at, "environment values must be strings without NUL")
					}
					entry.env[variable] = value.value.text
				}
			default:
				return Config{}, fail(field.keyAt, "unknown provider launch field")
			}
		}
		config.overrides[name] = entry
	}
	return config, nil
}

// Show lists every provider sorted by name. A detected command is the
// descriptor's first executable, which equals its name for every driver.
// Runtime defaults inject no provider env; only the file adds variables.
func (c Config) Show() []Defaults {
	names := drivers.NativeExecutables()
	shown := make([]Defaults, 0, len(names))
	for _, name := range names {
		entry := c.overrides[name]
		defaults := Defaults{
			Provider: name,
			Command:  Sourced[[]string]{Value: []string{name}, Source: Detected},
			Env:      map[string]Sourced[string]{},
		}
		if entry.command != nil {
			defaults.Command = Sourced[[]string]{Value: slices.Clone(entry.command), Source: File}
		}
		for key, value := range entry.env {
			defaults.Env[key] = Sourced[string]{Value: value, Source: File}
		}
		shown = append(shown, defaults)
	}
	slices.SortFunc(shown, func(a, b Defaults) int { return strings.Compare(a.Provider, b.Provider) })
	return shown
}

// ApplyCommand is native ProviderConfig::apply_command for a new run of a
// provider: a bare executable name takes the file's executable, and a run
// with no provider arguments takes the file's arguments. It reports whether
// the file supplied either.
func (c Config) ApplyCommand(provider, executable string, args []string) (string, []string, bool) {
	words := c.overrides[provider].command
	if words == nil {
		return executable, args, false
	}
	fromFile := false
	if bare := !strings.Contains(executable, "/") && executable != "." && executable != ".."; bare {
		executable, fromFile = words[0], true
	}
	if len(args) == 0 && len(words) > 1 {
		args, fromFile = slices.Clone(words[1:]), true
	}
	return executable, args, fromFile
}

// ChildEnvironment is native ProviderConfig::child_environment: the file's
// variables for provider as KEY=VALUE entries in key order.
func (c Config) ChildEnvironment(provider string) []string {
	env := c.overrides[provider].env
	entries := make([]string, 0, len(env))
	for _, key := range slices.Sorted(maps.Keys(env)) {
		entries = append(entries, key+"="+env[key])
	}
	return entries
}

// lineColumn is native line_column: one-based line and character column of
// the end of prefix.
func lineColumn(prefix string) (int, int) {
	line := strings.Count(prefix, "\n") + 1
	last := prefix[strings.LastIndexByte(prefix, '\n')+1:]
	return line, utf8.RuneCountInString(last) + 1
}

func validEnvName(name string) bool {
	if name == "" || !(isASCIILetter(name[0]) || name[0] == '_') {
		return false
	}
	for i := 1; i < len(name); i++ {
		if !(isASCIILetter(name[i]) || name[i] >= '0' && name[i] <= '9' || name[i] == '_') {
			return false
		}
	}
	return !strings.HasPrefix(name, "TMT_") && name != "TMUX" && name != "TMUX_PANE"
}

func isASCIILetter(b byte) bool { return b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' }
