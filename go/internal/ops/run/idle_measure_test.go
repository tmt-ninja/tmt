package run

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ops"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// TestIdleBoardMeasure runs the board on a private PTY against a fake Core
// whose answers never change, leaves it idle for TMT_OPS_IDLE_MEASURE
// seconds and logs the full and pulse frames the loop painted (#7784). After
// a 3 s warm-up, while every read hears what it heard before, no lane result
// may paint a frame: only clock deadlines and pulses may. It runs only when
// that variable is set: it takes real seconds.
func TestIdleBoardMeasure(t *testing.T) {
	seconds, err := strconv.Atoi(os.Getenv("TMT_OPS_IDLE_MEASURE"))
	if err != nil || seconds <= 0 {
		t.Skip("set TMT_OPS_IDLE_MEASURE to the idle seconds to measure")
	}
	t.Setenv("TERM", "xterm-256color")
	root := fakeBoardCore(t)
	timing := filepath.Join(root, "timing")
	t.Setenv("TMT_OPS_TIMING_TRACE", timing)
	master, slave, err := sys.OpenPTY(120, 36)
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	defer slave.Close()
	status := make(chan int, 1)
	go func() {
		status <- Main([]string{"tmt-ops", "ui"}, ops.Streams{Stdin: slave, Stdout: slave, Stderr: slave})
	}()
	go func() {
		buffer := make([]byte, 65536)
		for {
			if _, err := master.Read(buffer); err != nil {
				return
			}
		}
	}()
	// Idle: no input until the measured time is over.
	time.Sleep(time.Duration(seconds) * time.Second)
	if _, err := master.Write([]byte("q")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-status:
	case <-time.After(10 * time.Second):
		t.Fatal("q did not leave the board")
	}
	data, err := os.ReadFile(timing)
	if err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	for decoder.More() {
		var row map[string]any
		if decoder.Decode(&row) != nil {
			break
		}
		if row["event"] == "loop" {
			t.Logf("idle %ds: %v full frames %v, %v pulse frames over %v ms", seconds, row["draws"], row["causes"], row["pulses"], int64(row["elapsed_us"].(float64))/1000)
			var late []float64
			for _, at := range row["lane_ms"].([]any) {
				if ms := at.(float64); ms >= 3000 {
					late = append(late, ms)
				}
			}
			if len(late) != 0 {
				t.Fatalf("unchanged reads painted %d frames after the warm-up, at %v ms", len(late), late)
			}
			return
		}
	}
	t.Fatal("no loop record")
}

// fakeBoardCore installs a fake Core whose answers never change: one squad
// with one working member. It returns the directory it lives in.
func fakeBoardCore(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	const room, member = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	roomDoc := `{"id":"` + room + `","name":"squad-product","revision":2,"retired":false,"memberIds":["` + member + `"]}`
	identity := `{"id":"` + member + `","name":"worker","lifetime":"saved","presence":"active","state":"working"}`
	config := `{"paths":{"global":"` + filepath.Join(root, "config.toml") + `"}}`
	script := "#!/bin/sh\ncase \"$1\" in\n" +
		"config) printf '%s\\n' '" + config + "' ;;\n" +
		"room) printf '%s\\n' '{\"rooms\":[" + roomDoc + "]}' ;;\n" +
		"ls) printf '%s\\n' '{\"identities\":[" + identity + "]}' ;;\n" +
		"api) while read -r request || [ -n \"$request\" ]; do case \"$request\" in\n" +
		"  *board.config*) printf '%s\\n' '" + config + "' ;;\n" +
		"  *board.members*) printf '%s\\n' '{\"identities\":[" + identity + "]}' ;;\n" +
		"  *rooms.roster*) printf '%s\\n' '{\"room\":" + roomDoc + ",\"members\":[{\"id\":\"" + member + "\",\"name\":\"worker\",\"lifetime\":\"saved\",\"status\":null,\"metadata\":{}}]}' ;;\n" +
		"  *) printf '%s\\n' '{\"identityId\":\"33333333-3333-4333-8333-333333333333\",\"name\":\"Owner\"}' ;;\n" +
		"  esac; done ;;\n" +
		"*) printf '%s\\n' '{}' ;;\nesac\n"
	if err := os.WriteFile(filepath.Join(root, "ops.toml"), []byte("[hosted]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(root, "tmt")
	if err := os.WriteFile(executable, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMT_EXECUTABLE", executable)
	return root
}
