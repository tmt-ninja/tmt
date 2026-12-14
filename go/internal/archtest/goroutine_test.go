package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strings"
	"testing"
)

// concurrentPackages are the only production packages that start goroutines.
// Ben (12-10, #6938): race detection is scoped to them, so the race job that
// runs on every dispatch tests these packages (all but internal/cli, whose
// race run is nightly with the full race shards). A new go statement
// elsewhere fails here: move the concurrency into one of these packages, or
// add the package here and to the race-concurrent job in .github/workflows/go.yml
// in the same change, with the lead.
var concurrentPackages = []string{
	"internal/cli",
	"internal/adapters/pty",
	"internal/adapters/process",
	"internal/adapters/channel",
	"internal/adapters/tick",
	"internal/adapters/release",
	"internal/adapters/remote/door",
	"internal/adapters/remote/objecthub",
	// The object channel bus: one reader goroutine per opened channel.
	"internal/extobjects/carrier",
	"internal/ops/run",
	"internal/adapters/extserve",
}

func TestGoroutinesOnlyInConcurrentPackages(t *testing.T) {
	fset := token.NewFileSet()
	for _, f := range load(t) {
		if f.test || !(under(f.pkg, "internal") || under(f.pkg, "cmd")) {
			continue
		}
		if slices.Contains(concurrentPackages, f.pkg) {
			continue
		}
		tree, err := parser.ParseFile(fset, f.path, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(tree, func(n ast.Node) bool {
			if g, ok := n.(*ast.GoStmt); ok {
				t.Errorf("%s: a go statement outside the concurrent packages (%s); see concurrentPackages",
					fset.Position(g.Pos()), strings.Join(concurrentPackages, ", "))
			}
			return true
		})
	}
}
