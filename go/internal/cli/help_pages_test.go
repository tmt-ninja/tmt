package cli

import (
	"slices"
	"strings"
	"testing"
)

// A command without a page answers --help with nothing at all, and one that its
// parent does not list is found by nobody.
func TestEveryCommandHasItsHelp(t *testing.T) {
	ensureGrammar()
	var check func(command *commandSpec, path []string)
	check = func(command *commandSpec, path []string) {
		name := strings.Join(path, " ")
		page := helpStyleCodes.Replace(helpPages()[name])
		usage := strings.TrimSpace(grammar.name + " " + name)
		if !strings.Contains(page, "Usage: "+usage) {
			t.Errorf("%s --help says %q", usage, page)
		}
		for _, name := range command.options {
			at := slices.IndexFunc(options, func(option optionSpec) bool { return option.name == name })
			// attach shows its option by the letter alone.
			if at >= 0 && !options[at].hidden && name != "detach-others" && !strings.Contains(page, "--"+name) {
				t.Errorf("%s --help does not name --%s", usage, name)
			}
		}
		for i := range command.children {
			child := &command.children[i]
			if child.hidden {
				continue
			}
			if !strings.Contains(page, "\n  "+child.name+" ") {
				t.Errorf("%s --help does not list %s", usage, child.name)
			}
			check(child, append(slices.Clone(path), child.name))
		}
	}
	check(&grammar, nil)
}
