package digestcmd

import (
	"os"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

func discoverCore() (string, *operationError) {
	path, err := invoke.InvokingTMT()
	if err != nil {
		return "", &operationError{"CORE_UNAVAILABLE", err.Error()}
	}
	self, err := os.Executable()
	if err != nil {
		return "", &operationError{"CORE_UNAVAILABLE", err.Error()}
	}
	selectedFile, selectedErr := os.Stat(path)
	selfFile, selfErr := os.Stat(self)
	selectedPath, selectedPathErr := filepath.EvalSymlinks(path)
	selfPath, selfPathErr := filepath.EvalSymlinks(self)
	if (selectedErr == nil && selfErr == nil && os.SameFile(selectedFile, selfFile)) ||
		(selectedPathErr == nil && selfPathErr == nil && selectedPath == selfPath) {
		return "", &operationError{"CORE_UNAVAILABLE", "TMT_EXECUTABLE selects Digest itself"}
	}
	return path, nil
}

func runOnline(selected options, stdout, stderr *os.File) int {
	if selected.route == globalRoute && (selected.operands[0] == "on" || selected.operands[0] == "off") &&
		(selected.has("max-wait") || selected.has("max-count")) {
		return writeFailure(selected, stdout, stderr, operationError{"DIGEST_SETTINGS_INVALID", "--max-wait and --max-count apply to auto only"})
	}
	path, failure := discoverCore()
	if failure != nil {
		return writeFailure(selected, stdout, stderr, *failure)
	}
	if selected.route == tickRoute && !selected.has("component-lease") {
		err := process.ReplaceWithExecutable(path, []string{"tick"}, os.Environ())
		return writeFailure(selected, stdout, stderr, operationError{"CORE_UNAVAILABLE", process.NativeFileErrorText(err)})
	}
	// Online commands are wired to their real owners in the following slices.
	return writeFailure(selected, stdout, stderr, operationError{"CORE_UNAVAILABLE", "Digest operation is not yet implemented in this build"})
}
