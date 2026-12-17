package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Release-index trust has one owner: index_keys.go declares the only pinned
// key set, and no shipped release code can hold or make signing keys, so a
// test key can never ship (#8009). The reviewed key IDs are asserted by the
// release package's own tests.
func TestReleaseIndexKeysHaveOneOwner(t *testing.T) {
	root := moduleRoot(t)
	signing := map[string]bool{"GenerateKey": true, "NewKeyFromSeed": true, "Sign": true, "PrivateKey": true}
	for _, dir := range []string{"internal/adapters/release", "cmd/release-index-keys"} {
		entries, err := os.ReadDir(filepath.Join(root, dir))
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			name := entry.Name()
			if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			path := filepath.Join(dir, name)
			file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(root, path), nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			ast.Inspect(file, func(node ast.Node) bool {
				switch n := node.(type) {
				case *ast.SelectorExpr:
					if pkg, ok := n.X.(*ast.Ident); ok && pkg.Name == "ed25519" && signing[n.Sel.Name] {
						t.Errorf("%s uses ed25519.%s: shipped release code never holds signing keys", path, n.Sel.Name)
					}
				case *ast.ValueSpec:
					for _, id := range n.Names {
						if id.Name == "pinnedIndexKeys" && path != "internal/adapters/release/index_keys.go" {
							t.Errorf("%s declares pinnedIndexKeys; index_keys.go is its only owner", path)
						}
					}
				case *ast.AssignStmt:
					for _, lhs := range n.Lhs {
						if strings.HasPrefix(assignTarget(lhs), "pinnedIndexKeys") {
							t.Errorf("%s reassigns pinnedIndexKeys outside tests", path)
						}
					}
				case *ast.CompositeLit:
					if id, ok := n.Type.(*ast.Ident); ok && (id.Name == "indexKey" || id.Name == "indexKeySet") &&
						path != "internal/adapters/release/index_keys.go" {
						t.Errorf("%s builds an %s; only index_keys.go pins keys", path, id.Name)
					}
				}
				return true
			})
		}
	}
}

// assignTarget renders an assignment target such as pinnedIndexKeys.keys.
func assignTarget(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		return assignTarget(e.X) + "." + e.Sel.Name
	case *ast.IndexExpr:
		return assignTarget(e.X)
	}
	return ""
}
