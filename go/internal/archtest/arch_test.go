// Package archtest enforces the layer and dependency rules of the Go port,
// the counterpart of rust/crates/tmt-cli/tests/architecture.rs.
// Owner: tmt-go-lead. Change a rule only with the lead.
package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const module = "github.com/tmt-ninja/tmt/go"
const sqliteOpenPackage = "internal/adapters/storage/internal/sqliteopen"

type file struct {
	pkg     string // module-relative package dir, e.g. internal/core
	path    string
	test    bool
	imports []string
}

func moduleRoot(t *testing.T) string {
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found")
		}
		dir = parent
	}
}

func load(t *testing.T) []file {
	root := moduleRoot(t)
	var files []file
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == "testdata" || strings.HasPrefix(d.Name(), ".")) && path != root {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, filepath.Dir(path))
		entry := file{pkg: filepath.ToSlash(rel), path: path, test: strings.HasSuffix(path, "_test.go")}
		for _, imp := range f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			entry.imports = append(entry.imports, p)
		}
		files = append(files, entry)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func under(pkg, prefix string) bool { return pkg == prefix || strings.HasPrefix(pkg, prefix+"/") }

func TestSQLiteOpenOptionsMatchPortingTable(t *testing.T) {
	document, err := os.ReadFile(filepath.Join(moduleRoot(t), "PORTING.md"))
	if err != nil {
		t.Fatal(err)
	}
	documented := make(map[string]string)
	for _, line := range strings.Split(string(document), "\n") {
		cells := strings.SplitN(strings.TrimSpace(line), " | ", 3)
		if len(cells) != 3 || !strings.HasPrefix(cells[0], "| `") ||
			!strings.Contains(cells[0], ".go:") {
			continue
		}
		site := strings.Trim(strings.TrimPrefix(cells[0], "| "), "`")
		if _, duplicate := documented[site]; duplicate {
			t.Fatalf("duplicate SQLite open site %s in PORTING.md", site)
		}
		options := strings.Trim(cells[1], "`")
		if options == "none" {
			options = ""
		}
		documented[site] = options
	}
	actual := make(map[string]string)
	for _, file := range load(t) {
		if file.test || !under(file.pkg, "internal/adapters/storage") {
			continue
		}
		for _, imp := range file.imports {
			if imp == module+"/"+sqliteOpenPackage {
				collectSQLiteOpenOptions(t, file.path, actual)
			}
		}
	}
	if len(documented) == 0 || !maps.Equal(actual, documented) {
		t.Fatalf("SQLite open options differ from PORTING.md\ncode: %v\ntable: %v", actual, documented)
	}
}

func collectSQLiteOpenOptions(t *testing.T, path string, actual map[string]string) {
	t.Helper()
	source, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, decl := range source.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok {
			continue
		}
		ast.Inspect(fn.Body, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			callee, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || callee.Sel.Name != "ConfigureDSN" {
				return true
			}
			site := filepath.Base(path) + ":" + fn.Name.Name
			if _, duplicate := actual[site]; duplicate || len(call.Args) != 2 {
				t.Fatalf("expected one SQLite option configuration at %s", site)
			}
			options, ok := call.Args[1].(*ast.CompositeLit)
			if !ok {
				t.Fatalf("SQLite options at %s must be an explicit literal", site)
			}
			var enabled []string
			for _, option := range options.Elts {
				field, ok := option.(*ast.KeyValueExpr)
				if !ok {
					t.Fatalf("SQLite options at %s must use named fields", site)
				}
				name, nameOK := field.Key.(*ast.Ident)
				value, valueOK := field.Value.(*ast.Ident)
				if !nameOK || !valueOK || (value.Name != "true" && value.Name != "false") {
					t.Fatalf("SQLite options at %s must use named boolean literals", site)
				}
				if value.Name == "true" {
					enabled = append(enabled, name.Name)
				}
			}
			actual[site] = strings.Join(enabled, ", ")
			return true
		})
	}
}

func internalOf(imp string) (string, bool) {
	if imp == module {
		return "", true
	}
	if strings.HasPrefix(imp, module+"/") {
		return strings.TrimPrefix(imp, module+"/"), true
	}
	return "", false
}

func stdlib(imp string) bool {
	first := strings.SplitN(imp, "/", 2)[0]
	return !strings.Contains(first, ".")
}

// coreAllowedModule admits golang.org/x/text for NFKC and contextual casing,
// the Go counterpart of the ICU crates tmt-core uses (pure tables, no I/O).
func coreAllowedModule(imp string) bool { return strings.HasPrefix(imp, "golang.org/x/text/") }

// coreForbidden are effects the pure domain may not reach.
var coreForbidden = []string{"os", "os/exec", "os/signal", "database/sql", "net", "syscall", "unsafe", "io/fs", "path/filepath"}

