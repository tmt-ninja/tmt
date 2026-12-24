package cli

import "testing"

func TestARestoreStartsOnlyExtensionsAgain(t *testing.T) {
	for name, starts := range map[string]bool{"ops": true, "colab": true, "run": false, "resume": false, "api": false, "workspace": false} {
		if got := refuseSavedCommand([]string{"tmt", name, "x"}) == ""; got != starts {
			t.Errorf("%s starts = %t", name, got)
		}
	}
	for _, child := range grammar.children {
		for _, name := range append([]string{child.name, child.visibleAlias}, child.aliases...) {
			if name != "" && refuseSavedCommand([]string{"tmt", name}) == "" {
				t.Errorf("the Core command %s starts from a saved workspace", name)
			}
		}
	}
}
