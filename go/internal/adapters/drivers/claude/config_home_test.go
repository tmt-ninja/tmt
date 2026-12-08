package claude

import (
	"errors"
	"testing"
)

// Native finds Claude's files below ProviderEnvironment's home
// (drivers/claude.rs config_root :337-342, allowance.rs config_path
// :92-97): a HOME override that is not empty, else the process's
// env::home_dir, which is the account's entry when HOME is unset or empty
// (skill_installation/providers.rs :30-47, :74). A prepared environment
// without HOME is therefore not a refusal.
func TestClaudeConfigRootFallsBackToTheProcessHome(t *testing.T) {
	asked := 0
	previous := claudeProcessHome
	t.Cleanup(func() { claudeProcessHome = previous })
	claudeProcessHome = func() (string, error) {
		asked++
		return "/home/account", nil
	}
	for name, tc := range map[string]struct {
		env   []string
		want  string
		asked int
	}{
		"HOME set":              {[]string{"HOME=/home/set"}, "/home/set/.claude", 0},
		"HOME unset":            {[]string{"PATH=/bin"}, "/home/account/.claude", 1},
		"HOME empty":            {[]string{"HOME="}, "/home/account/.claude", 1},
		"config dir, no HOME":   {[]string{"CLAUDE_CONFIG_DIR=/etc/claude"}, "/etc/claude", 0},
		"empty config dir":      {[]string{"CLAUDE_CONFIG_DIR=", "HOME=/home/set"}, "/home/set/.claude", 0},
		"relative config dir":   {[]string{"CLAUDE_CONFIG_DIR=cfg"}, "/work/cfg", 0},
		"empty config, no HOME": {[]string{"CLAUDE_CONFIG_DIR="}, "/home/account/.claude", 1},
	} {
		asked = 0
		plan := digestLaunchSettings{dir: "/work", env: tc.env}
		got, err := plan.configRoot()
		if err != nil || got != tc.want || asked != tc.asked {
			t.Errorf("%s: config root %q, %v, the process home asked %d times; want %q and %d", name, got, err, asked, tc.want, tc.asked)
		}
		home, err := plan.home()
		if wantHome := map[bool]string{true: "/home/account", false: "/home/set"}[tc.asked == 1]; tc.want != "/etc/claude" && tc.want != "/work/cfg" && (err != nil || home != wantHome) {
			t.Errorf("%s: home %q, %v; want %q", name, home, err, wantHome)
		}
	}
	// Go-only guard, kept: a home that is not absolute is refused, and so
	// is a process home that cannot be found.
	claudeProcessHome = func() (string, error) { return "", errors.New("no account entry") }
	for name, env := range map[string][]string{"relative HOME": {"HOME=relative"}, "no home at all": {"PATH=/bin"}} {
		plan := digestLaunchSettings{dir: "/work", env: env}
		if got, err := plan.configRoot(); err == nil {
			t.Errorf("%s: config root %q, want a refusal", name, got)
		}
	}
}
