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
// For a new go statement elsewhere, move the concurrency into an existing
// owner or agree the new owner with the lead and update this list and
// the corresponding CI race selection together.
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
