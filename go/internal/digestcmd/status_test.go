package digestcmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest/settings"
)

func TestStatusSeparatesUnknownStatsAndKnownAutoCap(t *testing.T) {
	id := "10000000-0000-4000-8000-000000000001"
	name := "worker"
	path := filepath.Join(t.TempDir(), "digest.toml")
	configText := "default = '5m'\n[members." + id + "]\nmode = 'auto'\nmaxCount = 3\n"
	if err := os.WriteFile(path, []byte(configText), 0600); err != nil {
		t.Fatal(err)
	}
	config, failure := settings.LoadForTick(path)
	if failure != nil {
		t.Fatal(failure.Message)
	}
	identity := statusIdentity{ID: id, Name: &name}
	unknown := computeStatusRow(config, identity, nil, 1000)
	if unknown.Held != nil || unknown.TimeToSend != nil || len(unknown.Labels) != 2 || unknown.Labels[1].Text != "Unknown" {
		t.Fatalf("unknown stats became known: %+v", unknown)
	}
	var stats tickDocument
	if err := json.Unmarshal([]byte(`{"heldCount":3,"observedAtMs":1000,"oldestHeldAgeMs":null}`), &stats); err != nil {
		t.Fatal(err)
	}
	capped := computeStatusRow(config, identity, stats, 1000)
	if capped.Held == nil || *capped.Held != 3 || capped.Next != nil || capped.TimeToSend == nil ||
		*capped.TimeToSend != 0 || len(capped.Labels) != 3 || capped.Labels[2].Text != "Due now" {
		t.Fatalf("exact auto cap reported the wrong deadline: %+v", capped)
	}
}
