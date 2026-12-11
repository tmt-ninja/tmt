//go:build darwin || linux

package runtime

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/nativegolden"
)

const presenceSession = "11111111-1111-4111-8111-111111111111"

func TestSessionPresenceUsesOnlyExactProviderNames(t *testing.T) {
	home := t.TempDir()
	claude := filepath.Join(home, "claude", "projects", "project")
	codex := filepath.Join(home, ".codex", "sessions", "2026", "10", "23")
	archive := filepath.Join(home, ".codex", "archived_sessions")
	values := map[string]string{"HOME": home, "CLAUDE_CONFIG_DIR": filepath.Join(home, "claude")}
	probe := func(driver core.DriverName, expected SessionPresence) {
		t.Helper()
		got := ProbeSessionPresence(t.Context(), driver, presenceSession, func(key string) (string, bool) {
			value, ok := values[key]
			return value, ok
		})
		if got != expected {
			t.Fatalf("%s presence = %v, want %v", driver, got, expected)
		}
	}
	probe(core.DriverClaude, SessionUnknown)
	probe(core.DriverCodex, SessionUnknown)
	for _, dir := range []string{claude, codex, archive} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	plain := presenceSession + ".jsonl"
	rollout := "rollout-2026-10-23T00-00-00-" + plain
	presenceFixtureWrite(t, filepath.Join(claude, rollout))
	presenceFixtureWrite(t, filepath.Join(codex, plain))
	probe(core.DriverClaude, SessionMissing)
	probe(core.DriverCodex, SessionMissing)
	presenceFixtureWrite(t, filepath.Join(claude, plain))
	presenceFixtureWrite(t, filepath.Join(archive, rollout))
	probe(core.DriverClaude, SessionPresent)
	probe(core.DriverCodex, SessionUnknown)
	presenceFixtureWrite(t, filepath.Join(codex, rollout))
	probe(core.DriverCodex, SessionPresent)
	probe(core.DriverGemini, SessionUnknown)
}

func TestSessionPresenceDistinguishesUntrustedEntriesAndBounds(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "project")
	if err := os.Mkdir(project, 0700); err != nil {
		t.Fatal(err)
	}
	const name = presenceSession + ".jsonl"
	outside := filepath.Join(t.TempDir(), name)
	presenceFixtureWrite(t, outside)
	target := filepath.Join(project, name)
	if err := os.Symlink(outside, target); err != nil {
		t.Fatal(err)
	}
	probe := func(ctx context.Context, limit int, expected SessionPresence) {
		t.Helper()
		if got := probeSessionTree(ctx, root, 1, limit, func(file string) bool { return file == name }); got != expected {
			t.Fatalf("presence = %v, want %v", got, expected)
		}
	}
	probe(t.Context(), sessionPresenceEntries, SessionUnreadable)
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(root, "linked")
	if err := os.Symlink(filepath.Dir(outside), linked); err != nil {
		t.Fatal(err)
	}
	probe(t.Context(), sessionPresenceEntries, SessionUnknown)
	if err := os.Remove(linked); err != nil {
		t.Fatal(err)
	}
	presenceFixtureWrite(t, target)
	probe(t.Context(), 1, SessionUnknown)
	probe(t.Context(), 2, SessionPresent)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	probe(ctx, sessionPresenceEntries, SessionUnknown)
}

func presenceFixtureWrite(t *testing.T, path string) {
	t.Helper()
	// Deliberately not JSONL. The probe only checks the file admission.
	if err := os.WriteFile(path, []byte("metadata-only fixture"), 0600); err != nil {
		t.Fatal(err)
	}
}

