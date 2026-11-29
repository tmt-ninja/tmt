package install

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const providerModMarker = ".tmt-managed.json"

type providerModState string

const (
	modAbsent  providerModState = "absent"
	modCurrent providerModState = "current"
	modStale   providerModState = "stale"
	modForeign providerModState = "foreign"
)

type providerModFile struct {
	name string
	body []byte
}

type providerMod struct {
	target string
	files  []providerModFile
}

type providerMarker struct {
	Owner  string  `json:"owner"`
	Digest *string `json:"digest"`
}

func (mod providerMod) digest() string {
	hash := sha256.New()
	for _, file := range mod.files {
		fmt.Fprintf(hash, "%s\x00%d\x00", file.name, len(file.body))
		hash.Write(file.body)
	}
	return fmt.Sprintf("%x", hash.Sum(nil))
}

func (mod providerMod) state() (providerModState, error) {
	parent := filepath.Dir(mod.target)
	info, err := os.Lstat(parent)
	if errors.Is(err, fs.ErrNotExist) {
		return modAbsent, nil
	}
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return modForeign, nil
	}
	root, err := os.OpenRoot(parent)
	if err != nil {
		return "", err
	}
	defer root.Close()
	return mod.stateAt(root, filepath.Base(mod.target))
}

func (mod providerMod) stateAt(root *os.Root, name string) (providerModState, error) {
	info, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return modAbsent, nil
	}
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return modForeign, nil
	}
	directory, err := root.Open(name)
	if err != nil {
		return "", err
	}
	defer directory.Close()
	marker, ok := readProviderMarker(directory)
	if !ok {
		return modForeign, nil
	}
	if *marker.Digest != mod.digest() {
		return modStale, nil
	}
	for _, file := range mod.files {
		if !bytes.Equal(readProviderFile(directory, file.name, len(file.body)+1), file.body) {
			return modStale, nil
		}
	}
	return modCurrent, nil
}

func readProviderMarker(directory *os.File) (providerMarker, bool) {
	body := readProviderFile(directory, providerModMarker, 4096)
	var marker providerMarker
	err := json.Unmarshal(body, &marker, json.RejectUnknownMembers(true))
	return marker, err == nil && marker.Owner == "tmt" && marker.Digest != nil
}

func readProviderFile(directory *os.File, name string, limit int) []byte {
	parts := strings.Split(name, "/")
	for _, component := range parts[:len(parts)-1] {
		child, err := sys.OpenEntryNoFollow(directory, component, os.O_RDONLY, 0)
		if err != nil {
			return nil
		}
		defer child.Close()
		info, err := child.Stat()
		if err != nil || !info.IsDir() {
			return nil
		}
		directory = child
	}
	file, err := sys.OpenEntryNoFollow(directory, parts[len(parts)-1], os.O_RDONLY, 0)
	if err != nil {
		return nil
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil || len(body) > limit {
		return nil
	}
	return body
}

func (mod providerMod) publish(expected providerModState) error {
	if expected != modAbsent && expected != modStale {
		return errors.New("The provider extension cannot be replaced.")
	}
	parent := filepath.Dir(mod.target)
	if err := os.MkdirAll(parent, 0755); err != nil {
		return err
	}
	root, err := os.OpenRoot(parent)
	if err != nil {
		return err
	}
	defer root.Close()
	name := filepath.Base(mod.target)
	stage := ".tmt-mod-" + rand.Text()
	if err := root.Mkdir(stage, 0755); err != nil {
		return err
	}
	defer root.RemoveAll(stage)
	for _, file := range mod.files {
		if err := root.WriteFile(filepath.Join(stage, file.name), file.body, 0600); err != nil {
			return err
		}
	}
	digest := mod.digest()
	body, err := json.Marshal(providerMarker{Owner: "tmt", Digest: &digest})
	if err != nil {
		return err
	}
	if err := root.WriteFile(filepath.Join(stage, providerModMarker), body, 0600); err != nil {
		return err
	}
	state, err := mod.stateAt(root, name)
	if err != nil {
		return err
	}
	if state != expected {
		return fmt.Errorf("%s changed while it was being replaced; it was left as it is.", mod.target)
	}
	if state == modAbsent {
		return root.Rename(stage, name)
	}
	old := ".tmt-mod-old-" + rand.Text()
	if err := root.Rename(name, old); err != nil {
		return err
	}
	prior, err := mod.stateAt(root, old)
	if err != nil || prior == modForeign || prior == modAbsent {
		return errors.Join(fmt.Errorf("%s changed while it was being replaced; it was left as it is.", mod.target),
			err, root.Rename(old, name))
	}
	if err := root.Rename(stage, name); err != nil {
		return errors.Join(err, root.Rename(old, name))
	}
	return root.RemoveAll(old)
}
