package tick

import (
	"context"
	"encoding/base64"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const timerManagerBudget = 15 * time.Second

type TimerManager func(context.Context, string, []string) error

var errTimerChanged = errors.New("timer file differs from its owned plan")

func readTimerFile(open func() (*os.File, error)) (string, bool, error) {
	file, err := open()
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", false, err
	}
	if !info.Mode().IsRegular() || !timerOwned(info) {
		return "", false, errTimerChanged
	}
	data, err := io.ReadAll(io.LimitReader(file, timerFileLimit+1))
	if err != nil {
		return "", false, err
	}
	if len(data) > timerFileLimit || !utf8.Valid(data) {
		return "", false, errTimerChanged
	}
	return string(data), true, nil
}

func timerOwned(info fs.FileInfo) bool {
	return sys.FileOwnedByEffectiveUser(info) && info.Mode().Perm()&022 == 0
}

func (p timerPlan) retained() (*timerPlan, error) {
	var retained *timerPlan
	for _, file := range p.files {
		content, exists, err := readTimerFile(func() (*os.File, error) { return sys.OpenReadOnlyNoFollow(file.Path) })
		if err != nil {
			return nil, err
		}
		if !exists {
			continue
		}
		m, err := decodeTimerManifest(content)
		if err != nil {
			return nil, err
		}
		if m.Root != p.manifest.Root || m.Directory != p.manifest.Directory || m.UID != p.manifest.UID ||
			m.Platform != p.manifest.Platform || retained != nil && retained.manifest != m {
			return nil, errTimerChanged
		}
		old, err := makeTimerPlan(m)
		if err != nil {
			return nil, err
		}
		match := false
		for _, generated := range old.files {
			if generated.Path == file.Path && generated.Contents == content {
				match = true
				break
			}
		}
		if !match {
			return nil, errTimerChanged
		}
		retained = &old
	}
	return retained, nil
}

func decodeTimerManifest(body string) (timerManifest, error) {
	for line := range strings.SplitSeq(body, "\n") {
		line = strings.TrimPrefix(strings.TrimPrefix(line, "# "), "<!-- ")
		if encoded, ok := strings.CutPrefix(line, timerTag); ok {
			raw, err := base64.StdEncoding.DecodeString(strings.TrimSuffix(encoded, " -->"))
			if err != nil {
				return timerManifest{}, err
			}
			var manifest timerManifest
			if err := json.Unmarshal(raw, &manifest, json.RejectUnknownMembers(true)); err != nil {
				return timerManifest{}, err
			}
			return manifest, nil
		}
	}
	return timerManifest{}, errTimerChanged
}

// RemoveOldTimer removes the minute timer that earlier releases installed for
// launchd or systemd, and returns its first file. It returns "" when there is
// none. A file that a person changed is an error, and nothing is removed.
func RemoveOldTimer(ctx context.Context, root home.Root, userHome string, lookup home.Env, manager TimerManager) (string, error) {
	plan, err := discoverTimer(root, userHome, lookup)
	if err != nil {
		return "", err
	}
	return plan.remove(ctx, manager)
}

func (p timerPlan) remove(ctx context.Context, manager TimerManager) (string, error) {
	path := p.files[0].Path
	old, err := p.retained()
	if err != nil {
		return path, err
	}
	if old == nil {
		return "", nil
	}
	lockDir, err := openDirectory(home.Root{Dir: p.manifest.Root}, true)
	if err != nil {
		return path, err
	}
	defer lockDir.close()
	lock, err := lockDir.open("timer.lock", os.O_CREATE|os.O_RDWR)
	if err != nil {
		return path, err
	}
	defer lock.Close()
	acquired, err := sys.TryLockExclusive(lock)
	if err != nil {
		return path, err
	}
	if !acquired {
		return path, errors.New("another timer mutation holds the lock")
	}
	ctx, cancel := context.WithTimeout(ctx, timerManagerBudget)
	defer cancel()
	dir, err := old.openTimerDirectory()
	if err != nil {
		return path, err
	}
	defer dir.Close()
	return path, old.removeTimer(ctx, dir, manager)
}

func (p timerPlan) openTimerDirectory() (*os.File, error) {
	before, err := os.Lstat(p.manifest.Directory)
	if err != nil {
		return nil, err
	}
	if !before.IsDir() || !timerOwned(before) {
		return nil, errTimerChanged
	}
	dir, err := os.Open(p.manifest.Directory)
	if err != nil {
		return nil, err
	}
	after, err := dir.Stat()
	if err != nil || !os.SameFile(before, after) {
		dir.Close()
		return nil, errors.Join(errTimerChanged, err)
	}
	return dir, nil
}

func (p timerPlan) removeTimer(ctx context.Context, dir *os.File, manager TimerManager) error {
	if err := p.command(ctx, manager, []string{"bootout", p.guiLabel()}, []string{"disable", "--now", p.label + ".timer"}); err != nil {
		return err
	}
	if p.manifest.Platform == "systemd" {
		if err := p.command(ctx, manager, nil, []string{"stop", p.label + ".service"}); err != nil {
			return err
		}
	}
	for _, file := range p.files {
		name := filepath.Base(file.Path)
		current, exists, err := readTimerFile(func() (*os.File, error) { return sys.OpenEntryNoFollow(dir, name, os.O_RDONLY, 0) })
		if err != nil {
			return err
		}
		if !exists {
			continue
		}
		if current != file.Contents {
			return errTimerChanged
		}
		if err := sys.UnlinkEntry(dir, name, false); err != nil {
			return err
		}
	}
	if err := dir.Sync(); err != nil {
		return err
	}
	if p.manifest.Platform == "systemd" {
		return p.command(ctx, manager, nil, []string{"daemon-reload"})
	}
	return nil
}

func (p timerPlan) guiLabel() string { return fmt.Sprintf("gui/%d/%s", p.manifest.UID, p.label) }

func (p timerPlan) command(ctx context.Context, manager TimerManager, launchd, systemd []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if p.manifest.Platform == "launchd" {
		return manager(ctx, "/bin/launchctl", launchd)
	}
	return manager(ctx, "systemctl", append([]string{"--user"}, systemd...))
}
