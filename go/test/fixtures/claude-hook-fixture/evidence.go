package main

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/test/fixtures/internal/hookfixture"
)

func waitForFlush(wait flushWait) error {
	var stderr string
	var err error
	if wait.Node == "" {
		// Go process tests have no Node: the same barrier in Go.
		if err = hookfixture.WaitQueue(wait.Directory); err != nil {
			stderr = err.Error()
		}
	} else {
		stderr, err = hookfixture.Flush(wait.Node, wait.Script, wait.Directory)
	}
	if err == nil {
		return nil
	}
	tail := []rune(stderr)
	stderr = string(tail[max(0, len(tail)-8192):])
	evidence := map[string]any{"error": stderr, "queueRows": pendingRows(wait.Directory)}
	logs, spawned := flusherLogs(wait.Directory)
	evidence["flusherLogs"], evidence["flusherSpawned"] = logs, spawned
	target := filepath.Join(wait.Directory, "hook-fixture-failure.json")
	staged := filepath.Join(wait.Directory, "hook-fixture-failure.pending")
	return errors.Join(fmt.Errorf("queued Stop readiness failed: %s", stderr), writeJSONWithRename(target, staged, evidence))
}

func pendingRows(directory string) any {
	dsn := url.URL{Scheme: "file", Path: filepath.Join(directory, "hook-writes.db"), RawQuery: "mode=ro"}
	database, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil
	}
	defer database.Close()
	var rows int64
	if err := database.QueryRow("SELECT count(*) FROM hook_writes").Scan(&rows); err != nil {
		return nil
	}
	return rows
}

func flusherLogs(directory string) ([]map[string]string, string) {
	entries, err := os.ReadDir(directory)
	logs := []map[string]string{}
	if err != nil {
		return logs, "unknown"
	}
	spawned := "not observed"
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, "hook-flush-") || !strings.HasSuffix(name, ".log") {
			continue
		}
		data, err := logTail(filepath.Join(directory, name))
		if err != nil {
			data = fmt.Sprintf("<unavailable: %v>", err)
		}
		for line := range strings.SplitSeq(data, "\n") {
			if strings.HasPrefix(line, "flusher_pid=") {
				spawned = "observed"
			}
		}
		logs = append(logs, map[string]string{"name": name, "stderrTail": data})
		if len(logs) == 4 {
			break
		}
	}
	return logs, spawned
}

func logTail(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	if _, err := file.Seek(max(0, info.Size()-8192), io.SeekStart); err != nil {
		return "", err
	}
	data, err := io.ReadAll(io.LimitReader(file, 8192))
	return strings.ToValidUTF8(string(data), "\uFFFD"), err
}

func paneBadge() (string, error) {
	pane, present := os.LookupEnv("TMUX_PANE")
	// Go process tests that assert no badge opt out, so no tmux read runs.
	if !present || os.Getenv("TMT_TEST_BADGE") == "off" {
		return "", nil
	}
	// The E2E harness supplies its own explicit socket, and its PATH wrapper
	// additionally refuses sockets outside the current private fixture.
	label := os.Getenv("TMT_E2E_SOCKET")
	callerSocket, _, _ := strings.Cut(os.Getenv("TMUX"), ",")
	root := os.Getenv("TMUX_TMPDIR")
	socket := filepath.Join(root, "tmux-"+strconv.Itoa(os.Getuid()), label)
	if !strings.HasPrefix(label, "tmt-e2e-") || filepath.Base(label) != label ||
		!filepath.IsAbs(root) || callerSocket != socket {
		return "", errors.New("badge requires the private E2E tmux socket")
	}
	privateRoot, rootErr := filepath.EvalSymlinks(root)
	socketDir, socketErr := filepath.EvalSymlinks(filepath.Dir(socket))
	if rootErr != nil || socketErr != nil || privateRoot == "/tmp" || privateRoot == "/private/tmp" ||
		!strings.HasPrefix(socketDir, privateRoot+string(filepath.Separator)) {
		return "", errors.New("badge refused a socket outside the private fixture")
	}
	cmd := exec.Command("tmux", "-u", "-S", socket, "show-options", "-p", "-qv", "-t", pane, "@tmt.badge")
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "TMUX=") && !strings.HasPrefix(v, "TMUX_PANE=") {
			cmd.Env = append(cmd.Env, v)
		}
	}
	data, err := cmd.Output()
	if _, spawnErr := childExit(err, cmd); spawnErr != nil {
		return "", spawnErr
	}
	return strings.TrimSpace(string(data)), nil
}
