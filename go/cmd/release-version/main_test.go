package main

import (
	"strings"
	"testing"
)

// Frozen outputs from tmt-release-tool. The caller compares parsed JSON
// structurally, but consumes the edited manifest byte for byte.
func TestParse(t *testing.T) {
	const lock = `version = 4
[[package]]
name = "local"
version = "1.0.0"
dependencies = ["core 1.0.0"]
metadata = { enabled = true }
[[package]]
name = "core"
`
	for input, want := range map[string]string{
		"":                               "{}",
		lock:                             `{"package":[{"dependencies":["core 1.0.0"],"metadata":{"enabled":true},"name":"local","version":"1.0.0"},{"name":"core"}],"version":4}`,
		"n=1.25\nd=1979-05-27 07:32:00Z": `{"d":"1979-05-27T07:32:00Z","n":1.25}`,
	} {
		got, err := run([]string{"parse"}, strings.NewReader(input))
		if err != nil || string(got) != want {
			t.Errorf("parse %q = %s, %v; want %s", input, got, err, want)
		}
	}
}

func TestEdit(t *testing.T) {
	for _, tc := range []struct{ section, input, want string }{
		{"workspace.package", "# owner\n[workspace.package]\nversion  =  'old' # keep\nedition = \"2024\"\n",
			"# owner\n[workspace.package]\nversion  =  \"new\" # keep\nedition = \"2024\"\n"},
		{"package", "\ufeff[package]\r\nversion='old'\r\n# tail", "[package]\nversion=\"new\"\n# tail"},
		{"package", "package.\"version\" = 'old'\n[dependencies]\nversion='old'",
			"package.\"version\" = \"new\"\n[dependencies]\nversion='old'\n"},
		{"workspace.package", "workspace={ package={version='old'} }", "workspace={ package={version=\"new\"} }\n"},
		{"package", "[package]\nversion=\"o\\u006cd\"", "[package]\nversion=\"new\"\n"},
	} {
		got, err := run([]string{"edit", tc.section, "old", "new"}, strings.NewReader(tc.input))
		if err != nil || string(got) != tc.want {
			t.Errorf("edit %q = %q, %v; want %q", tc.input, got, err, tc.want)
		}
	}
}

func TestRefuse(t *testing.T) {
	edit := []string{"edit", "package", "old", "new"}
	parse := []string{"parse"}
	for _, tc := range []struct {
		args  []string
		input string
	}{
		{nil, ""}, {[]string{"edit"}, ""}, {[]string{"edit", "other", "old", "new"}, "other.version='old'"},
		{parse, "x=inf"}, {parse, "x=nan"}, {parse, "x='\xff'"},
		{edit, "[package]\nname='local'"}, {edit, "package.version='other'"},
		{edit, "package.version.workspace=true"}, {edit, "package.version=1"},
		{edit, "[[package]]\nversion='old'"}, {edit, "\"package.version\"='old'"},
		{edit, "[package]\nversion='old'\nversion='old'"}, {edit, "package.version='old'\n[broken"},
	} {
		if out, err := run(tc.args, strings.NewReader(tc.input)); err == nil || len(out) != 0 {
			t.Errorf("%v accepted %q: %s", tc.args, tc.input, out)
		}
	}
}
