package settings

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2/unstable"

	"github.com/tmt-ninja/tmt/go/internal/extstate"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const fileLimit = 1 << 20

// SaveGlobal updates the native document under the native writer lock.
func SaveGlobal(ctx context.Context, path string, edit GlobalEdit) (Config, *Failure) {
	return updateSettings(ctx, path, settingsRetry("tmt digest global "+edit.Mode, edit.MaxWaitMs, edit.MaxCount), func(original []byte, current Config) ([]byte, *Failure) {
		fields, failure := edit.rootFields(current)
		if failure != nil {
			return nil, failure
		}
		next, err := rewriteRoot(original, fields)
		if err != nil {
			return nil, invalid(err.Error())
		}
		return next, nil
	})
}

var errMissingSettingsUnchanged = errors.New("absent Digest settings unchanged")

func updateSettings(ctx context.Context, path, retry string, edit func([]byte, Config) ([]byte, *Failure)) (Config, *Failure) {
	original, failure := read(path)
	if failure != nil {
		return Config{}, failure
	}
	// Refuse malformed input before preparing the lock directory.
	if _, failure = parse(original); failure != nil {
		return Config{}, failure
	}
	if err := ctx.Err(); err != nil {
		return Config{}, settingsIO(err)
	}
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0777); err != nil {
		return Config{}, settingsIO(err)
	}
	document, err := extstate.New(directory, path, fileLimit, retry)
	if err != nil {
		return Config{}, settingsIO(err)
	}
	document, err = document.WithSiblingLock(".digest.toml.lock")
	if err != nil {
		return Config{}, settingsIO(err)
	}
	document.PublishMode = 0600
	var result Config
	err = document.Update(ctx, func(original []byte) ([]byte, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		current, failure := parse(original)
		if failure != nil {
			return nil, failure
		}
		next, failure := edit(original, current)
		if failure != nil {
			return nil, failure
		}
		if len(next) > fileLimit {
			return nil, invalid("Updated digest.toml exceeds 1 MiB")
		}
		result, failure = parse(next)
		if failure != nil {
			return nil, failure
		}
		if original == nil && len(next) == 0 {
			// Native Digest does not create an empty file for a no-op edit.
			return nil, errMissingSettingsUnchanged
		}
		return next, nil
	})
	switch {
	case err == nil || errors.Is(err, errMissingSettingsUnchanged):
		return result, nil
	case errors.As(err, &failure):
		return Config{}, failure
	default:
		var stateFailure *extstate.Error
		if errors.As(err, &stateFailure) {
			switch stateFailure.Reason {
			case "document exceeds its byte bound":
				return Config{}, invalid("digest.toml exceeds 1 MiB")
			case "document changed during the edit; retry":
				return Config{}, &Failure{"DIGEST_SETTINGS_IO", "digest.toml changed during the edit; retry"}
			}
		}
		return Config{}, settingsIO(err)
	}
}

func settingsRetry(command string, wait, count *uint64) string {
	if wait != nil {
		command += " --max-wait " + capsText(*wait)
	}
	if count != nil {
		command += " --max-count " + strconv.FormatUint(*count, 10)
	}
	return command
}

// Load reads and validates the current Digest configuration without a write lock.
func Load(path string) (Config, *Failure) {
	data, failure := read(path)
	if failure != nil {
		return Config{}, failure
	}
	return parse(data)
}

func read(path string) ([]byte, *Failure) {
	file, err := sys.OpenInput(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, settingsIO(err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, settingsIO(err)
	}
	if !info.Mode().IsRegular() {
		return nil, invalid("digest.toml must be a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(file, fileLimit+1))
	if err != nil {
		return nil, settingsIO(err)
	}
	if len(data) > fileLimit {
		return nil, invalid("digest.toml exceeds 1 MiB")
	}
	return data, nil
}

func (f *Failure) Error() string { return f.Message }

func settingsIO(err error) *Failure {
	var stateFailure *extstate.Error
	if errors.As(err, &stateFailure) {
		return &Failure{"DIGEST_SETTINGS_IO", stateFailure.Error()}
	}
	return &Failure{"DIGEST_SETTINGS_IO", sys.NativeFileErrorText(err)}
}

// field carries a TOML literal, or an empty string to remove the key.
type field struct{ key, literal string }

type change struct {
	start, end int
	text       string
}

// rewriteRoot edits only scalar root assignments. The rest of the file,
// including inline members, comments and unknown tables, remains source text.
func rewriteRoot(source []byte, fields []field) ([]byte, error) {
	var parser unstable.Parser
	parser.Reset(source)
	present := make(map[string]bool, len(fields))
	var changes []change
	insert := 0
	for parser.NextExpression() {
		node := parser.Expression()
		if node.Kind == unstable.Table || node.Kind == unstable.ArrayTable {
			break
		}
		if node.Kind != unstable.KeyValue {
			continue
		}
		start := int(node.Raw.Offset)
		insert = endOfLine(source, start+int(node.Raw.Length))
		keys := node.Key()
		if !keys.Next() {
			continue
		}
		name := string(keys.Node().Data)
		if keys.Next() {
			continue
		}
		for _, update := range fields {
			if update.key != name {
				continue
			}
			present[name] = true
			if update.literal == "" {
				start = bytes.LastIndexByte(source[:start], '\n') + 1
				changes = append(changes, change{start: start, end: insert})
			} else {
				value := node.Value().Raw
				if value.Length == 0 {
					return nil, fmt.Errorf("No scalar value span for %s", name)
				}
				changes = append(changes, change{int(value.Offset), int(value.Offset + value.Length), update.literal})
			}
			break
		}
	}
	if err := parser.Error(); err != nil {
		return nil, err
	}
	var added strings.Builder
	for _, update := range fields {
		if !present[update.key] && update.literal != "" {
			if added.Len() == 0 && insert > 0 && source[insert-1] != '\n' {
				added.WriteByte('\n')
			}
			fmt.Fprintf(&added, "%s = %s\n", update.key, update.literal)
		}
	}
	if added.Len() != 0 {
		changes = append(changes, change{insert, insert, added.String()})
	}
	return applyChanges(source, changes), nil
}

func applyChanges(source []byte, changes []change) []byte {
	slices.SortStableFunc(changes, func(a, b change) int { return a.start - b.start })
	var result bytes.Buffer
	cursor := 0
	for _, change := range changes {
		result.Write(source[cursor:change.start])
		result.WriteString(change.text)
		cursor = change.end
	}
	result.Write(source[cursor:])
	return result.Bytes()
}

func endOfLine(data []byte, after int) int {
	offset := bytes.IndexByte(data[after:], '\n')
	if offset < 0 {
		return len(data)
	}
	return after + offset + 1
}
