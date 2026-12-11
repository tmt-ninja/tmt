package ops

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/extstate"
)

// Writing ops.toml (config.rs write): one format-keeping edit, published
// under the extension-state document lock only if nobody changed the file
// since it was read.

const configWriteRetry = "Try the same change again."

func configWriteFailed(path string, err error) *SquadError {
	return newError("SQUAD_CONFIG_WRITE_FAILED", "Could not write "+path+": "+err.Error())
}

func sameConfigBytes(left, right []byte) bool {
	return (left == nil) == (right == nil) && bytes.Equal(left, right)
}

// write applies edit to the document as read and publishes the result.
func (c *Config) write(edit func(*editDocument) *SquadError) *SquadError {
	changed := newError("SQUAD_CONFIG_CHANGED", c.path+" changed while squad was running; retry.")
	document, err := parseEditDocument(string(c.original))
	if err != nil {
		return invalidConfig(c.path + ": " + err.Error())
	}
	if problem := edit(document); problem != nil {
		return problem
	}
	next := []byte(document.String())
	if len(next) > configFileLimit {
		return invalidConfig("The edited Ops configuration would exceed 1 MiB.")
	}
	if bytes.Equal(c.original, next) {
		// Nothing to publish; a file that moved on since it was read is still reported.
		current, _, err := readBounded(c.path)
		if err != nil {
			return configWriteFailed(c.path, errors.New(rustIOError(err)))
		}
		if !sameConfigBytes(current, c.original) {
			return changed
		}
		return nil
	}
	directory := filepath.Dir(c.path)
	state, err := extstate.New(directory, c.path, configFileLimit, configWriteRetry)
	if err != nil {
		return configWriteFailed(c.path, err)
	}
	if err := os.MkdirAll(directory, 0o777); err != nil {
		return configWriteFailed(c.path, err)
	}
	err = state.Update(context.Background(), func(current []byte) ([]byte, error) {
		if !sameConfigBytes(current, c.original) {
			return nil, changed
		}
		return next, nil
	})
	var problem *SquadError
	if errors.As(err, &problem) {
		return problem
	}
	if err != nil {
		return configWriteFailed(c.path, err)
	}
	reread, parseErr := ParseTOML(string(next))
	if parseErr != nil {
		return invalidConfig(c.path + ": " + parseErr.Error())
	}
	c.original, c.document = next, reread
	return nil
}

// ClearMe removes the legacy `me` and `me_id` keys, keeping the rest.
func (c *Config) ClearMe() *SquadError {
	return c.write(func(document *editDocument) *SquadError {
		document.root.remove("me")
		document.root.remove("me_id")
		return nil
	})
}
