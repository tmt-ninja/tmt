package api

import (
	"reflect"

	"encoding/json"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"os"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

// Native's limits operation captures ProviderEnvironment (api/consumption.rs
// limits :166-171), whose home is env::home_dir of the process: the
// account's entry when HOME is unset or empty
// (skill_installation/providers.rs :29-47). It is unavailable only when no
// home can be found at all. Without HOME Go answered API_UNAVAILABLE.
func TestConsumptionLimitsReadBelowTheProcessHomeWithoutHOME(t *testing.T) {
	// The home these sites ask is the one owner of Rust's env::home_dir;
	// the rest of the row stands in for the account's entry, which a
	// guarded test may not read.
	if reflect.ValueOf(limitsProcessHome).Pointer() != reflect.ValueOf(invoke.HomeDir).Pointer() {
		t.Error("the process home is not invoke.HomeDir")
	}
	account := t.TempDir()
	previous := limitsProcessHome
	t.Cleanup(func() { limitsProcessHome = previous })
	asked := 0
	limitsProcessHome = func() (string, error) {
		asked++
		return account, nil
	}
	for name, unset := range map[string]bool{"HOME unset": true, "HOME empty": false} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("HOME", "")
			if unset {
				os.Unsetenv("HOME")
			}
			t.Setenv("CLAUDE_CONFIG_DIR", "")
			os.Unsetenv("CLAUDE_CONFIG_DIR")
			asked = 0
			document, fault := consumptionLimitsDocument(home.Root{Dir: t.TempDir()}, 7)
			if fault != nil || asked != 1 {
				t.Fatalf("limits = %+v, fault %+v, the process home asked %d times; want a document and one ask", document, fault, asked)
			}
			body, err := json.Marshal(document)
			if err != nil || string(body) != `{"observedAtMs":7,"accounts":[]}` {
				t.Fatalf("limits document = %s, %v", body, err)
			}
		})
	}
}