// Native drivers/pi.rs session_presence: agent_dir resolution (default, "~",
// "~/x", explicit), find_session_file (one project level, regular
// *_<session>.jsonl) and a missing root as Missing.
func TestPiSessionPresenceMatchesNative(t *testing.T) {
	home := t.TempDir()
	probe := func(configured *string) SessionPresence {
		t.Helper()
		return ProbeSessionPresence(t.Context(), "pi", presenceSession, func(key string) (string, bool) {
			switch {
			case key == "HOME":
				return home, true
			case key == "PI_CODING_AGENT_DIR" && configured != nil:
				return *configured, true
			}
			return "", false
		})
	}
	transcript := "2026-01-01T00-00-00-000Z_" + presenceSession + ".jsonl"
	for _, tc := range []struct {
		name       string
		configured *string
		agent      string
	}{
		{"default", nil, filepath.Join(home, ".pi", "agent")},
		{"tilde", new("~"), home},
		{"tilde path", new("~/pi-agent"), filepath.Join(home, "pi-agent")},
		{"explicit", new(filepath.Join(home, "explicit")), filepath.Join(home, "explicit")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sessions := filepath.Join(tc.agent, "sessions")
			if got := probe(tc.configured); got != SessionMissing {
				t.Fatalf("missing root = %v", got)
			}
			project := filepath.Join(sessions, "--project--")
			if err := os.MkdirAll(project, 0700); err != nil {
				t.Fatal(err)
			}
			// Only one project level, an exact suffix and a regular file count.
			presenceFixtureWrite(t, filepath.Join(sessions, transcript))
			presenceFixtureWrite(t, filepath.Join(project, presenceSession+".jsonl"))
			if err := os.Symlink(filepath.Join(sessions, transcript), filepath.Join(project, "link_"+presenceSession+".jsonl")); err != nil {
				t.Fatal(err)
			}
			if got := probe(tc.configured); got != SessionMissing {
				t.Fatalf("near misses = %v", got)
			}
			presenceFixtureWrite(t, filepath.Join(project, transcript))
			if got := probe(tc.configured); got != SessionPresent {
				t.Fatalf("exact transcript = %v", got)
			}
			if err := os.RemoveAll(sessions); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// The optional peer invokes RuntimeRegistry::session_presence, which calls
// agy.rs::session_presence and probe_exact on the same private filesystem.
func TestAgySessionPresenceMatchesNative(t *testing.T) {
	world := t.TempDir()
	t.Chdir(world)
	// Native's side is recorded (nativegolden): the peer links agy.rs.
	oracle := nativegolden.Peer(t, "TMT_GO_AGY_PRESENCE_ORACLE")
	const fallback = ".gemini/antigravity-cli"
	for _, tc := range []struct {
		name, configured, shape string
		want                    SessionPresence
	}{
		{name: "home fallback", shape: "regular", want: SessionPresent},
		{name: "empty configuration", configured: "", shape: "regular", want: SessionPresent},
		{name: "absolute configuration", configured: "absolute", shape: "regular", want: SessionPresent},
		{name: "relative configuration", configured: "relative", shape: "regular", want: SessionPresent},
		{name: "missing brain", want: SessionUnknown},
		{name: "missing session", shape: "brain", want: SessionMissing},
		{name: "missing leaf", shape: "logs", want: SessionMissing},
		{name: "directory leaf", shape: "leaf directory", want: SessionUnreadable},
		{name: "leaf symlink", shape: "leaf link", want: SessionUnreadable},
		{name: "session symlink", shape: "session link", want: SessionUnknown},
		{name: "brain symlink", shape: "brain link", want: SessionPresent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			configured := tc.configured
			if configured == "absolute" {
				configured = filepath.Join(home, "explicit")
			}
			appData := configured
			if appData == "" {
				appData = filepath.Join(home, fallback)
			}
			brain := filepath.Join(appData, "brain")
			logs := filepath.Join(brain, presenceSession, ".system_generated", "logs")
			leaf := filepath.Join(logs, "transcript.jsonl")
			mkdir := func(dir string) {
				t.Helper()
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			link := func(target, path string) {
				t.Helper()
				if err := os.Symlink(target, path); err != nil {
					t.Fatal(err)
				}
			}
			switch tc.shape {
			case "regular":
				mkdir(logs)
				presenceFixtureWrite(t, leaf)
			case "brain":
				mkdir(brain)
			case "logs":
				mkdir(logs)
				presenceFixtureWrite(t, filepath.Join(logs, "not-the-transcript.jsonl"))
			case "leaf directory":
				mkdir(leaf)
			case "leaf link":
				mkdir(logs)
				target := filepath.Join(home, "other.jsonl")
				presenceFixtureWrite(t, target)
				link(target, leaf)
			case "session link":
				other := t.TempDir()
				mkdir(filepath.Join(other, ".system_generated", "logs"))
				presenceFixtureWrite(t, filepath.Join(other, ".system_generated", "logs", "transcript.jsonl"))
				mkdir(brain)
				link(other, filepath.Join(brain, presenceSession))
			case "brain link":
				other := t.TempDir()
				mkdir(filepath.Join(other, presenceSession, ".system_generated", "logs"))
				presenceFixtureWrite(t, filepath.Join(other, presenceSession, ".system_generated", "logs", "transcript.jsonl"))
				mkdir(appData)
				link(other, brain)
			}
			lookup := func(key string) (string, bool) {
				switch key {
				case "HOME":
					return home, true
				case "ANTIGRAVITY_APP_DATA_DIR":
					return configured, tc.name != "home fallback"
				default:
					return "", false
				}
			}
			if got := ProbeSessionPresence(t.Context(), "agy", presenceSession, lookup); got != tc.want {
				t.Fatalf("Agy presence = %v, want %v", got, tc.want)
			}
			canceled, cancel := context.WithCancel(t.Context())
			cancel()
			if got := ProbeSessionPresence(canceled, "agy", presenceSession, lookup); got != SessionUnknown {
				t.Fatalf("canceled Agy presence = %v, want unknown", got)
			}
			if got := ProbeSessionPresence(t.Context(), "agy", "../other", lookup); got != SessionUnknown {
				t.Fatalf("invalid Agy session = %v, want unknown", got)
			}
			t.Run("native", func(t *testing.T) {
				if !flavor.NativeCompatible {
					t.Skip("native's recorded side is the nativecompat build's")
				}
				want := [...]string{"Unknown", "Present", "Missing", "Unreadable"}[tc.want]
				got := nativegolden.Bytes(t, "presence", nil, func() []byte {
					result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
						Path: oracle, Args: []string{presenceSession, configured}, Dir: world,
						Env: []string{"HOME=" + home, "XDG_CONFIG_HOME=" + home,
							flavor.EnvHome + "=" + filepath.Join(home, "state")},
						Timeout: 3 * time.Second, MaxOut: 4096,
					})
					if err != nil || result.ExitCode != 0 {
						t.Fatalf("native presence = %+v (%v)", result, err)
					}
					return result.Stdout
				})
				if strings.TrimSpace(string(got)) != want {
					t.Fatalf("native presence = %q, want %s", got, want)
				}
			})
		})
	}
}
