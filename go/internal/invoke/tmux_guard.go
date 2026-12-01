package invoke

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// TmuxGuardEnv names a private test marker. An unset marker leaves tmux
// invocations untouched. The first line contains the protected directories;
// subsequent lines record refusals and make the owning test suite fail.
const TmuxGuardEnv = "TMT_GO_TEST_TMUX_GUARD"

var ErrTestHostTmux = errors.New("test refused the host tmux socket directory")

// InitTmuxGuard creates a marker in the test's private namespace.
func InitTmuxGuard(marker string, hostDirs []string) error {
	roots := make([]string, 0, len(hostDirs))
	for _, dir := range hostDirs {
		root, err := resolveTmuxPath(dir)
		if err != nil {
			return err
		}
		roots = append(roots, root)
	}
	file, err := os.OpenFile(marker, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	return errors.Join(json.NewEncoder(file).Encode(roots), file.Close())
}

// CheckTmuxTestSocket is called before a real tmux spawn with its exact
// arguments and environment. It never rewrites either.
func CheckTmuxTestSocket(args, env []string) error {
	marker := envValue(env, TmuxGuardEnv)
	if marker == "" {
		return nil
	}
	var socket, label string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" || arg == "-" || !strings.HasPrefix(arg, "-") {
			break
		}
		for j := 1; j < len(arg); j++ {
			flag := arg[j]
			if !strings.ContainsRune("cfLST", rune(flag)) {
				continue
			}
			value := arg[j+1:]
			if value == "" && i+1 < len(args) {
				i++
				value = args[i]
			}
			switch flag {
			case 'S':
				socket = value
			case 'L':
				label = value
			}
			break
		}
	}
	if socket == "" && label == "" {
		socket, _, _ = strings.Cut(envValue(env, "TMUX"), ",")
	}
	if socket == "" {
		socket = tmuxDefaultSocket(envValue(env, "TMUX_TMPDIR"), label)
	}
	return CheckTmuxTestObservedSocket(socket, env)
}

// CheckTmuxTestObservedSocket also fences a socket returned by a read-only
// lookup that delegated default selection to tmux.
func CheckTmuxTestObservedSocket(socket string, env []string) error {
	marker := envValue(env, TmuxGuardEnv)
	if marker == "" {
		return nil
	}
	host, err := IsTmuxTestHostSocket(marker, socket)
	if err == nil && !host {
		return nil
	}
	if err == nil {
		err = ErrTestHostTmux
	}
	log, openErr := os.OpenFile(marker, os.O_WRONLY|os.O_APPEND, 0)
	if openErr != nil {
		return errors.Join(err, openErr)
	}
	_, writeErr := io.WriteString(log, "tmux socket refused\n")
	return errors.Join(err, writeErr, log.Close())
}

// IsTmuxTestHostSocket reports, without logging a refusal, whether socket
// resolves inside a host directory recorded in the marker. A socket that
// cannot be resolved counts as host.
func IsTmuxTestHostSocket(marker, socket string) (bool, error) {
	file, _, roots, err := readTmuxGuard(marker)
	if err != nil {
		return false, err
	}
	defer file.Close()
	resolved, err := resolveTmuxPath(socket)
	if err != nil {
		return true, nil
	}
	for _, root := range roots {
		rel, relErr := filepath.Rel(root, resolved)
		if relErr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			return true, nil
		}
	}
	return false, nil
}

// CheckTmuxGuardMarker reports refused invocations even if a caller handled
// the preflight error as an ordinary missing pane.
func CheckTmuxGuardMarker(marker string) error {
	file, reader, _, err := readTmuxGuard(marker)
	if err != nil {
		return err
	}
	defer file.Close()
	_, err = reader.ReadByte()
	if errors.Is(err, io.EOF) {
		return nil
	}
	return errors.Join(ErrTestHostTmux, err)
}

func readTmuxGuard(marker string) (*os.File, *bufio.Reader, []string, error) {
	file, err := os.Open(marker)
	if err != nil {
		return nil, nil, nil, err
	}
	reader := bufio.NewReader(file)
	line, err := reader.ReadSlice('\n')
	var roots []string
	if err != nil || json.Unmarshal(line, &roots) != nil || len(roots) == 0 {
		file.Close()
		return nil, nil, nil, errors.New("invalid tmux test guard marker")
	}
	return file, reader, roots, nil
}

func envValue(env []string, key string) string {
	for i := len(env) - 1; i >= 0; i-- {
		if value, ok := strings.CutPrefix(env[i], key+"="); ok {
			return value
		}
	}
	return ""
}

func tmuxDefaultSocket(base, label string) string {
	if base == "" {
		base = "/tmp"
	}
	if label == "" {
		label = "default"
	}
	return filepath.Join(base, "tmux-"+strconv.Itoa(os.Getuid()), label)
}

// Resolve links even for a not-yet-created socket or directory. Walk the
// suffix after the longest existing prefix, without cleaning across a link.
func resolveTmuxPath(path string) (string, error) {
	if !filepath.IsAbs(path) {
		cwd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		path = cwd + "/" + path
	}
	root := "/"
	pending := strings.Split(path, "/")
	for links := 0; len(pending) != 0; {
		part := pending[0]
		pending = pending[1:]
		switch part {
		case "", ".":
			continue
		case "..":
			root = filepath.Dir(root)
			continue
		}
		next := filepath.Join(root, part)
		info, err := os.Lstat(next)
		if errors.Is(err, fs.ErrNotExist) || err == nil && info.Mode()&os.ModeSymlink == 0 {
			root = next
			continue
		}
		if err != nil {
			return "", err
		}
		links++
		if links > 40 {
			return "", errors.New("tmux socket symlink loop")
		}
		target, err := os.Readlink(next)
		if err != nil {
			return "", err
		}
		if filepath.IsAbs(target) {
			root = "/"
		}
		pending = append(strings.Split(target, "/"), pending...)
	}
	return root, nil
}