func TestLayerRules(t *testing.T) {
	for _, f := range load(t) {
		for _, imp := range f.imports {
			target, internal := internalOf(imp)
			fail := func(rule string) { t.Errorf("%s imports %s: %s", f.path, imp, rule) }

			// The SQLite ABI boundary may use unsafe, but not raw system calls.
			if imp == "unsafe" || imp == "syscall" || strings.HasPrefix(imp, "golang.org/x/sys") {
				if !under(f.pkg, "internal/sys") && !(imp == "unsafe" && f.pkg == sqliteOpenPackage) &&
					!(f.test && under(f.pkg, "test")) {
					fail("unsafe requires internal/sys or sqliteopen; syscall and x/sys require internal/sys")
				}
			}
			if (imp == "modernc.org/libc" || strings.HasPrefix(imp, "modernc.org/libc/")) && f.pkg != sqliteOpenPackage {
				fail("only sqliteopen may bind the translated SQLite callback ABI")
			}
			if internal && under(target, "internal/sys") && !under(f.pkg, "internal/adapters") && !under(f.pkg, "internal/sys") {
				fail("only adapters import internal/sys")
			}
			// Test support never reaches production code.
			if internal && under(target, "test") && !f.test && !under(f.pkg, "test") {
				fail("production code may not import go/test")
			}

			switch {
			case under(f.pkg, "internal/tuicomponents"):
				if internal && !under(target, f.pkg) && !under(target, "internal/clistyle") && !under(target, "internal/output") && !(f.test && under(target, "test")) {
					fail("tuicomponents imports only clistyle and output")
				}
				if imp == "os" || imp == "os/exec" || strings.HasPrefix(imp, "golang.org/x/term") || imp == "syscall" {
					fail("tuicomponents does no terminal I/O")
				}
			case under(f.pkg, "internal/jobcalendar"), under(f.pkg, "internal/hostgrammar"),
				under(f.pkg, "internal/driverprotocol"), under(f.pkg, "internal/ptyprotocol"):
				leafOK := under(target, f.pkg) || (under(f.pkg, "internal/driverprotocol") && under(target, "internal/hostgrammar"))
				if internal && !leafOK && !(f.test && under(target, "test")) {
					fail("pure leaves import no other TMT package")
				}
				if !internal && !stdlib(imp) {
					fail("pure leaves import only the standard library")
				}
			case under(f.pkg, "internal/core"):
				if internal && !under(target, "internal/core") && !under(target, "internal/hostgrammar") && !under(target, "internal/flavor") {
					fail("core imports only core and hostgrammar")
				}
				if !internal && !stdlib(imp) && !coreAllowedModule(imp) {
					fail("core imports only the standard library and golang.org/x/text")
				}
				if !f.test {
					for _, bad := range coreForbidden {
						if imp == bad || strings.HasPrefix(imp, bad+"/") {
							fail("core performs no I/O")
						}
					}
				}
			case under(f.pkg, "internal/ports"):
				if internal && !under(target, "internal/core") {
					fail("ports imports only core")
				}
				if !internal && !stdlib(imp) {
					fail("ports imports only the standard library")
				}
			case under(f.pkg, "internal/flavor"):
				if internal || !stdlib(imp) {
					fail("flavor is a leaf with no imports")
				}
			case under(f.pkg, "internal/clistyle"), under(f.pkg, "internal/output"), under(f.pkg, "internal/invoke"), under(f.pkg, "internal/home"):
				if internal && !under(target, "internal/output") && !under(target, "internal/flavor") && !under(target, f.pkg) && !(f.test && under(target, "test")) {
					fail("leaf packages import no other TMT package except output and flavor")
				}
			case under(f.pkg, "internal/adapters"):
				if internal && (under(target, "internal/cli") || target == "cmd/tmt-go") {
					fail("adapters never import the application layer")
				}
			case under(f.pkg, "cmd/tmt-go"):
				if internal && target != "internal/cli" {
					fail("the entry point imports only internal/cli")
				}
			}
		}
	}
}

// Dependencies outside the standard library need the lead's OK; this list is the record.
var allowedModules = []string{module, "modernc.org/", "golang.org/x/sys", "golang.org/x/term", "golang.org/x/text", "github.com/rivo/uniseg", "github.com/coder/websocket", "github.com/pelletier/go-toml/v2"}

func TestApprovedDependencies(t *testing.T) {
	for _, f := range load(t) {
		for _, imp := range f.imports {
			if stdlib(imp) {
				continue
			}
			ok := false
			for _, allowed := range allowedModules {
				if strings.HasPrefix(imp, allowed) {
					ok = true
				}
			}
			if !ok {
				t.Errorf("%s imports unapproved module %s", f.path, imp)
			}
		}
	}
}

// TestTmuxGuardedPackages fails any test package that can reach tmux (it
// starts processes, drives tmux, or runs the CLI) without a TestMain that
// enters the host tmux guard itself. A plain `go test` is then guarded too,
// whatever the caller's or CI's environment holds.
func TestTmuxGuardedPackages(t *testing.T) {
	reaches := map[string]bool{
		"os/exec":                          true,
		module + "/test/tmuxtest":          true,
		module + "/internal/cli":           true,
		module + "/internal/adapters/tmux": true,
	}
	need := map[string]string{}
	guarded := map[string]bool{}
	for _, f := range load(t) {
		if !f.test {
			continue
		}
		for _, imp := range f.imports {
			if reaches[imp] {
				need[f.pkg] = imp
			}
		}
		data, err := os.ReadFile(f.path)
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		if strings.Contains(text, "func TestMain(") &&
			(strings.Contains(text, "tmuxtest.RunGuarded(") || strings.Contains(text, "tmuxtest.BeginGuard(") ||
				(f.pkg == "test/tmuxtest" && (strings.Contains(text, "RunGuarded(") || strings.Contains(text, "BeginGuard(")))) {
			guarded[f.pkg] = true
		}
	}
	for pkg, imp := range need {
		if !guarded[pkg] {
			t.Errorf("%s: its tests import %s but no TestMain enters the tmux guard (tmuxtest.RunGuarded or BeginGuard)", pkg, imp)
		}
	}
}
