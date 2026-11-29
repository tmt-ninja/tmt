package exthooks

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const (
	documentLocks = "document-locks"
	consentStage  = "." + consentName + ".tmt-staging"
)

// Enable verifies and probes the requested extension before publishing consent.
func Enable(ctx context.Context, runner ports.Process, root home.Root, name, searchPath, coreExecutable string) (Consent, error) {
	consent, err := probe(ctx, runner, root, name, searchPath, coreExecutable)
	if err != nil {
		return Consent{}, err
	}
	consent.ConsentedAtMs = uint64(max(0, time.Now().UnixMilli()))
	_, err = updateConsent(ctx, root, name, &consent)
	return consent, err
}

// Disable withdraws consent by exact name and never invokes the extension.
func Disable(ctx context.Context, root home.Root, name string) (bool, error) {
	return updateConsent(ctx, root, name, nil)
}

func updateConsent(ctx context.Context, root home.Root, name string, enable *Consent) (bool, error) {
	if !filepath.IsAbs(root.Dir) {
		return false, unavailableConsent(errors.New("unresolved hook settings root"))
	}
	validate := privateConsent(filepath.Join(root.Dir, consentName), name, enable != nil)
	prior, err := readUpdateConsent(root.Dir, validate)
	if err != nil {
		return false, err
	}
	if prior == nil && enable == nil {
		return false, nil
	}
	if err := ctx.Err(); err != nil {
		return false, unavailableConsent(err)
	}
	if enable != nil {
		if err := os.MkdirAll(root.Dir, 0700); err != nil {
			return false, unavailableConsent(err)
		}
	}
	dir, err := os.OpenRoot(root.Dir)
	if err != nil {
		return false, unavailableConsent(err)
	}
	defer dir.Close()
	parent, err := dir.Open(".")
	if err != nil {
		return false, unavailableConsent(err)
	}
	defer parent.Close()
	lock, err := openConsentLock(dir, parent)
	if err != nil {
		return false, unavailableConsent(err)
	}
	defer lock.Close()
	if err := lockConsent(ctx, lock); err != nil {
		return false, unavailableConsent(err)
	}

	if err := recoverConsentStage(dir, parent); err != nil {
		return false, unavailableConsent(err)
	}
	current, err := readConsentAt(parent, validate)
	if err != nil {
		return false, err
	}
	entries, err := decodeConsents(current)
	if err != nil {
		return false, err
	}
	before := len(entries)
	entries = slices.DeleteFunc(entries, func(entry Consent) bool { return entry.Name == name })
	if enable != nil {
		observed, err := verifiedFingerprint(enable.Path)
		if err != nil || observed != enable.Fingerprint {
			return false, &Fault{Code: "EXTENSION_UNSAFE", Message: "The extension executable changed during verification."}
		}
		entries = append(entries, *enable)
		slices.SortFunc(entries, func(a, b Consent) int { return strings.Compare(a.Name, b.Name) })
	} else if len(entries) == before {
		return false, nil
	}
	document := struct {
		Version    uint8     `json:"version"`
		Extensions []Consent `json:"extensions"`
	}{Version: 1, Extensions: entries}
	next, err := json.Marshal(document, jsontext.WithIndent("  "))
	if err != nil {
		return false, unavailableConsent(err)
	}
	if len(next) > consentLimit {
		return false, unavailableConsent(errors.New("updated hook settings exceed the size limit"))
	}
	if err := ctx.Err(); err != nil {
		return false, unavailableConsent(err)
	}
	if bytes.Equal(current, next) {
		if err := parent.Sync(); err != nil {
			return false, unavailableConsent(err)
		}
		return true, nil
	}
	if err := publishConsent(dir, parent, next); err != nil {
		return false, unavailableConsent(err)
	}
	return true, nil
}

