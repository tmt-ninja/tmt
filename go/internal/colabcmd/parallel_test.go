package colabcmd

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// together runs eight commands at the same moment and returns their answers.
func (w *installation) together(t *testing.T, args func(n int) []string) []object {
	t.Helper()
	const commands = 8
	answers, failures := make([]object, commands), make([]string, commands)
	start := make(chan struct{})
	var done sync.WaitGroup
	for n := range commands {
		done.Go(func() {
			<-start
			out, stderr, err := w.run(filepath.Join(w.prefix, "bin", "tmt"), append(args(n), "--json")...)
			if err == nil {
				err = json.Unmarshal([]byte(out), &answers[n])
			}
			if err != nil {
				failures[n] = fmt.Sprintf("command %d: %v %.300s%.300s", n, err, stderr, out)
			}
		})
	}
	close(start)
	done.Wait()
	if failed := strings.Trim(strings.Join(failures, "\n"), "\n"); failed != "" {
		t.Error(failed)
	}
	return answers
}

// A squad's agents make pages and add blocks at the same moment. None of that
// depends on what another one does, so each command succeeds and does its work
// once (#8997).
func TestCommandsAtTheSameMomentAllSucceed(t *testing.T) {
	for name, serving := range map[string]bool{"Colab running": true, "Colab not running": false} {
		t.Run(name, func(t *testing.T) {
			w := newInstallation(t)
			w.install("1.0.0")
			out, _ := w.command("page", "create", "--title", "First", "--no-open", "--json")
			var first object
			if err := json.Unmarshal([]byte(out), &first); err != nil {
				t.Fatal(err)
			}
			if serving {
				w.start()
			}
			made := map[any]bool{first["pageId"]: true}
			for _, page := range w.together(t, func(n int) []string {
				return []string{"page", "create", "--title", fmt.Sprint("Page ", n), "--no-open"}
			}) {
				made[page["pageId"]] = true
			}
			var list struct{ Pages []object }
			out, _ = w.command("ls", "--json")
			if err := json.Unmarshal([]byte(out), &list); err != nil {
				t.Fatal(err)
			}
			if len(made) != 9 || len(list.Pages) != 9 {
				t.Errorf("%d pages were answered, %d exist", len(made), len(list.Pages))
			}
			id := first["pageId"].(string)
			w.together(t, func(n int) []string {
				return []string{"block", "insert", id, "--type", "paragraph", "--text", fmt.Sprintf("text-%d-", n)}
			})
			out, _ = w.command("block", "ls", id, "--json")
			for n := range 8 {
				if got := strings.Count(out, fmt.Sprintf("text-%d-", n)); got != 1 {
					t.Errorf("block %d is on the page %d times", n, got)
				}
			}
		})
	}
}
