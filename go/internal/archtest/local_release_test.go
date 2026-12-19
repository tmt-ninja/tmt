package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The signed-record gate on local archives has one declaration and no
// non-test assignment: a built program cannot skip it (#8127).
func TestLocalReleaseGateIsNeverAssignedOutsideTests(t *testing.T) {
	root := moduleRoot(t)
	declarations := 0
	err := filepath.WalkDir(filepath.Join(root, "internal"), func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		ast.Inspect(file, func(node ast.Node) bool {
			switch n := node.(type) {
			case *ast.ValueSpec:
				for _, id := range n.Names {
					if id.Name == "VerifyLocalRelease" {
						declarations++
						if rel != "internal/adapters/install/extension_archive.go" {
							t.Errorf("%s declares VerifyLocalRelease; only extension_archive.go owns it", rel)
						}
					}
				}
			case *ast.AssignStmt:
				for _, lhs := range n.Lhs {
					if strings.HasSuffix(assignTarget(lhs), "VerifyLocalRelease") {
						t.Errorf("%s assigns VerifyLocalRelease outside tests", rel)
					}
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if declarations != 1 {
		t.Fatalf("found %d declarations of VerifyLocalRelease, want 1", declarations)
	}
}

// A rehearsal build trusts a throwaway key besides the production keys, so it
// must never reach a published asset. Only the one orchestrator and the proof
// steps that call it may name the tag or its script flag, and no step that
// uploads an artifact lists a rehearsal output (#8127).
func TestRehearsalBuildsAreNeverShipped(t *testing.T) {
	repo := filepath.Dir(moduleRoot(t))
	allowed := map[string]bool{
		"go/scripts/go-native-artifact.sh":               true,
		"typescript/scripts/release-rehearsal-build.mjs": true,
		"typescript/scripts/release-upgrade.mjs":         true,
		// Test CLIs only: build-cli.sh --rehearsal and the CI builds that never publish.
		"go/scripts/build-cli.sh":                            true,
		".github/workflows/ci.yml":                           true,
		"typescript/test/e2e/Dockerfile":                     true,
		".github/workflows/go.yml":                           true,
		".github/workflows/native-release-upgrade-prove.yml": true,
		// The unsigned bundle's installer check, run by every cut and rehearsal: it has no
		// signing key or release Environment (checked below) and uploads nothing of it.
		".github/workflows/native-release-prepare.yml": true,
	}
	needles := []string{"releaserehearsal", "--rehearsal-index-key", "release-rehearsal-build", "rehearsal.test-only-seed"}
	for _, dir := range []string{".github/workflows", ".github/actions", "scripts", "go/scripts", "typescript/scripts", "typescript/test/e2e"} {
		err := filepath.WalkDir(filepath.Join(repo, dir), func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return err
			}
			rel, _ := filepath.Rel(repo, path)
			if strings.HasSuffix(rel, ".test.mjs") || strings.HasSuffix(rel, ".d.mts") {
				return nil
			}
			body, readErr := os.ReadFile(path)
			if readErr != nil {
				return readErr
			}
			text := string(body)
			for _, needle := range needles {
				if strings.Contains(text, needle) && !allowed[filepath.ToSlash(rel)] {
					t.Errorf("%s mentions %q; only the rehearsal orchestrator and proof steps may", rel, needle)
				}
			}
			if strings.HasSuffix(rel, ".yml") && strings.Contains(text, "release-rehearsal-build") {
				for _, secret := range []string{"TMT_RELEASE_SIGNING_KEY", "environment:"} {
					if strings.Contains(text, secret) {
						t.Errorf("%s runs a rehearsal build and names %q; a workflow with the signing key or the release Environment must not", rel, secret)
					}
				}
			}
			if strings.HasSuffix(rel, ".yml") {
				lines := strings.Split(text, "\n")
				for i, line := range lines {
					if !strings.Contains(line, "actions/upload-artifact") {
						continue
					}
					for _, next := range lines[i+1 : min(i+16, len(lines))] {
						if strings.Contains(next, "rehearsal-build") {
							t.Errorf("%s uploads an artifact that names a rehearsal output: %q", rel, strings.TrimSpace(next))
						}
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	// The pinned-key helper the signing workflow runs must be the production build.
	for _, dir := range []string{".github/workflows"} {
		entries, _ := os.ReadDir(filepath.Join(repo, dir))
		for _, entry := range entries {
			body, _ := os.ReadFile(filepath.Join(repo, dir, entry.Name()))
			for _, line := range strings.Split(string(body), "\n") {
				if strings.Contains(line, "release-index-keys") && strings.Contains(line, "-tags") {
					t.Errorf("%s runs release-index-keys with build tags: %q", entry.Name(), strings.TrimSpace(line))
				}
			}
		}
	}
}
