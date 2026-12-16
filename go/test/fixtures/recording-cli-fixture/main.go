// Command recording-cli-fixture records the first two arguments of a synthetic
// extension upgrade and replaces itself with the archive's selected CLI.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
)

func main() {
	if err := record(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func record(args []string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(filepath.Dir(exe), "NATIVE-INSTALL.md"))
	if err != nil {
		return err
	}
	var config map[string]any
	if err = json.Unmarshal(data, &config); err != nil {
		return err
	}
	for _, key := range []string{"executable", "log"} {
		value, ok := config[key].(string)
		if !ok {
			return fmt.Errorf("Missing recording fixture %s", key)
		}
		if !filepath.IsAbs(value) {
			return fmt.Errorf("Fixture %s must be absolute", key)
		}
	}
	log, err := os.OpenFile(config["log"].(string), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0666)
	if err != nil {
		return err
	}
	var pair [2]string
	copy(pair[:], args)
	_, err = fmt.Fprintln(log, pair[0], pair[1])
	closeErr := log.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return process.ReplaceWithExecutable(config["executable"].(string), args, os.Environ())
}
