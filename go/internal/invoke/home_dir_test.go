package invoke

import (
	"errors"
	"testing"
)

// std::env::home_dir on Unix: `var_os("HOME").filter(|s| !s.is_empty())
// .or_else(fallback)`.
func TestHomeDirTreatsAnEmptyHomeAsUnset(t *testing.T) {
	noAccount := errors.New("no account entry")
	for _, row := range []struct {
		name          string
		home          string
		present       bool
		account       string
		want          string
		wantNoAccount bool
	}{
		{name: "present", home: "/fixture/home", present: true, account: "/fixture/account", want: "/fixture/home"},
		{name: "empty", home: "", present: true, account: "/fixture/account", want: "/fixture/account"},
		{name: "absent", account: "/fixture/account", want: "/fixture/account"},
		{name: "empty and no account entry", present: true, wantNoAccount: true},
		{name: "absent and no account entry", wantNoAccount: true},
	} {
		t.Run(row.name, func(t *testing.T) {
			asked := 0
			got, err := homeDir(func(key string) (string, bool) {
				if key != "HOME" {
					t.Fatalf("looked up %q", key)
				}
				return row.home, row.present
			}, func() (string, error) {
				asked++
				if row.account == "" {
					return "", noAccount
				}
				return row.account, nil
			})
			if row.wantNoAccount {
				if !errors.Is(err, noAccount) || got != "" {
					t.Fatalf("homeDir = %q, %v", got, err)
				}
				return
			}
			if err != nil || got != row.want {
				t.Fatalf("homeDir = %q, %v; want %q", got, err, row.want)
			}
			// A usable HOME never consults the account.
			if row.want == row.home && asked != 0 {
				t.Fatalf("the account was read %d times beside a usable HOME", asked)
			}
		})
	}
}

// Under the private test guard the account's real home is never read.
func TestAccountHomeDirIsRefusedUnderTheTestGuard(t *testing.T) {
	t.Setenv(TmuxGuardEnv, "/fixture/guard")
	if home, err := accountHomeDir(); err == nil || home != "" {
		t.Fatalf("accountHomeDir under the guard = %q, %v", home, err)
	}
	t.Setenv("HOME", "")
	if home, err := HomeDir(); err == nil || home != "" {
		t.Fatalf("HomeDir with an empty HOME under the guard = %q, %v", home, err)
	}
}
