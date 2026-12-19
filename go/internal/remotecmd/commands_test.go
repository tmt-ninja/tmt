package remotecmd

import (
	"os"
	"strings"
	"testing"
)

func TestInvalidOptionsNeverDiscoverCore(t *testing.T) {
	for _, line := range []string{
		"backup", "backup objects", "backup objects --json", "backup objects --output file",
		"backup other --output file --json", "backup objects --output= --json", "backup objects --output a --output b --json",
		"backup objects --output a --json extra", "open --output a", "launch", "launch / --json", "open / /", "open --json --json", "restart --open",
		"diagnostics --since 0s", "diagnostics --since 25h", "diagnostics --since 18446744073709551615m",
		"settings open", "settings unknown on", "members rename alice", "members machines", "members remove-machine", "members revoke alice --grant-revision 1",
		"pair --hold", "pair --agents id", "pair --talk --agents", "pair --open --no-open", "approve", "cancel id id",
	} {
		t.Run(line, func(t *testing.T) {
			if _, err := parseCommand(strings.Fields(line)); err == nil {
				t.Fatal("accepted invalid command")
			}
		})
	}
}

func TestPairingExpiryBoundedAtCandidateTime(t *testing.T) {
	for _, bad := range []string{"", "0s", "01m", "-1h", "1w", "18446744073709551615d"} {
		if _, err := expiry(bad, 0); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if _, err := expiry("1s", 1<<53-1000); err == nil {
		t.Error("accepted unsafe timestamp")
	}
	for raw, ms := range map[string]uint64{"1s": 1000, "2m": 120000, "1h": 3600000, "7d": 604800000} {
		got, err := expiry(raw, 123)
		if err != nil || got == nil || *got != ms+123 {
			t.Errorf("%s: %v %v", raw, got, err)
		}
	}
}

func TestRemoteOptionDiagnostics(t *testing.T) {
	for _, tc := range []struct{ args, reason, usage string }{
		{"pair --bogus", "unexpected argument '--bogus' found", "pair [OPTIONS]"},
		{"serve --bad", "unexpected argument '--bad' found", "serve [OPTIONS]"},
		{"status --bogus", "unexpected argument '--bogus' found", "status [OPTIONS]"},
		{"pair --agents foo", "required arguments were not provided:\n  --talk", "pair --talk --agents <agents>..."},
		{"pair --hold", "required arguments were not provided:\n  --talk", "pair --talk --hold"},
		{"pair --open --no-open", "the argument '--open' cannot be used with '--no-open'", "pair --open"},
		{"status --machine", "required arguments were not provided:\n  --json", "status --json --machine"},
		{"serve --port xxx", "invalid value 'xxx' for '--port <port>': invalid digit found in string", ""},
		{"serve --port 65536", "invalid value '65536' for '--port <port>': 65536 is not in 0..=65535", ""},
	} {
		t.Run(tc.args, func(t *testing.T) {
			f, err := os.CreateTemp(t.TempDir(), "stderr")
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			out, err := os.CreateTemp(t.TempDir(), "stdout")
			if err != nil {
				t.Fatal(err)
			}
			defer out.Close()
			status := Run(strings.Fields(tc.args), out, f)
			if info, err := out.Stat(); err != nil || info.Size() != 0 {
				t.Fatalf("unexpected stdout: %v %v", info, err)
			}
			b, err := os.ReadFile(f.Name())
			if err != nil || status != 1 || !strings.Contains(string(b), tc.reason) || tc.usage != "" && !strings.Contains(string(b), "Usage: tmt remote "+tc.usage) {
				t.Fatalf("status %d: %s (%v)", status, b, err)
			}
		})
	}
}
