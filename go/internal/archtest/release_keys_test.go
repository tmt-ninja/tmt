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

// Release-index trust has one owner: the pinned key set is declared once per
// build tag (index_keys_production.go, and index_keys_rehearsal.go for the
// rehearsal build of #8127), and no shipped release code can hold or make
// signing keys, so a test key can never ship (#8009). The reviewed key IDs are
// asserted by the release package's own tests.
func TestReleaseIndexKeysHaveOneOwner(t *testing.T) {
	root := moduleRoot(t)
	owners := map[string]string{
		"internal/adapters/release/index_keys_production.go": "!releaserehearsal",
		"internal/adapters/release/index_keys_rehearsal.go":  "releaserehearsal",
	}
	for path, constraint := range owners {
		source, err := os.ReadFile(filepath.Join(root, path))
		if err != nil {
			t.Fatal(err)
		}
		if first, _, _ := strings.Cut(string(source), "\n"); first != "//go:build "+constraint {
			t.Errorf("%s must start with //go:build %s, so exactly one pinned set exists per build", path, constraint)
		}
	}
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
						if id.Name == "pinnedIndexKeys" && owners[path] == "" {
							t.Errorf("%s declares pinnedIndexKeys; only the per-tag key files own it", path)
						}
						if id.Name == "productionIndexKeys" && path != "internal/adapters/release/index_keys.go" {
							t.Errorf("%s declares productionIndexKeys; index_keys.go owns the production set", path)
						}
						if id.Name == "rehearsalIndexKey" && owners[path] != "releaserehearsal" {
							t.Errorf("%s declares rehearsalIndexKey; only the rehearsal build holds it", path)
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
						owners[path] == "" && path != "internal/adapters/release/index_keys.go" {
						t.Errorf("%s builds an %s; only the key files pin keys", path, id.Name)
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
