package colabdecoder

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// Every child of the fixture notes when it starts and when it ends, and stays
// until the test opens the gate.
func TestOnlyTwoChildrenRunAtATime(t *testing.T) {
	dir := t.TempDir()
	log, gate := filepath.Join(dir, "log"), filepath.Join(dir, "gate")
	fixture := newChildFixture(t, "echo start >> "+shellQuote(log)+"\nwhile [ ! -e "+shellQuote(gate)+" ]; do /bin/sleep 0.01; done\necho end >> "+shellQuote(log)+"\nexit 1")
	owner, err := NewOwner(fixture.program)
	if err != nil {
		t.Fatal(err)
	}
	if err = owner.SetDeadline(time.Minute); err != nil {
		t.Fatal(err)
	}
	lines := func() []string {
		raw, _ := os.ReadFile(log)
		return strings.Fields(string(raw))
	}
	var callers sync.WaitGroup
	for n := range 5 {
		callers.Go(func() {
			// Five different reads: the same one would share a child.
			if _, err := owner.Decode(Batch{Namespace: "content", Baseline: []byte{byte(n)}}, nil); !errors.Is(err, ErrRejected) {
				t.Errorf("the child's exit became %v", err)
			}
		})
	}
	for deadline := time.Now().Add(30 * time.Second); len(lines()) < Children && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond) // a third child would have started by now
	if got := lines(); len(got) != Children {
		t.Errorf("%d children at once, want %d", len(got), Children)
	}
	if err = os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	callers.Wait()
	running, most := 0, 0
	for _, line := range lines() {
		if running++; line == "end" {
			running -= 2
		}
		most = max(most, running)
	}
	if most != Children || running != 0 || len(lines()) != 10 {
		t.Errorf("at most %d children at once, %d left: %v", most, running, lines())
	}
}
