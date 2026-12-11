package install

import (
	"bytes"
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const herdrKeyBegin = "# BEGIN tmt herdr keys (managed by tmt install herdr)"
const herdrKeyEnd = "# END tmt herdr keys"

type HerdrKeysReport struct {
	Status string  `json:"status"`
	Path   string  `json:"path"`
	Block  string  `json:"block"`
	Reason *string `json:"reason"`
}

type HerdrKeysError struct {
	Code, Message string
}

func (e *HerdrKeysError) Error() string { return e.Message }

// InstallHerdrKeys confines its edit to the native managed block. Refusals
// preserve the exact original bytes, and validation runs on a sibling file.
func InstallHerdrKeys(ctx context.Context, approve func(path, block string) (bool, error)) (HerdrKeysReport, error) {
	path := herdrConfigPath(invoke.LookupEnv)
	if !filepath.IsAbs(path) {
		return HerdrKeysReport{}, &HerdrKeysError{
			Code:    "HERDR_CONFIG_UNKNOWN",
			Message: "Could not find the Herdr configuration: set HERDR_CONFIG_PATH or HOME to an absolute path. Nothing changed.",
		}
	}
	original, err := readHerdrConfig(path)
	if err != nil {
		return HerdrKeysReport{}, err
	}
	if !utf8.Valid(original) {
		return HerdrKeysReport{}, &HerdrKeysError{
			Code:    "HERDR_CONFIG_UNREADABLE",
			Message: fmt.Sprintf("%s is not UTF-8 text; nothing changed.", path),
		}
	}
	cwd, err := os.Getwd()
	if err != nil {
		return HerdrKeysReport{}, err
	}
	search := searchPath()
	launcher, err := installLauncher(cwd, search)
	if err != nil {
		return HerdrKeysReport{}, err
	}
	block, err := herdrBackKeyBlock(launcher)
	if err != nil {
		return HerdrKeysReport{}, err
	}
	report := HerdrKeysReport{Path: path, Block: block}
	printed := func(reason string) (HerdrKeysReport, error) {
		report.Status, report.Reason = "printed", &reason
		return report, nil
	}
	text := string(original)
	state, start, end := classifyHerdrKeys(text, block)
	switch state {
	case herdrKeysEdited:
		return HerdrKeysReport{}, &HerdrKeysError{
			Code:    "HERDR_KEYS_EDITED",
			Message: fmt.Sprintf("The TMT block in %s was edited (its markers are incomplete or repeated); nothing changed.", path),
		}
	case herdrKeysCurrent:
		report.Status = "current"
		return report, nil
	case herdrKeysTaken:
		return printed("your configuration already binds prefix+G")
	}
	var next string
	if state == herdrKeysAbsent {
		ok, err := approve(path, block)
		if err != nil {
			return HerdrKeysReport{}, err
		}
		if !ok {
			return printed("no consent to edit it")
		}
		next = block
		if text != "" {
			next = text + "\n" + block
		}
		report.Status = "installed"
	} else {
		next = text[:start] + block + text[end:]
		report.Status = "refreshed"
	}
	reason, err := publishHerdrKeys(path, original, []byte(next), func(candidate string) string {
		return validateHerdrConfig(ctx, cwd, findProviderCommand(cwd, search, "herdr"), candidate)
	})
	if err != nil {
		return HerdrKeysReport{}, err
	}
	if reason != "" {
		return printed(reason)
	}
	return report, nil
}

// RefreshHerdrKeys replaces only an admitted stale block. Once a managed
// config is selected, a failed refresh is a skipped row rather than a
// failure of the worker. The original configuration is kept.
func RefreshHerdrKeys(ctx context.Context) (refreshed *RefreshedGuidance, skipped string, err error) {
	path, err := managedHerdrConfig(invoke.LookupEnv)
	if err != nil || path == "" {
		return nil, "", err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, "", err
	}
	search := searchPath()
	launcher, err := installLauncher(cwd, search)
	if err != nil {
		return nil, "", err
	}
	block, err := herdrBackKeyBlock(launcher)
	if err != nil {
		return nil, path, nil
	}
	original, err := readHerdrConfig(path)
	if err != nil || !utf8.Valid(original) {
		return nil, path, nil
	}
	text := string(original)
	state, start, end := classifyHerdrKeys(text, block)
	switch state {
	case herdrKeysCurrent:
		return &RefreshedGuidance{Target: path}, "", nil
	case herdrKeysStale:
		next := text[:start] + block + text[end:]
		reason, err := publishHerdrKeys(path, original, []byte(next), func(candidate string) string {
			return validateHerdrConfig(ctx, cwd, findProviderCommand(cwd, search, "herdr"), candidate)
		})
		if err != nil || reason != "" {
			return nil, path, nil
		}
		return &RefreshedGuidance{Target: path, Changed: true}, "", nil
	default:
		return nil, "", nil
	}
}

func herdrConfigPath(lookup func(string) (string, bool)) string {
	if value, ok := lookup("HERDR_CONFIG_PATH"); ok {
		return value
	}
	if value, ok := lookup("XDG_CONFIG_HOME"); ok {
		return filepath.Join(value, "herdr", "config.toml")
	}
	home, _ := lookup("HOME")
	return filepath.Join(home, ".config", "herdr", "config.toml")
}

// managedHerdrConfig identifies an already-enrolled config without resolving a
// launcher. As in native managed_config, incomplete or repeated markers leave
// the file outside automatic refresh.
func managedHerdrConfig(lookup func(string) (string, bool)) (string, error) {
	path := herdrConfigPath(lookup)
	if !filepath.IsAbs(path) {
		return "", nil
	}
	body, err := readHerdrConfig(path)
	if err != nil {
		return "", err
	}
	if start, _, valid := herdrManagedMarkers(string(body)); valid && start >= 0 {
		return path, nil
	}
	return "", nil
}

type herdrKeyState uint8

const (
	herdrKeysAbsent herdrKeyState = iota
	herdrKeysCurrent
	herdrKeysStale
	herdrKeysEdited
	herdrKeysTaken
)

// classifyHerdrKeys compares only the one managed range and the user's
// prefix+G binding outside it. An exact block takes precedence over a duplicate
// user binding, matching native state.
func classifyHerdrKeys(text, block string) (herdrKeyState, int, int) {
	start, end, valid := herdrManagedMarkers(text)
	if !valid {
		return herdrKeysEdited, -1, -1
	}
	outside := text
	if start >= 0 {
		if text[start:end] == block {
			return herdrKeysCurrent, start, end
		}
		outside = text[:start] + text[end:]
	}
	if herdrKeyTaken(outside) {
		return herdrKeysTaken, start, end
	}
	if start >= 0 {
		return herdrKeysStale, start, end
	}
	return herdrKeysAbsent, start, end
}

func herdrBackKeyBlock(launcher string) (string, error) {
	command, err := json.Marshal(core.CommandWord(launcher) + " ops squad back")
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s\n[[keys.command]]\nkey = \"prefix+G\"\ntype = \"shell\"\ncommand = %s\n%s\n",
		herdrKeyBegin, command, herdrKeyEnd), nil
}

