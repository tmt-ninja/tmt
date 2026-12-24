package invoke

import (
	"path/filepath"
	"testing"
)

func TestLoginShellTakesTheAccountsShellWithoutOne(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	if shell := LoginShell(); shell != "/bin/sh" {
		t.Fatalf("SHELL was not used: %q", shell)
	}
	for _, value := range []string{"", "sh", "/no/such/shell"} {
		t.Setenv("SHELL", value)
		want := accountShell()
		if !usableShell(want) {
			want = "/bin/sh"
		}
		if shell := LoginShell(); shell != want || !filepath.IsAbs(shell) {
			t.Fatalf("SHELL=%q opens %q, want the account's %q", value, shell, want)
		}
	}
}

func TestPasswdShell(t *testing.T) {
	const accounts = "root:x:0:0:root:/root:/bin/bash\nbroken:x:501\nada:x:1000:1000:Ada,,,:/home/ada:/usr/bin/zsh\n"
	if shell := passwdShell(accounts, "1000"); shell != "/usr/bin/zsh" {
		t.Fatalf("shell = %q", shell)
	}
	if shell := passwdShell(accounts, "501"); shell != "" {
		t.Fatalf("shell of a broken row = %q", shell)
	}
}
