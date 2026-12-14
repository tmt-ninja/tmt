package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestObserveLifecycleFollowsOnlyTheMarkedUserInOrder(t *testing.T) {
	const events = `{"version":1,"events":[
		{"kind":"identity.renamed","identityId":"` + staleLead + `"},
		{"kind":"identity.renamed","identityId":"` + staleMember + `"}]}`
	for _, tc := range []struct {
		name, mark, current string
		status              int
		want                string
	}{
		{"former name gone", "true", "gone", 0, "lead\nset new-name\nmember\n"},
		{"current name resolves", "true", "other", 0, "lead\nmember\n"},
		{"already current", "true", "new-name", 0, "lead\nmember\n"},
		{"unmarked", "false", "gone", 0, "lead\nmember\n"},
		{"lookup failed", "true", "failed", 1, "lead\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log := filepath.Join(t.TempDir(), "calls")
			t.Setenv("CALLS", log)
			t.Setenv("MARK", tc.mark)
			t.Setenv("CURRENT", tc.current)
			core := fakeTMT(t, `case "$*" in
  "identity show `+staleLead+` --json")
    echo lead >> "$CALLS"
    echo '{"identity":{"id":"`+staleLead+`","name":"new-name"}}';;
  "identity meta list --identity `+staleLead+` --json") printf '{"metadata":{"user":"%s"}}' "$MARK";;
  "config show --json") printf '{"resolved":{"user":{"name":"%s"}}}' "$CURRENT";;
  "identity show gone --json") echo '{"error":{"code":"NAME_NOT_FOUND","message":"gone"}}'; exit 3;;
  "identity show other --json") echo '{"identity":{"id":"`+staleMember+`","name":"other"}}';;
  "identity show failed --json") echo '{"error":{"code":"API_UNAVAILABLE","message":"failed"}}'; exit 1;;
  "config set user.name new-name --global --json") echo "set $4" >> "$CALLS"; echo '{}';;
  "identity show `+staleMember+` --json")
    echo member >> "$CALLS"
    echo '{"error":{"code":"NAME_NOT_FOUND","message":"retired"}}'; exit 3;;
  *) exit 9;;
esac`)
			t.Setenv("TMT_EXECUTABLE", core.Executable())
			status := ObserveLifecycle(strings.NewReader(events))
			calls, err := os.ReadFile(log)
			if status != tc.status || err != nil || string(calls) != tc.want {
				t.Fatalf("exit %d, calls %q, %v", status, calls, err)
			}
		})
	}
}