func herdrManagedMarkers(text string) (start, end int, valid bool) {
	start, end, offset := -1, -1, 0
	for line := range strings.SplitAfterSeq(text, "\n") {
		switch strings.TrimRight(line, "\r\n") {
		case herdrKeyBegin:
			if start >= 0 {
				return -1, -1, false
			}
			start = offset
		case herdrKeyEnd:
			if end >= 0 || start < 0 {
				return -1, -1, false
			}
			end = offset + len(line)
		}
		offset += len(line)
	}
	return start, end, (start < 0) == (end < 0)
}

func herdrKeyTaken(text string) bool {
	for line := range strings.SplitSeq(text, "\n") {
		body, _, _ := strings.Cut(line, "#")
		if strings.Contains(body, `"prefix+G"`) || strings.Contains(body, "'prefix+G'") {
			return true
		}
	}
	return false
}

func readHerdrConfig(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// Native reads with fs::read alone (setup/herdr_keys.rs read :161-167)
	// and asks nothing of the mode: an execute bit, ordinary on a mounted
	// exFAT or Windows volume, is no refusal (Ben's decision, 12-08). The
	// regular-file check is Go's own and stays: native has no such line.
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("The Herdr configuration is not a regular file: %s", path)
	}
	return os.ReadFile(path)
}

func publishHerdrKeys(path string, original, next []byte, check func(string) string) (string, error) {
	info, err := os.Lstat(path)
	if err == nil && info.Mode()&os.ModeSymlink != 0 {
		path, err = filepath.EvalSymlinks(path)
		if err != nil {
			return "", err
		}
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if name := filepath.Base(path); name == "tmt" || name == flavor.Binary {
		return "", fmt.Errorf("Refusing to replace a TMT executable: %s", path)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	candidate := filepath.Join(dir, fmt.Sprintf(".%s.tmt-%d", filepath.Base(path), os.Getpid()))
	file, err := os.OpenFile(candidate, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	defer os.Remove(candidate)
	if info, err := os.Stat(path); err == nil {
		if err := file.Chmod(info.Mode().Perm()); err != nil {
			file.Close()
			return "", err
		}
	}
	_, writeErr := file.Write(next)
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		return "", err
	}
	if reason := check(candidate); reason != "" {
		return reason, nil
	}
	current, err := readHerdrConfig(path)
	if err != nil {
		return "", err
	}
	if !bytes.Equal(current, original) {
		return "", errors.New("the Herdr configuration changed meanwhile")
	}
	return "", os.Rename(candidate, path)
}

func validateHerdrConfig(ctx context.Context, cwd, executable, candidate string) string {
	if executable == "" {
		return "herdr could not be run"
	}
	result, err := (process.Runner{}).Run(ctx, ports.ProcessSpec{
		Path: executable, Dir: cwd, Env: append(os.Environ(), "HERDR_CONFIG_PATH="+candidate),
		Args: []string{"config", "check"}, Timeout: 5 * time.Second, MaxOut: 64 * 1024,
	})
	switch {
	case errors.Is(err, process.ErrChildNotStarted):
		return "herdr could not be run"
	case errors.Is(err, context.DeadlineExceeded):
		return "herdr config check did not finish"
	case err != nil:
		return "herdr config check failed"
	case result.ExitCode == 0:
		return ""
	}
	lines := strings.Split(string(result.Stdout), "\n")
	if len(lines) < 2 || len(lines) == 2 && lines[1] == "" {
		return "herdr config check found issues"
	}
	line := []rune(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(lines[1], "�")))
	message := string(line[:min(200, len(line))])
	if message == "" {
		return "herdr config check found issues"
	}
	return message
}
