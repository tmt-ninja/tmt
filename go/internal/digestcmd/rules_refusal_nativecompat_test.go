//go:build nativecompat

package digestcmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDigestRulesReportsCoreRefusal(t *testing.T) {
	binary := digestExecutable(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, refusal := range []struct{ code, message string }{
		{"DIGEST_RULE_TEAM_NOT_FOUND", "No active team is named 'gamma'. Run 'tmt room ls' to see team names."},
		{"DIGEST_RULE_NOT_MEMBER", "You are not a member of this team, so you cannot use its Digest rules."},
		{"DIGEST_RULE_DENIED", "Use a local personal terminal or a verified team member pane."},
	} {
		t.Run(refusal.code, func(t *testing.T) {
			document := `{"version":1,"error":{"code":"` + refusal.code + `","message":"` + refusal.message + `"}}` + "\n"
			core := filepath.Join(root, refusal.code)
			script := "#!/bin/sh\ncat >/dev/null\ncat <<'END'\n" + document + "END\nexit 1\n"
			if err := os.WriteFile(core, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			env := []string{"HOME=" + root, "TMT_HOME=" + filepath.Join(root, "native"), "NO_COLOR=1", "LC_ALL=C",
				"PATH=/usr/bin:/bin", "TMT_EXECUTABLE=" + core}
			args := []string{"rules", "list", "--team", "gamma"}
			want := executableResult{code: 1, stderr: "error: " + strings.TrimSuffix(refusal.message, ".") + "\n"}
			if got := runDigestExecutable(t, root, env, binary, args...); got != want {
				t.Fatalf("text = %+v, want %+v", got, want)
			}
			want = executableResult{code: 1, stdout: document}
			if got := runDigestExecutable(t, root, env, binary, append(args, "--json")...); got != want {
				t.Fatalf("json = %+v, want %+v", got, want)
			}
		})
	}
}
