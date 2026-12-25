package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

// TestTemporaryFoldersLieInTheRunsOwn keeps tests from naming the system's
// temporary folder. Package testend removes the folder of the run, TMPDIR, also
// when the test process is stopped; it cannot know of any other. That folder's
// path is short enough for sockets.
func TestTemporaryFoldersLieInTheRunsOwn(t *testing.T) {
	for _, f := range load(t) {
		if !f.test && !under(f.pkg, "test") || f.pkg == "test/testend" {
			continue
		}
		fset := token.NewFileSet()
		tree, err := parser.ParseFile(fset, f.path, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(tree, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) != 2 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if ok && (sel.Sel.Name == "MkdirTemp" && systemTemporary(call.Args[0]) ||
				sel.Sel.Name == "Setenv" && stringLiteral(call.Args[0], "TMPDIR") && systemTemporary(call.Args[1])) {
				t.Errorf("%s: use os.MkdirTemp(\"\", …), which is in the run's own folder", fset.Position(call.Pos()))
			}
			return true
		})
	}
}

func systemTemporary(expr ast.Expr) bool {
	return stringLiteral(expr, "/tmp") || stringLiteral(expr, "/private/tmp")
}
