package exthooks

import (
	"os"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// childHome is the TMT_HOME a hook child must carry (home.ChildEnv): this
// root in the isolated build; in the native-compatible build the caller's
// own, or no entry when the caller has none.
func childHome(root home.Root) (entry string, present bool) {
	if !flavor.NativeCompatible {
		return "TMT_HOME=" + root.Dir, true
	}
	value, set := os.LookupEnv("TMT_HOME")
	return "TMT_HOME=" + value, set
}

func carriesChildHome(env []string, root home.Root) bool {
	entry, present := childHome(root)
	if present {
		return slices.Contains(env, entry)
	}
	return !slices.ContainsFunc(env, func(e string) bool { return strings.HasPrefix(e, "TMT_HOME=") })
}
