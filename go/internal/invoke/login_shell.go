package invoke

import (
	"context"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"time"
	"unicode/utf8"
)

// LoginShell is the shell a new terminal opens: $SHELL, else the one of the
// user's account, else /bin/sh. A board that a service started has no $SHELL.
func LoginShell() string {
	if shell := Getenv("SHELL"); usableShell(shell) {
		return shell
	}
	if shell := accountShell(); usableShell(shell) {
		return shell
	}
	return "/bin/sh"
}

func usableShell(shell string) bool {
	if !filepath.IsAbs(shell) || !utf8.ValidString(shell) {
		return false
	}
	info, err := os.Stat(shell)
	return err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0
}

func accountShell() string {
	account, err := user.Current()
	if err != nil {
		return ""
	}
	if goruntime.GOOS == "darwin" {
		// macOS keeps its accounts in the directory service.
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		record, err := exec.CommandContext(ctx, "/usr/bin/dscl", ".", "-read", "/Users/"+account.Username, "UserShell").Output()
		if err != nil {
			return ""
		}
		_, shell, _ := strings.Cut(string(record), "UserShell:")
		return strings.TrimSpace(shell)
	}
	accounts, err := os.ReadFile("/etc/passwd")
	if err != nil {
		return ""
	}
	return passwdShell(string(accounts), account.Uid)
}

func passwdShell(accounts, uid string) string {
	for line := range strings.Lines(accounts) {
		if fields := strings.Split(strings.TrimSpace(line), ":"); len(fields) == 7 && fields[2] == uid {
			return fields[6]
		}
	}
	return ""
}
