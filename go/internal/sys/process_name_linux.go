package sys

import (
	"os"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ProcessName reads a kernel display name, never proof of process identity.
func ProcessName(pid int) string {
	if pid <= 0 {
		return ""
	}
	name, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/comm")
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(string(name), "\n")
}

// ProcessExecutable returns the exact kernel image path for one process.
func ProcessExecutable(pid int) string {
	if pid <= 0 {
		return ""
	}
	path, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/exe")
	if err != nil || !strings.HasPrefix(path, "/") || strings.HasSuffix(path, " (deleted)") || !utf8.ValidString(path) {
		return ""
	}
	return path
}
