//go:build darwin || linux

package cli

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// A repeated restart without the change would quietly keep the old settings.
func TestAFailedOperationNamesTheSameChange(t *testing.T) {
	for _, test := range []struct {
		name      core.Name
		operation core.MemberOperation
		want      string
	}{
		{"worker", core.MemberOperation{Driver: "claude", From: "claude"}, "restart -- worker"},
		{"worker", core.MemberOperation{Driver: "codex", From: "claude"}, "restart --driver codex -- worker"},
		{"worker", core.MemberOperation{Driver: "claude", From: "claude", Model: "claude-opus-5-6[1m]", Effort: "high"},
			"restart --model 'claude-opus-5-6[1m]' --effort high -- worker"},
		{"-my worker", core.MemberOperation{Driver: "claude", From: "claude", Fresh: true, WhenIdle: true}, "restart --new --when-idle -- '-my worker'"},
	} {
		test.operation.Kind = core.MemberRestart
		if got := projectOperation(test.operation).command(test.name); got != flavor.Binary+" "+test.want {
			t.Errorf("%+v:\n got %s\nwant %s %s", test.operation, got, flavor.Binary, test.want)
		}
	}
}