func readUpdateConsent(dir string, validate func(*os.File) error) ([]byte, error) {
	parent, err := os.Open(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, unavailableConsent(err)
	}
	defer parent.Close()
	data, err := readConsentAt(parent, validate)
	if err != nil || data == nil {
		return data, err
	}
	_, err = decodeConsents(data)
	return data, err
}

func privateConsent(path, name string, enable bool) func(*os.File) error {
	return func(file *os.File) error {
		info, err := sys.FingerprintFile(file)
		if err != nil {
			return err
		}
		if info.UID != uint32(os.Geteuid()) {
			return errors.New("hook settings must be an owned regular file")
		}
		if info.Mode&0777 == 0600 {
			return nil
		}
		operation := "disable"
		if enable {
			operation = "enable"
		}
		quote := func(text string) string { return "'" + strings.ReplaceAll(text, "'", "'\\''") + "'" }
		return fmt.Errorf("%s must have mode 0600; the change was not started. Fix: chmod 600 %s. Retry: %s extension hooks %s %s",
			path, quote(path), flavor.Binary, operation, quote(name))
	}
}

func openConsentLock(dir *os.Root, parent *os.File) (*os.File, error) {
	info, err := sys.FingerprintFile(parent)
	if err != nil {
		return nil, err
	}
	if info.UID != uint32(os.Geteuid()) || info.Mode&022 != 0 {
		return nil, errors.New("hook settings parent must be owned and not writable by other users")
	}
	if err := dir.Mkdir(documentLocks, 0700); err == nil {
		if err := parent.Sync(); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	lockDir, err := sys.OpenEntryNoFollow(parent, documentLocks, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer lockDir.Close()
	lockDirInfo, err := sys.FingerprintFile(lockDir)
	if err != nil {
		return nil, err
	}
	if lockDirInfo.UID != uint32(os.Geteuid()) || lockDirInfo.Mode&0170777 != 0040700 {
		return nil, errors.New("document lock directory must be owned and private")
	}
	filename := fmt.Sprintf("%016x-%016x.lock", info.Device, info.Inode)
	lock, err := sys.OpenEntryNoFollow(lockDir, filename, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	lockInfo, err := sys.FingerprintFile(lock)
	if err != nil || lockInfo.UID != uint32(os.Geteuid()) || lockInfo.Mode&0170777 != 0100600 {
		lock.Close()
		return nil, errors.New("document lock must be an owned private regular file")
	}
	return lock, nil
}

func lockConsent(ctx context.Context, lock *os.File) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		acquired, err := sys.TryLockExclusive(lock)
		if err != nil || acquired {
			return err
		}
		timer := time.NewTimer(10 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func recoverConsentStage(dir *os.Root, parent *os.File) error {
	file, err := sys.OpenEntryNoFollow(parent, consentStage, os.O_RDONLY, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := sys.FingerprintFile(file)
	if err != nil {
		return err
	}
	if info.UID != uint32(os.Geteuid()) || info.Mode&0170000 != 0100000 {
		return errors.New("reserved hook staging is not an owned regular file")
	}
	return dir.Remove(consentStage)
}

func publishConsent(dir *os.Root, parent *os.File, body []byte) (result error) {
	stage, err := dir.OpenFile(consentStage, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer stage.Close()
	created, err := stage.Stat()
	if err != nil {
		return err
	}
	published := false
	defer func() {
		if published {
			return
		}
		current, err := dir.Lstat(consentStage)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			result = errors.Join(result, err)
		case os.SameFile(created, current):
			result = errors.Join(result, dir.Remove(consentStage))
		default:
			result = errors.Join(result, errors.New("reserved hook staging changed during publication"))
		}
	}()
	if _, err := stage.Write(body); err != nil {
		return err
	}
	if err := stage.Sync(); err != nil {
		return err
	}
	if err := dir.Rename(consentStage, consentName); err != nil {
		return err
	}
	published = true
	if err := parent.Sync(); err != nil {
		return fmt.Errorf("hook settings were published but may not be saved: %w", err)
	}
	return nil
}
