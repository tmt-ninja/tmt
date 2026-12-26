package workspace

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

// EarlierConversation is one that a restore with new conversations left. TMT
// remembers only a member's newest, so Command names the other one.
type EarlierConversation struct {
	Name    string `json:"name"`
	Command string `json:"command"`
}

const (
	earlierFile    = "restore-earlier-conversations.json"
	earlierEntries = 500
)

// KeepEarlierConversations puts them before those of earlier restores, whose
// conversations stay reachable too.
func KeepEarlierConversations(root home.Root, left []EarlierConversation) (string, error) {
	var kept struct {
		Version       uint8                 `json:"version"`
		Conversations []EarlierConversation `json:"conversations"`
	}
	path := filepath.Join(root.Dir, earlierFile)
	file, err := os.Open(path)
	if err == nil {
		err = errors.Join(json.NewDecoder(io.LimitReader(file, maxDocumentBytes)).Decode(&kept), file.Close())
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	for _, old := range kept.Conversations {
		if !slices.Contains(left, old) {
			left = append(left, old)
		}
	}
	kept.Version, kept.Conversations = 1, left[:min(len(left), earlierEntries)]
	return writeRestoreReport(root, earlierFile, kept)
}
