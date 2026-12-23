package tick

import (
	"crypto/sha256"
	"encoding/base64"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

const timerFileLimit = 128 << 10
const timerTag = "tmt-user-tick-v1:"

type timerManifest struct {
	Version    uint8  `json:"version"`
	Platform   string `json:"platform"`
	UID        int    `json:"uid"`
	Root       string `json:"root"`
	Home       string `json:"home"`
	Directory  string `json:"directory"`
	Executable string `json:"executable"`
	Path       string `json:"path"`
}

type timerPlan struct {
	manifest timerManifest
	files    []timerFile
	label    string
}

type timerFile struct {
	Path     string
	Contents string
}

// discoverTimer names the timer files of root. Program and PATH are those of
// the reader: a retained file is compared with the ones it was made from.
func discoverTimer(root home.Root, userHome string, lookup home.Env) (timerPlan, error) {
	m := timerManifest{Version: 1, UID: os.Geteuid(), Root: root.Dir, Home: userHome, Executable: filepath.Join(userHome, flavor.Binary)}
	switch runtime.GOOS {
	case "darwin":
		m.Platform, m.Directory = "launchd", filepath.Join(userHome, "Library", "LaunchAgents")
	case "linux":
		config, ok := lookup("XDG_CONFIG_HOME")
		if !ok {
			config = filepath.Join(userHome, ".config")
		}
		m.Platform, m.Directory = "systemd", filepath.Join(config, "systemd", "user")
	default:
		return timerPlan{}, errors.New("user timers require macOS or Linux")
	}
	return makeTimerPlan(m)
}

func makeTimerPlan(m timerManifest) (timerPlan, error) {
	if m.Version != 1 || m.UID < 0 || uint64(m.UID) > 1<<32-1 ||
		m.Platform != "launchd" && m.Platform != "systemd" || !timerText(m.Path, 32768) {
		return timerPlan{}, errors.New("invalid retained timer manifest")
	}
	for _, path := range []string{m.Root, m.Home, m.Directory, m.Executable} {
		if !filepath.IsAbs(path) || !timerText(path, 16384) {
			return timerPlan{}, errors.New("timer paths must be absolute UTF-8 paths without control characters")
		}
	}
	data, err := json.Marshal(m)
	if err != nil {
		return timerPlan{}, err
	}
	stamp := sha256.Sum256([]byte(m.Root))
	label := fmt.Sprintf("io.tmt.tick.%x", stamp[:12])
	files := renderTimerFiles(m, label, base64.StdEncoding.EncodeToString(data))
	for _, file := range files {
		if len(file.Contents) > timerFileLimit {
			return timerPlan{}, errors.New("generated timer files exceed the 128 KiB ownership-read bound")
		}
	}
	return timerPlan{manifest: m, files: files, label: label}, nil
}

func timerText(s string, limit int) bool {
	return len(s) <= limit && utf8.ValidString(s) && !strings.ContainsFunc(s, unicode.IsControl)
}

var timerXML = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\"", "&quot;", "'", "&apos;")
var timerSystemd = strings.NewReplacer("\\", "\\\\", "\"", "\\\"", "%", "%%")

func renderTimerFiles(m timerManifest, label, encoded string) []timerFile {
	if m.Platform == "launchd" {
		const body = `<?xml version="1.0" encoding="UTF-8"?>
<!-- %s%s -->
<plist version="1.0"><dict>
<key>Label</key><string>%s</string>
<key>ProgramArguments</key><array><string>%s</string><string>tick</string><string>--json</string></array>
<key>EnvironmentVariables</key><dict><key>%s</key><string>%s</string><key>HOME</key><string>%s</string><key>PATH</key><string>%s</string></dict>
<key>WorkingDirectory</key><string>%s</string>
<key>StartCalendarInterval</key><dict/>
<key>RunAtLoad</key><false/>
<key>ExitTimeOut</key><integer>15</integer>
</dict></plist>
`
		return []timerFile{{filepath.Join(m.Directory, label+".plist"), fmt.Sprintf(body,
			timerTag, encoded, label, timerXML.Replace(m.Executable), flavor.EnvHome, timerXML.Replace(m.Root),
			timerXML.Replace(m.Home), timerXML.Replace(m.Path), timerXML.Replace(m.Home))}}
	}
	const service = `# %s%s
[Unit]
Description=TMT finite minute tick
[Service]
Type=oneshot
ExecStart=:%s tick --json
Environment=%s %s %s
WorkingDirectory=%s
TimeoutStartSec=90
TimeoutStopSec=15
KillMode=mixed
`
	const timer = `# %s%s
[Unit]
Description=TMT minute opportunities
[Timer]
OnCalendar=*-*-* *:*:00
AccuracySec=1s
Persistent=false
Unit=%s.service
[Install]
WantedBy=timers.target
`
	quote := func(value string) string { return "\"" + timerSystemd.Replace(value) + "\"" }
	return []timerFile{
		{filepath.Join(m.Directory, label+".service"), fmt.Sprintf(service, timerTag, encoded,
			quote(m.Executable), quote(flavor.EnvHome+"="+m.Root), quote("HOME="+m.Home), quote("PATH="+m.Path), quote(m.Home))},
		{filepath.Join(m.Directory, label+".timer"), fmt.Sprintf(timer, timerTag, encoded, label)},
	}
}
