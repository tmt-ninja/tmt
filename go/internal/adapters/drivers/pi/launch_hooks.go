//go:build darwin || linux

package pi

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// StartsAtPrompt implements native PiLifecycle::startup_input.
func StartsAtPrompt(command ports.ProcessSpec) bool {
	for i := 0; i < len(command.Args); i++ {
		word := command.Args[i]
		if !utf8.ValidString(word) {
			return false
		}
		flag, _, inline := strings.Cut(word, "=")
		switch flag {
		case "--session", "--model", "--thinking", "--provider", "--tools", "--extension", "-e", "--agent-dir":
			if !inline {
				i++
				if i == len(command.Args) {
					return false
				}
			}
		case "--continue", "-c", "--resume", "-r", "--no-skills", "--no-extensions":
			if inline {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// PrepareLaunchHooks ports Pi's prepare_launch_with_runner. It materializes
// one of the two owned bridge variants inside the resolved TMT root.
func PrepareLaunchHooks(ctx context.Context, root home.Root, runner ports.Process, command ports.ProcessSpec,
	launcher string, startupInput bool, render func(string, bool) ([]byte, error),
) (ports.ProcessSpec, error) {
	if !filepath.IsAbs(root.Dir) || !filepath.IsAbs(launcher) || !utf8.ValidString(launcher) ||
		strings.ContainsFunc(launcher, unicode.IsControl) {
		return ports.ProcessSpec{}, errors.New("Invalid hook launcher.")
	}
	homeDir, _ := invoke.EnvValue(command.Env, "HOME")
	if !filepath.IsAbs(homeDir) {
		return ports.ProcessSpec{}, errors.New("Pi lifecycle preflight requires a prepared HOME.")
	}
	result, err := runner.Run(ctx, ports.ProcessSpec{
		Path: command.Path, Args: []string{"--version"}, Dir: command.Dir, Env: command.Env,
		Timeout: 3 * time.Second, MaxOut: 1024,
	})
	if err != nil {
		return ports.ProcessSpec{}, fmt.Errorf("Failed to check pi version for lifecycle hooks: %w", err)
	}
	if result.Truncated || result.ExitCode != 0 {
		return ports.ProcessSpec{}, errors.New("Failed to check pi version for lifecycle hooks.")
	}
	ready, err := managedVersion(result)
	if err != nil {
		return ports.ProcessSpec{}, err
	}
	ready = ready && startupInput
	source, err := render(launcher, ready)
	if err != nil {
		return ports.ProcessSpec{}, err
	}
	path, err := materializeLaunchBridge(root, ready, source)
	if err != nil {
		return ports.ProcessSpec{}, err
	}
	command.Args = bridgeArguments(command.Args, path)
	return command, nil
}

func managedVersion(output ports.Bounded) (bool, error) {
	text := strings.ToValidUTF8(string(output.Stdout), "�")
	version := [3]uint64{}
	ok, prerelease := false, false
	for _, word := range strings.Fields(text) {
		if !strings.ContainsAny(word, "0123456789") {
			continue
		}
		beforeBuild, _, _ := strings.Cut(strings.TrimPrefix(word, "v"), "+")
		numbers, _, pre := strings.Cut(beforeBuild, "-")
		prerelease = pre
		parts := strings.Split(numbers, ".")
		ok = len(parts) >= 2
		for i, part := range parts[:min(3, len(parts))] {
			value, err := strconv.ParseUint(part, 10, 64)
			if err != nil {
				ok = false
				break
			}
			version[i] = value
		}
		break
	}
	if !ok {
		return false, fmt.Errorf("Unrecognized `pi --version` output (%q); lifecycle hooks require pi >= 1.3.0.", strings.TrimSpace(text))
	}
	minimum := [3]uint64{1, 3, 0}
	if slices.Compare(version[:], minimum[:]) < 0 {
		return false, fmt.Errorf("pi %d.%d.%d is older than 1.3.0; lifecycle hooks require pi >= 1.3.0.", version[0], version[1], version[2])
	}
	idle := [3]uint64{1, 5, 2}
	cmp := slices.Compare(version[:], idle[:])
	return cmp > 0 || cmp == 0 && !prerelease, nil
}

func bridgeArguments(args []string, path string) []string {
	boundary := slices.Index(args, "--")
	if boundary < 0 {
		boundary = len(args)
	}
	for i, arg := range args[:boundary] {
		if (arg == "--extension" || arg == "-e") && i+1 < boundary && args[i+1] == path || arg == "--extension="+path {
			return args
		}
	}
	return slices.Insert(slices.Clone(args), boundary, "--extension", path)
}

func materializeLaunchBridge(root home.Root, ready bool, source []byte) (string, error) {
	state, err := os.OpenRoot(root.Dir)
	if err != nil {
		return "", err
	}
	defer state.Close()
	const parent = "pi"
	if err := state.Mkdir(parent, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	info, err := state.Lstat(parent)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 || !sys.FileOwnedByEffectiveUser(info) {
		return "", errors.New("Pi hook directory is not private.")
	}
	dir, err := state.OpenRoot(parent)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	handle, err := dir.Open(".")
	if err != nil {
		return "", err
	}
	defer handle.Close()
	actual, err := handle.Stat()
	if err != nil {
		return "", err
	}
	if !os.SameFile(info, actual) || actual.Mode().Perm()&0077 != 0 || !sys.FileOwnedByEffectiveUser(actual) {
		return "", errors.New("Pi hook directory changed.")
	}
	name := "tmt-pi-extension.mjs"
	if ready {
		name = "tmt-pi-extension-ready.mjs"
	}
	path := filepath.Join(root.Dir, parent, name)
	if launchBridgeMatches(handle, name, source) {
		return path, nil
	}
	temp := ".tmt-pi-" + rand.Text()
	entry, err := dir.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	defer dir.Remove(temp)
	_, writeErr := entry.Write(source)
	if err := errors.Join(writeErr, entry.Close()); err != nil {
		return "", err
	}
	if err := dir.Rename(temp, name); err != nil {
		return "", err
	}
	return path, nil
}

func launchBridgeMatches(dir *os.File, name string, source []byte) bool {
	file, err := sys.OpenEntryNoFollow(dir, name, os.O_RDONLY, 0)
	if err != nil {
		return false
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 ||
		!sys.FileOwnedByEffectiveUser(info) || info.Size() != int64(len(source)) {
		return false
	}
	body, err := io.ReadAll(io.LimitReader(file, int64(len(source))+1))
	return err == nil && bytes.Equal(body, source)
}
