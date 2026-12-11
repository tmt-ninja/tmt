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

var errInlineSquads = invalidConfig("`squad` in ops.toml is an inline table; write it as [squad.<name>] tables so Ops can rename a squad.")

// squadEntry finds squad.<name> in the editable document.
func squadEntry(document *editDocument, name string) (*editTable, *editItem, *SquadError) {
	squad := document.root.get("squad")
	if squad == nil {
		return nil, nil, nil
	}
	if squad.table == nil {
		return nil, nil, errInlineSquads
	}
	return squad.table, squad.table.get(name), nil
}

// squadConfigText is config/rename.rs squad_config_text: the squad's
// toml_edit Item text, recorded in the rename journal.
func (c *Config) squadConfigText(name string) (*string, *SquadError) {
	document, err := parseEditDocument(string(c.original))
	if err != nil {
		return nil, invalidConfig(c.path + ": " + err.Error())
	}
	_, item, problem := squadEntry(document, name)
	if problem != nil || item == nil {
		return nil, problem
	}
	text, ok := itemText(item)
	if !ok {
		return nil, errInlineSquads
	}
	return &text, nil
}

func sameText(left, right *string) bool {
	return (left == nil) == (right == nil) && (left == nil || *left == *right)
}

// checkSquadRename reports whether the source table still has to move.
func (c *Config) checkSquadRename(old, new string, expected *string) (bool, *SquadError) {
	source, err := c.squadConfigText(old)
	if err != nil {
		return false, err
	}
	destination, err := c.squadConfigText(new)
	if err != nil {
		return false, err
	}
	if sameText(source, expected) && destination == nil {
		return source != nil, nil
	}
	if source == nil && sameText(destination, expected) {
		return false, nil // Repair after a confirmed or uncertain publication.
	}
	return false, newError("SQUAD_RENAME_CONFIG_CONFLICT", "The squad configuration changed; reconcile the old and new tables before repairing the rename.")
}

// renameSquad moves [squad.<old>] to [squad.<new>], keeping its text.
func (c *Config) renameSquad(old, new string, expected *string) (bool, *SquadError) {
	move, err := c.checkSquadRename(old, new, expected)
	if err != nil || !move {
		return false, err
	}
	return true, c.write(func(document *editDocument) *SquadError {
		squads, _, problem := squadEntry(document, old)
		if problem != nil {
			return problem
		}
		entry, _ := squads.remove(old)
		squads.insert(&editKey{name: new}, entry.item)
		return nil
	})
}
