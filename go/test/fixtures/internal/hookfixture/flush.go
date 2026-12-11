// Package hookfixture shares the private hook-flush barrier between fixtures.
package hookfixture

import (
	"bytes"
	"os/exec"
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
)

func QueueVersion() string {
	return strconv.Itoa(storage.HookQueueSchemaVersion)
}

func Flush(node, script, directory string) (string, error) {
	cmd := exec.Command(node, script, directory, QueueVersion())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	if cmd.ProcessState == nil && err != nil {
		return err.Error(), err
	}
	return stderr.String(), err
}
