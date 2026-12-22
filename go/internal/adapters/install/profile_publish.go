package install

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

// PublishProfileGuidance publishes the bundled skills into one provider
// profile beneath the data root. Former user-level targets are never touched.
func PublishProfileGuidance(root home.Root, directory string) error {
	_, err := InstallPrivateGuidance(root, directory)
	return err
}

// PublishProfileHooks keeps TMT's lifecycle hooks in a profile's own settings
// file, relative to the opened profile. Other entries keep their exact bytes.
func PublishProfileHooks(profile *os.Root, name, provider, launcher string) error {
	return editProfileFile(profile, name, func(body []byte) ([]byte, error) {
		after, _, err := planSetupDocument(body, provider, launcher, false, false)
		return after, err
	})
}

// ProfileSetting is one JSON setting and its encoded value.
type ProfileSetting struct {
	Key   string
	Value []byte
}

// PublishProfileSettings adds the JSON settings that the profile does not name
// yet. A value the person chose in that profile stays. All settings go in one
// write, so a seat never starts with only some of them.
func PublishProfileSettings(profile *os.Root, name string, settings ...ProfileSetting) error {
	return editProfileFile(profile, name, func(body []byte) ([]byte, error) {
		if body == nil {
			body = []byte("{}")
		}
		for _, setting := range settings {
			layout, err := setupObjectSpans(body)
			if err != nil {
				return nil, err
			}
			if _, present := layout.fields[setting.Key]; present {
				continue
			}
			if body, err = setSetupField(body, setting.Key, setting.Value); err != nil {
				return nil, err
			}
		}
		return body, nil
	})
}

// ProfileHookEvents names the lifecycle events TMT observes for a provider.
func ProfileHookEvents(provider string) []string {
	_, events := setupHookEvents(provider)
	names := make([]string, 0, len(events)+1)
	for _, event := range events {
		names = append(names, event.name)
	}
	return append(names, "Stop")
}

func editProfileFile(profile *os.Root, name string, edit func([]byte) ([]byte, error)) error {
	info, err := profile.Lstat(name)
	if err == nil && !info.Mode().IsRegular() {
		return errors.New("The profile settings file is not a regular file: " + filepath.Join(profile.Name(), name))
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	var before []byte
	if err == nil {
		if info.Size() > setupSettingsLimit {
			return setupSettingsTooLarge
		}
		if before, err = profile.ReadFile(name); err != nil {
			return err
		}
	}
	after, err := edit(before)
	if err != nil || before != nil && bytes.Equal(before, after) {
		return err
	}
	// Seats share a profile, so readers must see a whole old or new file.
	staged := name + ".tmt-" + rand.Text()
	if err := profile.WriteFile(staged, after, 0600); err != nil {
		return errors.Join(err, profile.Remove(staged))
	}
	if err := profile.Rename(staged, name); err != nil {
		return errors.Join(err, profile.Remove(staged))
	}
	return nil
}
