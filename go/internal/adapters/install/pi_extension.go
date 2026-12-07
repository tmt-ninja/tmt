package install

import (
	"context"
	_ "embed"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

//go:embed tmt-pi-extension.mjs
var piExtensionSource string

type PiExtension struct {
	mod providerMod
}

type PiExtensionReport struct {
	Status string `json:"status"`
	Path   string `json:"path"`
}

// PreparePiExtension reads the provider version and prepares the exact native
// file. It does not create a settings or extensions directory.
func PreparePiExtension(ctx context.Context) (PiExtension, error) {
	home, err := invoke.UserHomeDir()
	if err != nil {
		return PiExtension{}, err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return PiExtension{}, err
	}
	path := searchPath()
	launcher, err := installLauncher(cwd, path)
	if err != nil {
		return PiExtension{}, err
	}
	// Native rendered_bytes: only the user extension refuses its launcher.
	if !validLauncher(launcher) {
		return PiExtension{}, errors.New("Invalid hook launcher path for Pi extension.")
	}
	// Native check_version spawns pi by name, so PATH skips a file it cannot run.
	ready := piStartupReady(ctx, cwd, findSpawned(cwd, path, "pi"))
	source, err := RenderPiExtension(launcher, ready)
	if err != nil {
		return PiExtension{}, err
	}
	directory := piAgentDirectory(home, cwd, invoke.Getenv("PI_CODING_AGENT_DIR"))
	return PiExtension{mod: providerMod{
		target: filepath.Join(directory, "extensions", "tmt"),
		files:  []providerModFile{{name: "index.js", body: source}},
	}}, nil
}

// RenderPiExtension renders the one shipped Pi bridge for setup or a
// managed launch. The caller selects the verified launcher and readiness.
func RenderPiExtension(launcher string, ready bool) ([]byte, error) {
	quoted, err := json.Marshal(launcher)
	if err != nil {
		return nil, err
	}
	source := strings.NewReplacer("__TMT_HOOK_BIN__", string(quoted), "__TMT_STARTUP_READY__", strconv.FormatBool(ready)).
		Replace(piExtensionSource)
	return []byte(source), nil
}

func (p PiExtension) Path() string { return filepath.Join(p.mod.target, "index.js") }

func (p PiExtension) Apply(consent func(string) (string, error)) (PiExtensionReport, error) {
	report := PiExtensionReport{Path: p.Path()}
	state, err := p.mod.state()
	if err != nil {
		return report, err
	}
	switch state {
	case modCurrent:
		report.Status = "current"
	case modForeign:
		report.Status = "blocked"
	case modStale:
		if err := p.mod.publish(state); err != nil {
			return report, err
		}
		report.Status = "refreshed"
	case modAbsent:
		answer, err := consent(report.Path)
		if err != nil {
			return report, err
		}
		if answer != "accepted" {
			report.Status = answer
			return report, nil
		}
		if err := p.mod.publish(state); err != nil {
			return report, err
		}
		report.Status = "installed"
	}
	return report, nil
}

// RefreshPiExtension updates only the previously installed managed bridge.
// In contrast to explicit installation, its publisher receives an existing
// parent directory and cannot recreate one that disappears after observation.
func RefreshPiExtension(ctx context.Context) (*RefreshedGuidance, error) {
	extension, err := PreparePiExtension(ctx)
	if err != nil {
		return nil, err
	}
	mod := extension.mod
	if entry, err := os.Lstat(mod.target); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	} else if !entry.IsDir() {
		return nil, nil
	}
	parent := filepath.Dir(mod.target)
	info, err := os.Lstat(parent)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, nil
	}
	root, err := os.OpenRoot(parent)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if opened, err := root.Stat("."); err != nil || !os.SameFile(info, opened) {
		return nil, fmt.Errorf("Pi extension directory changed: %s", parent)
	}
	state, err := mod.stateAt(root, filepath.Base(mod.target))
	if err != nil {
		return nil, err
	}
	switch state {
	case modCurrent:
		return &RefreshedGuidance{Target: extension.Path()}, nil
	case modStale:
		if err := mod.publishAt(root, state); err != nil {
			return nil, err
		}
		return &RefreshedGuidance{Target: extension.Path(), Changed: true}, nil
	default:
		return nil, nil
	}
}

func piAgentDirectory(userHome, cwd, configured string) string {
	switch {
	case configured == "":
		return filepath.Join(userHome, ".pi", "agent")
	case configured == "~":
		return userHome
	case strings.HasPrefix(configured, "~/"):
		return filepath.Join(userHome, strings.TrimPrefix(configured, "~/"))
	default:
		return absoluteFrom(cwd, configured)
	}
}

func piStartupReady(ctx context.Context, cwd, executable string) bool {
	if executable == "" {
		return false
	}
	result, err := (process.Runner{}).Run(ctx, ports.ProcessSpec{
		Path: executable, Dir: cwd, Env: os.Environ(),
		Args: []string{"--version"}, Timeout: 3 * time.Second, MaxOut: 1024,
	})
	// Native runs it with a 1024-byte output limit, and going over fails the check.
	if err != nil || result.ExitCode != 0 || result.Truncated {
		return false
	}
	for _, token := range strings.Fields(string(result.Stdout)) {
		if strings.ContainsAny(token, "0123456789") {
			return piStartupVersion(token)
		}
	}
	return false
}

func piStartupVersion(token string) bool {
	core, _, _ := strings.Cut(strings.TrimPrefix(token, "v"), "+")
	core, _, preRelease := strings.Cut(core, "-")
	pieces := strings.Split(core, ".")
	if len(pieces) < 2 {
		return false
	}
	var version [3]uint64
	for i := range min(3, len(pieces)) {
		value, err := strconv.ParseUint(pieces[i], 10, 64)
		if err != nil {
			return false
		}
		version[i] = value
	}
	floor := [3]uint64{1, 5, 2}
	cmp := slices.Compare(version[:], floor[:])
	return cmp > 0 || cmp == 0 && !preRelease
}
