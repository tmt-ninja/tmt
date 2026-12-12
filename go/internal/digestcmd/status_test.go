package digestcmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest/settings"
)

func TestDigestStatusWarnsOnlyAfterThreeMissedMinutes(t *testing.T) {
	doc := statusDocument{Global: statusGlobal{Enabled: true}, Tick: statusTick{Last: new(uint64(60000))}}
	for _, tc := range []struct {
		at   uint64
		warn bool
	}{{59000, false}, {240000, false}, {240001, true}, {8 * 60 * minuteMillis, true}} {
		doc.Observed = tc.at
		var output bytes.Buffer
		doc.warnStalledTick(&output)
		if bytes.Contains(output.Bytes(), []byte("tmt tick status --json")) != tc.warn {
			t.Fatalf("at %d: %s", tc.at, output.String())
		}
	}
	doc.Tick.Last = nil
	var output bytes.Buffer
	doc.warnStalledTick(&output)
	if output.Len() != 0 {
		t.Fatal("first use reported a stalled clock")
	}
	doc.Members = []statusMember{{Held: new(uint64(1)), Age: new(uint64(3*minuteMillis + 1))}}
	doc.warnStalledTick(&output)
	if !bytes.Contains(output.Bytes(), []byte("no tick record")) {
		t.Fatal("silent backlog without a heartbeat")
	}
}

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
