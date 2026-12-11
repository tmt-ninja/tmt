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

type TimerStatus struct {
	SchemaVersion uint8         `json:"schemaVersion"`
	Action        string        `json:"action"`
	Label         string        `json:"label"`
	Files         string        `json:"files"`
	ManagerState  string        `json:"managerState"`
	Installed     *TimerPreview `json:"installedPlan"`
}

type TimerChange struct {
	SchemaVersion uint8  `json:"schemaVersion"`
	Action        string `json:"action"`
	Label         string `json:"label"`
	Complete      bool   `json:"complete"`
}

var errTimerUnowned = errors.New("no owned timer file proves removal authority")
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

func (p TimerPlan) retained() (*TimerPlan, error) {
	var retained *TimerPlan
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

func (p TimerPlan) ForRemoval() (TimerPlan, error) {
	old, err := p.retained()
	if err != nil {
		return TimerPlan{}, err
	}
	if old == nil {
		return TimerPlan{}, errTimerUnowned
	}
	return *old, nil
}

func (p TimerPlan) Status(ctx context.Context, manager TimerManager) (TimerStatus, error) {
	old, err := p.retained()
	if err != nil {
		return TimerStatus{}, err
	}
	report := TimerStatus{SchemaVersion: 1, Action: "timer.status", Label: p.label, Files: "absent", ManagerState: "unconfirmed"}
	if old != nil {
		report.Files = "owned"
		report.Installed = new(old.Preview())
	}
	ctx, cancel := context.WithTimeout(ctx, timerManagerBudget)
	defer cancel()
	if p.command(ctx, manager, []string{"print", p.guiLabel()}, []string{"is-active", p.label + ".timer"}) == nil {
		report.ManagerState = "registered"
	}
	return report, nil
}

func (p TimerPlan) Apply(ctx context.Context, install bool, manager TimerManager) (TimerChange, error) {
	lockDir, err := openDirectory(home.Root{Dir: p.manifest.Root}, true)
	if err != nil {
		return TimerChange{}, err
	}
	defer lockDir.close()
	lock, err := lockDir.open("timer.lock", os.O_CREATE|os.O_RDWR)
	if err != nil {
		return TimerChange{}, err
	}
	defer lock.Close()
	acquired, err := sys.TryLockExclusive(lock)
	if err != nil {
		return TimerChange{}, err
	}
	if !acquired {
		return TimerChange{}, errors.New("another timer mutation holds the lock")
	}
	old, err := p.retained()
	if err != nil {
		return TimerChange{}, err
	}
	if old != nil && old.manifest != p.manifest {
		return TimerChange{}, errors.New("the retained timer plan differs from the reviewed plan")
	}
	if !install && old == nil {
		return TimerChange{}, errTimerUnowned
	}
	ctx, cancel := context.WithTimeout(ctx, timerManagerBudget)
	defer cancel()
	if install {
		if err := os.MkdirAll(p.manifest.Directory, 0700); err != nil {
			return TimerChange{}, err
		}
	}
	dir, err := p.openTimerDirectory()
	if err != nil {
		return TimerChange{}, err
	}
	defer dir.Close()
	action := "timer.remove"
	if install {
		action = "timer.install"
		err = p.installTimer(ctx, dir, manager)
	} else {
		err = p.removeTimer(ctx, dir, manager)
	}
	if err != nil {
		return TimerChange{}, err
	}
	return TimerChange{SchemaVersion: 1, Action: action, Label: p.label, Complete: true}, nil
}

func (p TimerPlan) openTimerDirectory() (*os.File, error) {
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

func (p TimerPlan) installTimer(ctx context.Context, dir *os.File, manager TimerManager) error {
	for _, file := range p.files {
		name := filepath.Base(file.Path)
		out, err := sys.OpenEntryNoFollow(dir, name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if errors.Is(err, fs.ErrExist) {
			current, exists, readErr := readTimerFile(func() (*os.File, error) { return sys.OpenEntryNoFollow(dir, name, os.O_RDONLY, 0) })
			if readErr != nil || !exists || current != file.Contents {
				return errors.Join(errTimerChanged, readErr)
			}
			continue
		}
		if err != nil {
			return err
		}
		_, writeErr := io.WriteString(out, file.Contents)
		if err := errors.Join(writeErr, out.Sync(), out.Close()); err != nil {
			return err
		}
	}
	if err := dir.Sync(); err != nil {
		return err
	}
	if p.manifest.Platform == "systemd" {
		if err := p.command(ctx, manager, nil, []string{"daemon-reload"}); err != nil {
			return err
		}
	}
	return p.command(ctx, manager, []string{"bootstrap", p.guiDomain(), p.files[0].Path}, []string{"enable", "--now", p.label + ".timer"})
}

func (p TimerPlan) removeTimer(ctx context.Context, dir *os.File, manager TimerManager) error {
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

func (p TimerPlan) guiDomain() string { return fmt.Sprintf("gui/%d", p.manifest.UID) }
func (p TimerPlan) guiLabel() string  { return p.guiDomain() + "/" + p.label }

func (p TimerPlan) command(ctx context.Context, manager TimerManager, launchd, systemd []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if p.manifest.Platform == "launchd" {
		return manager(ctx, "/bin/launchctl", launchd)
	}
	return manager(ctx, "systemctl", append([]string{"--user"}, systemd...))
}
