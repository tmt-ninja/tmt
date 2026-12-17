//go:build darwin || linux

package codex

import "testing"

func TestCodeModeToolLabel(t *testing.T) {
	for program, want := range map[string][2]string{
		`await tools.exec_command({cmd: "go test ./internal/ops", yield_time_ms: 1000})`: {"exec_command", "go test ./internal/ops"},
		`const r = await tools.exec_command({cmd: ` + "`ls ${dir}`" + `})`:               {"exec_command", ""},
		`await tools.exec_command({cmd: "TOKEN=x make"})`:                                {"exec_command", ""},
		`await tools.apply_patch("*** Begin Patch")`:                                     {"apply_patch", ""},
		`text(await eval(load("helpers.js")))`:                                           {"exec", ""},
	} {
		name, label := codeModeTool(program)
		if name != want[0] || label != want[1] {
			t.Errorf("codeModeTool(%q) = %q, %q; want %q, %q", program, name, label, want[0], want[1])
		}
	}
	if got := commandArgument(`{"cmd":["bash","-lc","git status --short"]}`); got != "git status --short" {
		t.Errorf("argv command %q", got)
	}
}
