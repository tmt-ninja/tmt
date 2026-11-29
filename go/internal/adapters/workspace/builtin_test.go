package workspace

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

func TestWorkspaceBuiltinCodecAndGenerationInventory(t *testing.T) {
	wire := []byte(`{"version":1,"host":"pty","capturedAtMs":7,"members":[{"cwd":null,"identity":{"id":"same","name":"Worker","lifetime":"saved","binding":"first","harness":null,"session":null,"mode":null,"channel":false}},{"cwd":"/tmp/private","identity":{"id":"same","name":"Worker","lifetime":"saved","binding":"second","harness":"codex","session":null,"mode":null,"channel":null}}]}`)
	snapshot, err := DecodeBuiltin(wire)
	if err != nil || snapshot.agents() != 1 || len(snapshot.Members) != 2 {
		t.Fatalf("built-in fixture = %+v, %v", snapshot, err)
	}
	encoded, err := EncodeBuiltin(snapshot)
	if err != nil || !bytes.Equal(wire, encoded) {
		t.Fatalf("native wire round trip = %s, %v", encoded, err)
	}
	snapshot.Members[1].Identity.Binding = "first"
	if _, err := EncodeBuiltin(snapshot); err == nil {
		t.Fatal("accepted second member with the same binding")
	}

	root := home.Root{Dir: t.TempDir()}
	store := filepath.Join(root.Dir, "workspace", "pty")
	if err := os.MkdirAll(store, 0700); err != nil {
		t.Fatal(err)
	}
	digest := digestHex(wire)
	id := "g:" + digest
	if err := os.WriteFile(filepath.Join(store, "auto-"+digest+".json"), wire, 0600); err != nil {
		t.Fatal(err)
	}
	index := func(agents int) []byte {
		return fmt.Appendf(nil, `{"version":1,"protected":%q,"entries":[{"id":%q,"capturedAtMs":7,"panes":2,"agents":%d,"shrink":false}]}`, id, id, agents)
	}
	path := filepath.Join(store, "generations.json")
	if err := os.WriteFile(path, index(1), 0600); err != nil {
		t.Fatal(err)
	}
	rows, err := InventoryBuiltin(root)
	if err != nil || len(rows) != 1 || rows[0].Generation == nil || *rows[0].Generation != id ||
		!rows[0].Protected || rows[0].Panes != 2 || rows[0].Agents != 1 {
		t.Fatalf("built-in inventory = %+v, %v", rows, err)
	}
	if err := os.WriteFile(path, index(2), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := InventoryBuiltin(root); err == nil {
		t.Fatal("accepted generation with mismatched distinct-member count")
	}
}
