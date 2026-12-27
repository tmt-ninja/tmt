// Package turn drives one provider process through real CLI callbacks.
package turn

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

func Run(dir, binary string) error {
	provider := filepath.Base(os.Args[0])
	if !filepath.IsAbs(dir) || !filepath.IsAbs(os.Getenv(flavor.EnvHome)) || !filepath.IsAbs(binary) || filepath.Base(binary) != flavor.Binary {
		return fmt.Errorf("private test roots required")
	}
	marker := map[string]string{"claude": "CLAUDE_CODE_SESSION_ID", "codex": "CODEX_THREAD_ID", "agy": "ANTIGRAVITY_CONVERSATION_ID"}[provider]
	if marker == "" {
		return fmt.Errorf("unexpected provider")
	}
	input := bufio.NewScanner(os.Stdin)
	for input.Scan() {
		step := input.Text()
		// A notice that TMT types is input like any other prompt, not a stage.
		if strings.HasPrefix(step, "▚ TMT") {
			continue
		}
		switch step {
		case "exit":
			return nil
		case "crash":
			os.Exit(17)
		case "start", "switch", "prompt", "late-stop", "stop", "digest-stop", "rebind":
		default:
			return fmt.Errorf("unexpected stage %q", step)
		}
		data, err := os.ReadFile(filepath.Join(dir, step))
		if err != nil {
			return err
		}
		actions := [][]string{{"__hook", provider}}
		if step == "digest-stop" {
			actions = [][]string{{"__digest-hook", provider, "--discover-launch"}}
		}
		if step == "rebind" {
			actions = [][]string{{"unbind", "--json"}, {"name", "Worker", "--json"}}
		}
		var result []byte
		for _, args := range actions {
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			cmd := exec.CommandContext(ctx, binary, args...)
			cmd.Stdin = bytes.NewReader(data)
			cmd.Env = append(os.Environ(), fmt.Sprintf("CLAUDE_PID=%d", os.Getpid()), marker+"=55555555-5555-4555-8555-555555555555")
			out, err := cmd.CombinedOutput()
			if step == "digest-stop" {
				result = out
			}
			cancel()
			if err != nil {
				result = fmt.Appendf(nil, "%v: %s", err, out)
				break
			}
		}
		file := filepath.Join(dir, step+".done")
		if err := os.WriteFile(file+".tmp", result, 0600); err != nil {
			return err
		}
		if err := os.Rename(file+".tmp", file); err != nil {
			return err
		}
	}
	return input.Err()
}
