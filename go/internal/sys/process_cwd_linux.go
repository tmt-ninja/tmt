package sys

import (
	"os"
	"strconv"
	"strings"
)

func readProcessCwd(pid int) (string, bool) {
	path, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/cwd")
	if err != nil || strings.HasSuffix(path, " (deleted)") {
		return "", false
	}
	return admitProcessCwd(path)
}
