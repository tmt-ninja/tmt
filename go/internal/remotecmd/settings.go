package remotecmd

import (
	"context"
	"os"
	"runtime"
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/control"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

func (c command) loadSettings() (remotestore.Settings, error) {
	if len(c.words) == 0 {
		return remotestore.ReadSettingsOrDefault(c.root), nil
	}
	v := c.words[1]
	switch c.words[0] {
	case "remote-name":
		return remotestore.SetRemoteName(c.root, v)
	case "sessions-per-device":
		if v == "off" {
			return remotestore.SetSessionsPerDevice(c.root, nil)
		}
		n, err := strconv.ParseUint(v, 10, 64)
		if err != nil || n < 1 || strconv.FormatUint(n, 10) != v {
			return remotestore.Settings{}, inputError("Session limit must be a positive integer or off.")
		}
		return remotestore.SetSessionsPerDevice(c.root, &n)
	default:
		if v != "on" && v != "off" {
			return remotestore.Settings{}, inputError("Browser opening must be on or off.")
		}
		return remotestore.SetOpen(c.root, v == "on")
	}
}
func (c command) warnSettings(s remotestore.Settings) error {
	if !s.Malformed {
		return nil
	}
	return clistyle.WriteWarning(c.stderr, clistyle.OutputTerminal(c.stderr, false, nil), remotestore.SettingsUnreadable, "")
}
func (c command) settings() error {
	s, err := c.loadSettings()
	if err != nil {
		return err
	}
	name, ok := s.RemoteName()
	limit := s.ConfiguredSessionLimit()
	if c.json {
		var remoteName *string
		if ok {
			remoteName = &name
		}
		return writeJSON(c.out, map[string]any{"access": accessState(c.root), "open": s.Open(), "source": s.Source(), "remoteName": remoteName, "sessionsPerDevice": limit, "sessionsPerDeviceSource": s.SessionsSource()})
	}
	if !ok {
		name = "not set"
	}
	capText := "off (unlimited)"
	if limit != nil {
		capText = strconv.FormatUint(*limit, 10)
	}
	opening := "off"
	if s.Open() {
		opening = "on"
	}
	if err := c.detail("REMOTE SETTINGS", clistyle.DetailField{Label: "access", Value: accessState(c.root)}, clistyle.DetailField{Label: "remote-name", Value: name}, clistyle.DetailField{Label: "open", Value: opening + " (" + s.Source() + ")"}, clistyle.DetailField{Label: "sessions-per-device", Value: capText + " (" + s.SessionsSource() + ")"}); err != nil {
		return err
	}
	return c.warnSettings(s)
}

func platformOpener(platform string, wsl bool, path string) func(string) error {
	var names []string
	if wsl {
		names = []string{"wslview", "explorer.exe"}
	} else if platform == "linux" {
		names = []string{"xdg-open"}
	} else if platform == "darwin" {
		names = []string{"open"}
	}
	for _, name := range names {
		if file, ok := invoke.FindExecutable(name, path); ok {
			return func(link string) error { return process.OpenLink(file, link) }
		}
	}
	return nil
}

func (c command) opening(setting bool) control.OpenOptions {
	set := func(key string) bool { return invoke.Getenv(key) != "" }
	o := control.OpenOptions{Open: c.has("open"), NoOpen: c.has("no-open"), Setting: setting, JSON: c.json,
		Terminal: c.name == "launch" || clistyle.DetectInteraction(false, os.Stdin, c.out, c.stderr).Stdout,
		Linux:    runtime.GOOS == "linux", WSL: set("WSL_DISTRO_NAME") || set("WSL_INTEROP"), CI: set("CI"), Agent: set("TMT_AGENT"),
		SSH: set("SSH_CONNECTION") || set("SSH_CLIENT") || set("SSH_TTY"), Display: set("DISPLAY") || set("WAYLAND_DISPLAY")}
	if o.Allowed() {
		o.Launch = platformOpener(runtime.GOOS, o.WSL, invoke.Getenv("PATH"))
	}
	return o
}

func (c command) openPage(ctx context.Context) error {
	s, err := remotestore.ReadSettings(c.root)
	if err != nil {
		return err
	}
	page, err := control.OpenPage(ctx, c.client, c.words[0], c.opening(s.Open()))
	if err != nil {
		return err
	}
	if c.json || c.name == "launch" {
		return writeJSON(c.out, page)
	}
	if page.Opened {
		return clistyle.WriteSuccess(c.out, c.terminal(), "Opened "+page.Link)
	}
	if page.State == "failed" {
		return clistyle.WriteWarning(c.out, c.terminal(), "Could not open the browser. Open "+page.Link+" yourself.", "")
	}
	return clistyle.WriteSuccess(c.out, c.terminal(), "Open this link in your browser: "+page.Link)
}
