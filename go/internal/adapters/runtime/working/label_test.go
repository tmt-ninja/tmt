package working

import (
	"strings"
	"testing"
)

func TestShellLabel(t *testing.T) {
	for command, want := range map[string]string{
		"go test ./internal/ops -run X":               "go test ./internal/ops",
		"  git status\nrm -rf /":                      "git status",
		"/usr/local/bin/tmt ops sq ls":                "tmt ops sq",
		"~/bin/deploy now":                            "deploy now",
		"TOKEN=abc make release":                      "",
		"make release TOKEN=abc":                      "make release",
		"curl -H 'Authorization: Bearer x' https://a": "curl -H",
		"mysql --password=hunter2 db":                 "mysql",
		"echo $SECRET":                                "echo",
		"cat <file":                                   "cat",
		"npm install sk-aaaaaaaaaaaaaaaaaaaa":         "",
		"echo 0123456789abcdef0123456789abcdef":       "",
		"":                                            "",
	} {
		if got := ShellLabel(command); got != want {
			t.Errorf("ShellLabel(%q) = %q, want %q", command, got, want)
		}
	}
}

func TestCredentialFlagValueNeverShows(t *testing.T) {
	for _, command := range []string{"psql -p secretvalue", "gh api --token tok", "curl -u user:pass x"} {
		if got := ShellLabel(command); strings.Contains(got, "secretvalue") || strings.Contains(got, "tok ") || strings.Contains(got, "pass") {
			t.Errorf("ShellLabel(%q) = %q shows the credential", command, got)
		}
	}
}

func TestOtherLabels(t *testing.T) {
	if got := FileLabel("/Users/x/dev/repo/go/internal/ops/hooks.go"); got != "hooks.go" {
		t.Errorf("FileLabel = %q", got)
	}
	if got := FileLabel(`C:\repo\main.go`); got != "main.go" {
		t.Errorf("FileLabel windows = %q", got)
	}
	if got := HostLabel("https://user:pw@example.com/path?q=secret"); got != "example.com" {
		t.Errorf("HostLabel = %q", got)
	}
	if got := MCPLabel("github", "create_issue"); got != "github.create_issue" {
		t.Errorf("MCPLabel = %q", got)
	}
	if got := ToolName("Bash\x07"); got != "Bash" {
		t.Errorf("ToolName = %q", got)
	}
	if ToolName(strings.Repeat("x", MaxToolName+1)) != "" {
		t.Error("ToolName keeps an over-long name")
	}
}

func TestLabelCap(t *testing.T) {
	got := FileLabel(strings.Repeat("é", 40) + ".go")
	if len(got) > MaxLabel || !strings.HasSuffix(got, "…") {
		t.Fatalf("capped label %q (%d bytes)", got, len(got))
	}
}
