package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strings"
	"testing"
)

// concurrentPackages lists production goroutine owners. Agree new owners
// with the lead and update the CI race selection together with this guard.
var concurrentPackages = []string{
	// Full-package race coverage.
	"internal/adapters/channel",
	"internal/adapters/extserve",
	"internal/adapters/headless",
	"internal/adapters/process",
	"internal/adapters/pty",
	"internal/adapters/release",
	"internal/adapters/remote/door",
	"internal/adapters/remote/line",
	"internal/adapters/remote/objecthub",
	"internal/adapters/tick",
	"internal/extobjects/carrier",
	"internal/ops/run",

	// CLI and storage both exercise concurrency, but storage only starts
	// goroutines in tests and must stay outside the production allowlist.
	"internal/cli",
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
			switch node := n.(type) {
			case *ast.GoStmt:
			case *ast.CallExpr:
				// objecthub, for example, launches only via WaitGroup.Go.
				sel, ok := node.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "Go" {
					return true
				}
			default:
				return true
			}
			t.Errorf("%s: goroutine outside the concurrent packages (%s); see concurrentPackages",
				fset.Position(n.Pos()), strings.Join(concurrentPackages, ", "))
			return true
		})
	}
}
