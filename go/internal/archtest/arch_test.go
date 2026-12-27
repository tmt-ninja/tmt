// Package archtest enforces the layer and dependency rules of the Go port,
// the counterpart of rust/crates/tmt-cli/tests/architecture.rs.
// Owner: tmt-lead. Change a rule only with the lead.
package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

const module = "github.com/tmt-ninja/tmt/go"
const sqliteOpenPackage = "internal/sqliteopen"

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

// sqliteOpenSites lists every SQLite open site of the storage adapters, as
// file:function, with exactly the sqliteopen.Options it sets. Add a site or
// change its options here together with the code.
var sqliteOpenSites = map[string]string{
	"codex_thread_index.go:ReadCodexThreadRollout": "NoFollow",
	"compaction.go:compactionDSN":                  "NoCheckpointOnClose",
	"compaction.go:trialCompactionDSN":             "NoFollow, NoCheckpointOnClose",
	"database.go:openColabSQLite":                  "NoFollow",
	"history.go:openHistorySQLite":                 "NoFollow",
	"hook_capture_prepare.go:OpenExistingCapture":  "NoCheckpointOnClose",
	"hook_capture_prepare.go:openHookFlusher":      "NoFollow",
	"hook_capture_prepare.go:readCaptureSnapshot":  "",
	"hook_queue.go:HookQueueHasPending":            "NoFollow",
	"hook_queue_bootstrap.go:openHookSQLite":       "NoFollow",
	"store.go:openPageStore":                       "NoFollow",
	"store.go:openRemoteSQLite":                    "NoFollow",
	"store.go:openSQLite":                          "NoCheckpointOnClose",
	"trial_backup.go:validateTrialBackup":          "NoFollow",
	"trial_open.go:configureTrialQueueDSN":         "NoFollow, NoCheckpointOnClose",
	"trial_open.go:trialCoreDSN":                   "NoFollow, NoCheckpointOnClose",
}

func TestSQLiteOpenSitesAndOptions(t *testing.T) {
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
	if !maps.Equal(actual, sqliteOpenSites) {
		t.Fatalf("SQLite open options differ from sqliteOpenSites\ncode: %v\ntable: %v", actual, sqliteOpenSites)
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

func directOpsSQLite(pkg, imp string) bool {
	return under(pkg, "internal/ops") && (under(imp, "database/sql") ||
		under(imp, "modernc.org/sqlite") || under(imp, module+"/"+sqliteOpenPackage))
}

func TestOpsSQLiteBoundary(t *testing.T) {
	for _, pkg := range []string{"internal/ops", "internal/ops/run"} {
		for _, imp := range []string{"database/sql", "modernc.org/sqlite", "modernc.org/sqlite/lib", module + "/internal/sqliteopen"} {
			if !directOpsSQLite(pkg, imp) {
				t.Errorf("%s accepted direct import %s", pkg, imp)
			}
		}
		if directOpsSQLite(pkg, module+"/internal/extstate") {
			t.Errorf("%s rejected the shared store", pkg)
		}
	}
	if directOpsSQLite("internal/extstate", "database/sql") {
		t.Error("the shared store must be able to open SQLite")
	}
}

const (
	colabStore     = "internal/adapters/storage/colabstore"
	colabPageStore = colabStore + "/pagestore"
)

func importsSQL(f file) bool {
	return slices.ContainsFunc(f.imports, func(imp string) bool {
		return under(imp, "database/sql") || under(imp, "modernc.org/sqlite") || under(imp, module+"/"+sqliteOpenPackage)
	})
}

// Pages’ data has one place that speaks SQL: its store. Neither a package
// that uses the store nor one that such a package imports may go around it.
// The other stores and extstate own their own databases.
func TestOnlyTheColabStoreUsesSQL(t *testing.T) {
	files := slices.DeleteFunc(load(t), func(f file) bool { return f.test })
	near := map[string]bool{}
	for _, f := range files {
		if slices.Contains(f.imports, module+"/"+colabStore) {
			near[f.pkg] = true
		}
	}
	if !near["internal/adapters/colab/serve"] || !near["internal/adapters/colab/page"] {
		t.Fatal("the serve and the page code no longer use the store", near)
	}
	for _, f := range files {
		if slices.Contains(f.imports, module+"/"+colabStore) {
			for _, imp := range f.imports {
				if target, internal := internalOf(imp); internal {
					near[target] = true
				}
			}
		}
	}
	for _, f := range files {
		if near[f.pkg] && !under(f.pkg, "internal/adapters/storage") && f.pkg != sqliteOpenPackage && !under(f.pkg, "internal/extstate") && importsSQL(f) {
			t.Errorf("%s uses SQL beside the Pages store", f.path)
		}
	}
}

// The operations on a page's blocks run wherever a page is kept, so they reach
// only the page rules.
func TestThePageOperationsKnowNoStoreFileOrHTTP(t *testing.T) {
	const operations = "internal/adapters/colab/pageops"
	allowed := []string{"internal/colabmodel", "internal/colabschema"}
	found := false
	for _, f := range load(t) {
		if f.test || f.pkg != operations {
			continue
		}
		found = true
		for _, imp := range f.imports {
			target, internal := internalOf(imp)
			if internal && !slices.Contains(allowed, target) || !internal && (strings.Contains(imp, ".") || imp == "os" || imp == "net" || under(imp, "net/http") || under(imp, "database/sql")) {
				t.Errorf("%s imports %s", f.path, imp)
			}
		}
	}
	if !found {
		t.Fatal("the page operations have moved")
	}
}

// opensColabStore names the functions of a file that refer to a store's Open.
func opensColabStore(t *testing.T, source []byte, store string) (openers []string) {
	t.Helper()
	tree, err := parser.ParseFile(token.NewFileSet(), "", source, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	name := ""
	for _, spec := range tree.Imports {
		if spec.Path.Value == strconv.Quote(module+"/"+store) {
			name = path.Base(store)
			if spec.Name != nil {
				name = spec.Name.Name
			}
		}
	}
	if name == "" {
		return nil
	}
	for _, decl := range tree.Decls {
		in := "a declaration"
		if fn, ok := decl.(*ast.FuncDecl); ok {
			in = fn.Name.Name
		}
		for node := range ast.Preorder(decl) {
			if sel, ok := node.(*ast.SelectorExpr); ok && sel.Sel.Name == "Open" {
				if x, ok := sel.X.(*ast.Ident); ok && x.Name == name {
					openers = append(openers, in)
				}
			}
		}
	}
	return openers
}

// openOwner takes the serve lock first, so a store opened there has one owner.
func TestTheColabStoreIsOpenedInOnePlace(t *testing.T) {
	for store, want := range map[string]string{colabStore: "openOwner", colabPageStore: "openPages"} {
		var found []string
		for _, f := range load(t) {
			if f.test || under(f.pkg, "test") || !slices.Contains(f.imports, module+"/"+store) {
				continue
			}
			source, err := os.ReadFile(f.path)
			if err != nil {
				t.Fatal(err)
			}
			for _, in := range opensColabStore(t, source, store) {
				found = append(found, f.pkg+"/"+filepath.Base(f.path)+" "+in)
			}
		}
		if !slices.Equal(found, []string{"internal/adapters/colab/serve/server.go " + want}) {
			t.Errorf("%s is opened in %v", store, found)
		}
	}
	for source, want := range map[string][]string{
		"import \"%s\"\nfunc a() { colabstore.Open() }":        {"a"},
		"import s \"%s\"\nvar open = s.Open":                   {"a declaration"},
		"import \"%s\"\nfunc a() { colabstore.OpenKeyring() }": nil,
	} {
		if got := opensColabStore(t, []byte("package p\n"+strings.Replace(source, "%s", module+"/"+colabStore, 1)), colabStore); !slices.Equal(got, want) {
			t.Errorf("%s: %v", source, got)
		}
	}
}

// Pages’ page store takes new pages once its owner turns it on (#8101). Only
// tests have it take every page, so no program may set one of their switches.
func TestOnlyTestsTurnTheColabPageStoreOn(t *testing.T) {
	switches := map[string]bool{"internal/adapters/colab/pageowner ForTests": false, colabPageStore + " FastForTests": false}
	for _, f := range load(t) {
		if f.test || under(f.pkg, "test") {
			continue
		}
		tree, err := parser.ParseFile(token.NewFileSet(), f.path, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for node := range ast.Preorder(tree) {
			switch n := node.(type) {
			case *ast.ValueSpec:
				for _, name := range n.Names {
					if _, known := switches[f.pkg+" "+name.Name]; known {
						switches[f.pkg+" "+name.Name] = n.Values == nil
					}
				}
			case *ast.AssignStmt:
				for _, to := range n.Lhs {
					if setsColabSwitch(to) {
						t.Errorf("%s turns the Pages page store on", f.path)
					}
				}
			case *ast.UnaryExpr:
				if n.Op == token.AND && setsColabSwitch(n.X) {
					t.Errorf("%s takes the address of a Pages page store switch", f.path)
				}
			}
		}
	}
	for name, off := range switches {
		if !off {
			t.Error("not declared, or not off at first:", name)
		}
	}
}

func setsColabSwitch(e ast.Expr) bool {
	name := identifier(e)
	if sel, ok := e.(*ast.SelectorExpr); ok {
		name = sel.Sel.Name
	}
	return name == "ForTests" || name == "FastForTests"
}

func TestLayerRules(t *testing.T) {
	for _, f := range load(t) {
		for _, imp := range f.imports {
			target, internal := internalOf(imp)
			fail := func(rule string) { t.Errorf("%s imports %s: %s", f.path, imp, rule) }

			if internal && under(target, "internal/adapters/herdr") && !f.test && f.pkg != "cmd/tmt-driver-herdr" && !under(f.pkg, "internal/adapters/herdr") {
				fail("only the Herdr executable imports the external host adapter")
			}
			if internal && under(target, "internal/adapters/rex") && !f.test && f.pkg != "internal/cli" && !under(f.pkg, "internal/adapters/rex") {
				fail("only the CLI entry, which serves the Rex driver, imports it")
			}

			// The SQLite ABI boundary may use unsafe, but not raw system calls;
			// protoc-gen-go output reads its embedded descriptor through unsafe.
			if imp == "unsafe" || imp == "syscall" || strings.HasPrefix(imp, "golang.org/x/sys") {
				generatedWire := imp == "unsafe" && under(f.pkg, "internal/wire/gen") && !f.test
				if !under(f.pkg, "internal/sys") && !(imp == "unsafe" && f.pkg == sqliteOpenPackage) && !generatedWire &&
					!(f.test && under(f.pkg, "test")) && f.pkg != "test/testend" {
					fail("unsafe requires internal/sys or sqliteopen; syscall and x/sys require internal/sys")
				}
			}
			if (imp == "modernc.org/libc" || strings.HasPrefix(imp, "modernc.org/libc/")) && f.pkg != sqliteOpenPackage {
				fail("only sqliteopen may bind the translated SQLite callback ABI")
			}
			// invoke's bounded child capture owns its process group through sys;
			// ops uses its syscall wrappers for cache locks and no-follow reads.
			if internal && under(target, "internal/sys") && !under(f.pkg, "internal/adapters") && !under(f.pkg, "internal/sys") && !under(f.pkg, "internal/invoke") && !under(f.pkg, "internal/ops") && !under(f.pkg, "internal/extstate") {
				fail("only adapters, invoke, ops and extstate import internal/sys")
			}
			if directOpsSQLite(f.pkg, imp) {
				fail("ops accesses SQLite only through internal/extstate")
			}
			// The shared SQLite opener serves exactly its named stores.
			if internal && target == sqliteOpenPackage && !under(f.pkg, sqliteOpenPackage) && !under(f.pkg, "internal/adapters/storage") && !under(f.pkg, "internal/extstate") {
				fail("only adapters/storage and extstate import internal/sqliteopen")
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
			case under(f.pkg, "internal/jobcalendar"), under(f.pkg, "internal/hostgrammar"), under(f.pkg, "internal/squadrole"),
				under(f.pkg, "internal/driverprotocol"), under(f.pkg, "internal/ptyprotocol"):
				leafOK := under(target, f.pkg) || (under(f.pkg, "internal/driverprotocol") && under(target, "internal/hostgrammar"))
				if internal && !leafOK && !(f.test && under(target, "test")) {
					fail("pure leaves import no other TMT package")
				}
				if !internal && !stdlib(imp) {
					fail("pure leaves import only the standard library")
				}
			case under(f.pkg, "internal/core"):
				if internal && !under(target, "internal/core") && !under(target, "internal/hostgrammar") && !under(target, "internal/flavor") && !under(target, "internal/squadrole") {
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
			case under(f.pkg, "internal/wire"):
				if internal && !under(target, "internal/wire") {
					fail("the generated wire imports no other TMT package")
				}
			case under(f.pkg, "internal/flavor"):
				if internal || !stdlib(imp) {
					fail("flavor is a leaf with no imports")
				}
			case sharedLeaf(f.pkg) != "":
				if internal && !leafAllows(f.pkg, target, f.test) {
					fail("shared package may not depend on this TMT package")
				}
			case under(f.pkg, "internal/output"), under(f.pkg, "internal/home"):
				if internal && !under(target, "internal/output") && !under(target, "internal/flavor") && !under(target, f.pkg) && !(f.test && under(target, "test")) {
					fail("leaf packages import no other TMT package except output and flavor")
				}
			case under(f.pkg, "internal/adapters/herdr"):
				if internal && target != "internal/adapters/herdr" && target != "internal/adapters/process" && target != "internal/adapters/release" && target != "internal/driverprotocol" && target != "internal/invoke" && target != "internal/ports" && target != "internal/sys" {
					fail("Herdr depends only on the driver protocol and its host operation helpers")
				}
			case under(f.pkg, "internal/adapters/rex"):
				// tmt itself serves this driver, so nothing here may reach TMT's
				// store, configuration or notes.
				testGuard := f.test && target == "test/clitest"
				if internal && !testGuard && target != "internal/adapters/process" && target != "internal/driverprotocol" && target != "internal/invoke" && target != "internal/ports" && target != "internal/sys" {
					fail("the Rex driver depends only on the driver protocol and its host operation helpers")
				}
			case under(f.pkg, "internal/adapters"):
				if internal && (under(target, "internal/cli") || target == "cmd/tmt") {
					fail("adapters never import the application layer")
				}
			case under(f.pkg, "cmd/release-version"):
				if !stdlib(imp) && imp != "github.com/pelletier/go-toml/v2" && imp != "github.com/pelletier/go-toml/v2/unstable" {
					fail("the private release-version helper imports only the standard library and its TOML parser")
				}
			case under(f.pkg, "cmd/tmt"):
				if internal && target != "internal/cli" {
					fail("the entry point imports only internal/cli")
				}
			case under(f.pkg, "cmd/tmt-driver-herdr"):
				if internal && target != "internal/adapters/herdr" && !(f.test && target == "test/clitest") {
					fail("the Herdr command imports only the Herdr adapter")
				}
			case under(f.pkg, "cmd/tmt-ops"):
				if internal && target != "internal/ops" && target != "internal/ops/run" {
					fail("the tmt-ops entry point imports only internal/ops and internal/ops/run")
				}
			case under(f.pkg, "internal/ops"):
				// Ops reaches Core only through public tmt commands and `tmt api`.
				for _, owner := range []string{"internal/adapters", "internal/cli", "internal/core", "internal/ports"} {
					if internal && under(target, owner) {
						fail("ops reaches Core only through the tmt process, never " + owner)
					}
				}
			}
		}
	}
}

// Dependencies outside the standard library need the lead's OK; this list is the record.
var allowedModules = []string{module, "modernc.org/", "golang.org/x/sys", "golang.org/x/term", "golang.org/x/text", "github.com/rivo/uniseg", "github.com/coder/websocket", "github.com/pelletier/go-toml/v2",
	// The browser<->tmt wire (#6938, Connect foundation; tmt-lead OK 12-11): the
	// generated messages and Connect handlers under internal/wire.
	"google.golang.org/protobuf/", "connectrpc.com/connect",
	// internal/colabmodel validates canonical Ed25519 points and rejects small-order encodings (#6938).
	"filippo.io/edwards25519",
	// The isolated Pages decoder is the only Go Yjs reader (#6938).
	"github.com/reearth/ygo/",
	// The board's message Markdown (markdown.rs over pulldown-cmark): the core
	// parser and its in-module table and footnote extensions, in internal/ops
	// only (Core OK 12-12).
	"github.com/yuin/goldmark"}

// goldmarkPackage is the core parser or one of its own packages: the AST,
// parser, text and util, and the table and footnote extensions.
func goldmarkPackage(imp string) bool {
	switch imp {
	case "github.com/yuin/goldmark", "github.com/yuin/goldmark/ast", "github.com/yuin/goldmark/parser",
		"github.com/yuin/goldmark/text", "github.com/yuin/goldmark/util", "github.com/yuin/goldmark/extension",
		"github.com/yuin/goldmark/extension/ast":
		return true
	}
	return false
}

// Pages’ offline HTML template parser (#6938, Core OK 12-16).
// Keep the exception out of the module-wide prefix list.
func pageCheckImport(pkg, imp string) bool {
	return pkg == "internal/adapters/colab/pagecheck" && (imp == "golang.org/x/net/html" || imp == "golang.org/x/net/html/atom")
}

func TestPageCheckImportScope(t *testing.T) {
	const owner = "internal/adapters/colab/pagecheck"
	for _, imp := range []string{"golang.org/x/net/html", "golang.org/x/net/html/atom"} {
		if !pageCheckImport(owner, imp) || pageCheckImport("internal/adapters/colab/page", imp) || pageCheckImport(owner+"/child", imp) {
			t.Errorf("incorrect parser scope for %s", imp)
		}
	}
	for _, imp := range []string{"golang.org/x/net", "golang.org/x/net/html/charset", "golang.org/x/net/html/atom/sub"} {
		if pageCheckImport(owner, imp) {
			t.Errorf("unexpected parser dependency %s", imp)
		}
	}
}

func TestApprovedDependencies(t *testing.T) {
	for _, f := range load(t) {
		for _, imp := range f.imports {
			if stdlib(imp) {
				continue
			}
			ok := pageCheckImport(f.pkg, imp)
			for _, allowed := range allowedModules {
				if strings.HasPrefix(imp, allowed) {
					if allowed == "filippo.io/edwards25519" && (imp != allowed || f.pkg != "internal/colabmodel") {
						continue
					}
					if allowed == "github.com/yuin/goldmark" && (f.pkg != "internal/ops" || !goldmarkPackage(imp)) {
						continue
					}
					if allowed == "github.com/reearth/ygo/" &&
						(f.pkg != "internal/adapters/colabdecoder" ||
							(imp != allowed+"crdt" && imp != allowed+"encoding")) {
						continue
					}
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
			(strings.Contains(text, "tmuxtest.RunGuarded(") || strings.Contains(text, "tmuxtest.BeginGuard(") || strings.Contains(text, "clitest.RunGuarded(") ||
				(f.pkg == "test/tmuxtest" && (strings.Contains(text, "RunGuarded(") || strings.Contains(text, "BeginGuard("))) ||
				(f.pkg == "test/clitest" && strings.Contains(text, "RunGuarded("))) {
			guarded[f.pkg] = true
		}
	}
	for pkg, imp := range need {
		if !guarded[pkg] {
			t.Errorf("%s: its tests import %s but no TestMain enters the tmux guard (tmuxtest.RunGuarded or BeginGuard)", pkg, imp)
		}
	}
}

// TestProviderGuardedPackages covers every test build that can reach invoke.
// Production imports propagate across packages. Test imports apply only to
// the package under test, since importing a package does not run its tests.
// load considers all source files, so both build flavors are covered.
func TestProviderGuardedPackages(t *testing.T) {
	const invokePackage = module + "/internal/invoke"
	files := load(t)
	importers := map[string][]string{}
	for _, f := range files {
		if !f.test {
			for _, imp := range f.imports {
				importers[imp] = append(importers[imp], module+"/"+f.pkg)
			}
		}
	}
	reachesInvoke := map[string]bool{invokePackage: true}
	queue := []string{invokePackage}
	for len(queue) > 0 {
		dependency := queue[0]
		queue = queue[1:]
		for _, importer := range importers[dependency] {
			if !reachesInvoke[importer] {
				reachesInvoke[importer] = true
				queue = append(queue, importer)
			}
		}
	}
	need, guarded := map[string]bool{}, map[string]bool{}
	for _, f := range files {
		if !f.test {
			continue
		}
		if reachesInvoke[module+"/"+f.pkg] {
			need[f.pkg] = true
		}
		for _, imp := range f.imports {
			if reachesInvoke[imp] {
				need[f.pkg] = true
			}
		}
		if !guarded[f.pkg] {
			guarded[f.pkg] = hasProviderGuard(t, f)
		}
	}
	for pkg := range need {
		if !guarded[pkg] {
			t.Errorf("%s: its test build can reach invoke; TestMain must pin private provider homes through clitest", pkg)
		}
	}
}

func hasProviderGuard(t *testing.T, f file) bool {
	const clitestPackage = module + "/test/clitest"
	tree, err := parser.ParseFile(token.NewFileSet(), f.path, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var alias string
	for _, imp := range tree.Imports {
		if imp.Path.Value == strconv.Quote(clitestPackage) {
			alias = "clitest"
			if imp.Name != nil {
				alias = imp.Name.Name
			}
		}
	}
	for _, declaration := range tree.Decls {
		fn, ok := declaration.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Name.Name != "TestMain" || fn.Body == nil {
			continue
		}
		guarded := false
		ast.Inspect(fn.Body, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, qualified := call.Fun.(*ast.SelectorExpr)
			guarded = guarded ||
				(f.pkg == "test/clitest" && identifier(call.Fun) == "RunGuarded") ||
				(qualified && alias != "" && identifier(sel.X) == alias &&
					(sel.Sel.Name == "RunGuarded" || sel.Sel.Name == "BeginProcessRoots"))
			return !guarded
		})
		return guarded
	}
	return false
}

// Process HOME and provider overrides enter production only through invoke.
func TestHomeEnvironmentAdapter(t *testing.T) {
	for _, f := range load(t) {
		if f.test || under(f.pkg, "test") || f.pkg == "internal/invoke" && filepath.Base(f.path) == "discovery.go" {
			continue
		}
		fset := token.NewFileSet()
		tree, err := parser.ParseFile(fset, f.path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		var osName string
		for _, imp := range tree.Imports {
			if imp.Path.Value == `"os"` {
				osName = "os"
				if imp.Name != nil {
					osName = imp.Name.Name
				}
			}
		}
		if osName == "" {
			continue
		}
		if osName == "." {
			t.Errorf("%s: dot importing os bypasses the environment boundary", f.path)
			continue
		}
		nonHomeCalls := map[*ast.SelectorExpr]bool{}
		ast.Inspect(tree, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) != 1 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			key, literal := call.Args[0].(*ast.BasicLit)
			if ok && literal && identifier(sel.X) == osName {
				name, err := strconv.Unquote(key.Value)
				if err == nil && name != "HOME" && !invoke.IsProviderHomeKey(name) {
					nonHomeCalls[sel] = true
				}
			}
			return true
		})
		ast.Inspect(tree, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if ok && identifier(sel.X) == osName &&
				(sel.Sel.Name == "UserHomeDir" || (sel.Sel.Name == "Getenv" || sel.Sel.Name == "LookupEnv") && !nonHomeCalls[sel]) {
				t.Errorf("%s: %s home lookup must go through invoke", fset.Position(sel.Pos()), sel.Sel.Name)
			}
			return true
		})
	}
}

// TestCoreSubprocessGuards checks the launch sites, not just the presence of
// an import. Unknown executable paths are treated as potential Core binaries.
func TestCoreSubprocessGuards(t *testing.T) {
	for _, f := range load(t) {
		if !f.test {
			continue
		}
		fset := token.NewFileSet()
		tree, err := parser.ParseFile(fset, f.path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		names := importAliases(tree)
		exec := names["os/exec"]
		if exec == "." {
			t.Errorf("%s: dot-importing os/exec hides Core launch sites", f.path)
		}
		helper := names[module+"/test/clitest"]
		guarded := make(map[*ast.Object]bool)
		var commands = make(map[*ast.CallExpr]*ast.Object)
		ast.Inspect(tree, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.AssignStmt:
				for i, rhs := range node.Rhs {
					if i >= len(node.Lhs) {
						break
					}
					object, ok := node.Lhs[i].(*ast.Ident)
					call, isCall := rhs.(*ast.CallExpr)
					if ok && object.Obj != nil && isCall {
						commands[call] = object.Obj
					}
				}
			case *ast.CallExpr:
				if sel, ok := node.Fun.(*ast.SelectorExpr); ok && helper != "" && identifier(sel.X) == helper &&
					coreStartMethod(sel.Sel.Name) && len(node.Args) == 1 {
					if object, ok := node.Args[0].(*ast.Ident); ok && object.Obj != nil {
						guarded[object.Obj] = true
					}
				}
			}
			return true
		})
		requires := make(map[*ast.Object]bool)
		ast.Inspect(tree, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			index := 0
			if sel.Sel.Name == "CommandContext" {
				index = 1
			}
			if exec != "" && identifier(sel.X) == exec && (sel.Sel.Name == "Command" || sel.Sel.Name == "CommandContext") &&
				len(call.Args) > index && !nonCoreTestExecutable(f, call.Args[index:]) {
				command := commands[call]
				if command == nil || !guarded[command] {
					t.Errorf("%s: potential Core subprocess must launch through clitest", fset.Position(call.Pos()))
				} else {
					requires[command] = true
				}
			}
			if sel.Sel.Name == "Run" && isProcessRunner(sel.X, names[module+"/internal/adapters/process"]) &&
				!knownNonCoreSpec(f, call) {
				t.Errorf("%s: bounded Core subprocess must use clitest.RunSpec", fset.Position(call.Pos()))
			}
			return true
		})
		ast.Inspect(tree, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok && coreStartMethod(sel.Sel.Name) {
				if object, ok := sel.X.(*ast.Ident); ok && requires[object.Obj] {
					t.Errorf("%s: use clitest.%s for this Core subprocess", fset.Position(sel.Pos()), sel.Sel.Name)
				}
			}
			return true
		})
	}
}

// TestFixtureCompilerEnvironmentOnlyForGo confines the pre-TestMain
// environment to the compiler command and the bounded installer compiler.
func TestFixtureCompilerEnvironmentOnlyForGo(t *testing.T) {
	const helperPackage = module + "/test/clitest"
	const compilerEnv = "FixtureCompilerEnvironment"
	for _, f := range load(t) {
		if f.pkg != "test/clitest" && !slices.Contains(f.imports, helperPackage) {
			continue
		}
		fset := token.NewFileSet()
		tree, err := parser.ParseFile(fset, f.path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		names := importAliases(tree)
		helper := names[helperPackage]
		if helper == "." {
			t.Errorf("%s: dot-importing clitest hides compiler environment use", f.path)
		}
		allowed := map[ast.Expr]bool{}
		ast.Inspect(tree, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.FuncDecl:
				if f.pkg == "test/clitest" && node.Name.Name == compilerEnv {
					allowed[node.Name] = true
				}
			case *ast.AssignStmt:
				if f.pkg == "test/clitest" && len(node.Lhs) == 1 && len(node.Rhs) == 1 {
					field, ok := node.Lhs[0].(*ast.SelectorExpr)
					get, call := node.Rhs[0].(*ast.CallExpr)
					if ok && call && field.Sel.Name == "Env" && isGoCommand(field.X, names["os/exec"]) {
						allowed[get.Fun] = true
					}
				}
			case *ast.CallExpr:
				sel, ok := node.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "Run" || !isProcessRunner(sel.X, names[module+"/internal/adapters/process"]) || len(node.Args) != 2 {
					break
				}
				spec, ok := node.Args[1].(*ast.CompositeLit)
				if !ok || !isGoToolchainPath(specField(spec, "Path"), names) {
					break
				}
				if get, ok := specField(spec, "Env").(*ast.CallExpr); ok {
					allowed[get.Fun] = true
				}
			}
			return true
		})
		ast.Inspect(tree, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.SelectorExpr:
				if helper != "" && identifier(node.X) == helper && node.Sel.Name == compilerEnv {
					if !allowed[node] {
						t.Errorf("%s: %s is restricted to an exact Go compiler invocation", fset.Position(node.Pos()), compilerEnv)
					}
					return false
				}
			case *ast.Ident:
				if f.pkg == "test/clitest" && node.Name == compilerEnv && !allowed[node] {
					t.Errorf("%s: %s is restricted to an exact Go compiler invocation", fset.Position(node.Pos()), compilerEnv)
				}
			}
			return true
		})
	}
}

func importAliases(tree *ast.File) map[string]string {
	names := make(map[string]string)
	for _, imp := range tree.Imports {
		path, _ := strconv.Unquote(imp.Path.Value)
		name := filepath.Base(path)
		if imp.Name != nil {
			name = imp.Name.Name
		}
		names[path] = name
	}
	return names
}

func isGoCommand(expr ast.Expr, execName string) bool {
	id, ok := expr.(*ast.Ident)
	if !ok || id.Obj == nil || execName == "" {
		return false
	}
	init, ok := id.Obj.Decl.(*ast.AssignStmt)
	if !ok || len(init.Lhs) != 1 || len(init.Rhs) != 1 {
		return false
	}
	call, ok := init.Rhs[0].(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || identifier(sel.X) != execName {
		return false
	}
	switch sel.Sel.Name {
	case "Command":
		return len(call.Args) > 0 && stringLiteral(call.Args[0], "go")
	case "CommandContext":
		return len(call.Args) > 1 && stringLiteral(call.Args[1], "go")
	default:
		return false
	}
}

func specField(spec *ast.CompositeLit, key string) ast.Expr {
	for _, elt := range spec.Elts {
		if field, ok := elt.(*ast.KeyValueExpr); ok && identifier(field.Key) == key {
			return field.Value
		}
	}
	return nil
}

func isGoToolchainPath(expr ast.Expr, names map[string]string) bool {
	join, ok := expr.(*ast.CallExpr)
	if !ok || len(join.Args) != 3 || !stringLiteral(join.Args[1], "bin") || !stringLiteral(join.Args[2], "go") {
		return false
	}
	pathJoin, ok := join.Fun.(*ast.SelectorExpr)
	if !ok || names["path/filepath"] == "" || identifier(pathJoin.X) != names["path/filepath"] || pathJoin.Sel.Name != "Join" {
		return false
	}
	root, ok := join.Args[0].(*ast.CallExpr)
	if !ok || len(root.Args) != 0 {
		return false
	}
	goRoot, ok := root.Fun.(*ast.SelectorExpr)
	return ok && names["runtime"] != "" && identifier(goRoot.X) == names["runtime"] && goRoot.Sel.Name == "GOROOT"
}

func stringLiteral(expr ast.Expr, value string) bool {
	literal, ok := expr.(*ast.BasicLit)
	if !ok {
		return false
	}
	text, err := strconv.Unquote(literal.Value)
	return err == nil && text == value
}

func identifier(expr ast.Expr) string {
	if id, ok := expr.(*ast.Ident); ok {
		return id.Name
	}
	return ""
}

func coreStartMethod(name string) bool {
	switch name {
	case "Run", "Start", "Output", "CombinedOutput":
		return true
	default:
		return false
	}
}

func nonCoreTestExecutable(f file, args []ast.Expr) bool {
	path := args[0]
	if literal, ok := path.(*ast.BasicLit); ok {
		value, _ := strconv.Unquote(literal.Value)
		switch value {
		case "go", "/bin/sleep", "/bin/stty", "/usr/bin/mkfifo":
			return true
		case "/bin/ps":
			// ps is the reference reader for the native process-read parity
			// tests only (#7370/#7381); Core itself never runs ps there.
			switch f.pkg + "/" + filepath.Base(f.path) {
			case "internal/sys/process_argv_test.go", "internal/sys/process_starts_test.go":
				return true
			}
		case "/bin/sh":
			switch f.pkg + "/" + filepath.Base(f.path) {
			case "test/clitest/command_test.go", "internal/sys/process_cwd_linux_test.go", "internal/sys/pty_test.go",
				"internal/adapters/process/run_test.go", "internal/adapters/runtime/incarnation_test.go",
				"internal/adapters/pty/workspace_member_test.go", "internal/cli/hook_launch_test.go",
				"internal/adapters/drivers/claude/hooks_test.go", "internal/adapters/rex/live_test.go":
				return true // shell fixtures that do not call a real Core
			}
		}
	}
	if indexed, ok := path.(*ast.IndexExpr); ok && identifier(indexed.Index) == "" {
		if base, ok := indexed.X.(*ast.SelectorExpr); ok && identifier(base.X) == "os" && base.Sel.Name == "Args" {
			if zero, ok := indexed.Index.(*ast.BasicLit); ok && zero.Value == "0" {
				return nonCoreTestReexec(f, args)
			}
		}
	}
	switch f.pkg + "/" + filepath.Base(f.path) {
	case "internal/sys/exec_test.go":
		return identifier(path) == "path" && nonCoreTestReexec(f, args)
	case "internal/adapters/pty/terminal_test.go", "internal/adapters/tmux/focus_test.go", "internal/cli/run_pty_test.go":
		return identifier(path) == "script" // terminal utility, not Core
	case "internal/cli/focus_test.go":
		sel, ok := path.(*ast.SelectorExpr)
		return ok && identifier(sel.X) == "w" && sel.Sel.Name == "script"
	case "internal/adapters/rex/live_test.go": // a private Rex server and its client, not tmt
		sel, ok := path.(*ast.SelectorExpr)
		return ok && identifier(sel.X) == "r" && sel.Sel.Name == "command"
	case sqliteOpenPackage + "/nativecompat_test.go":
		return identifier(path) == "peer" // the small Rust SQLite peer, not tmt
	default:
		return false
	}
}

// These children exercise only a syscall or an explicit private SQLite handle.
func nonCoreTestReexec(f file, args []ast.Expr) bool {
	if len(args) != 2 {
		return false
	}
	filter, ok := args[1].(*ast.BasicLit)
	if !ok {
		return false
	}
	value, _ := strconv.Unquote(filter.Value)
	switch f.pkg + "/" + filepath.Base(f.path) {
	case "internal/sys/detached_test.go":
		return value == "-test.run=^TestNewDetachedSessionChangesOnlyTheChild$"
	case "internal/sys/exec_test.go":
		return value == "-test.run=^TestExecReplacesProcess$"
	case sqliteOpenPackage + "/open_test.go":
		return value == "-test.run=^TestStockVFSProcess$"
	case "test/testend/testend_test.go":
		return value == "-test.run=^TestAStoppedTestLeavesNothing$"
	case "internal/adapters/tmux/host_guard_regression_test.go":
		return value == "-test.run=^TestInheritedHostTmuxIsDroppedAndRefusedBeforeSpawn$"
	default:
		return false
	}
}

func isProcessRunner(expr ast.Expr, name string) bool {
	value, ok := expr.(*ast.ParenExpr)
	if !ok {
		return false
	}
	composite, ok := value.X.(*ast.CompositeLit)
	if !ok {
		return false
	}
	sel, ok := composite.Type.(*ast.SelectorExpr)
	return ok && name != "" && identifier(sel.X) == name && sel.Sel.Name == "Runner"
}

func knownNonCoreSpec(f file, call *ast.CallExpr) bool {
	if len(call.Args) != 2 {
		return false
	}
	spec, ok := call.Args[1].(*ast.CompositeLit)
	if !ok {
		return false
	}
	path := specField(spec, "Path")
	if stringLiteral(path, "/bin/sh") {
		return f.pkg == "internal/adapters/channel" && filepath.Base(f.path) == "codex_supervisor_test.go"
	}
	return isGoToolchainPath(path, map[string]string{"path/filepath": "filepath", "runtime": "runtime"})
}

// Production code must never name a host directory that holds real provider
// CLIs: tests rely on PATH resolution, which the provider blocker guards, and
// an absolute provider path would bypass it.
func TestNoHardCodedProviderPaths(t *testing.T) {
	forbidden := []string{"/.local/bin", "/opt/homebrew", "/usr/local/bin", "/.npm-global", "/.bun/bin", "/.cargo/bin"}
	for _, f := range load(t) {
		if f.test || !(under(f.pkg, "internal") || under(f.pkg, "cmd")) {
			continue
		}
		source, err := os.ReadFile(f.path)
		if err != nil {
			t.Fatal(err)
		}
		text := string(source)
		if f.pkg == "internal/adapters/tick" && filepath.Base(f.path) == "start.go" {
			// The clock starts without a person's PATH and still has to find tmux.
			// Only this one line may name these folders, and a test never uses it.
			text = strings.Replace(text, "\tpackagePath = \":/opt/homebrew/bin:/usr/local/bin\"\n", "", 1)
		}
		for _, needle := range forbidden {
			if strings.Contains(text, needle) {
				t.Errorf("%s hard-codes %q; resolve provider executables through PATH or the saved preset only", f.path, needle)
			}
		}
	}
}

// TestDefaultRootWorldHasOneCaller keeps clitest's default-root opt-in, the
// one exception to explicit Core roots, to its single sanctioned pair.
func TestDefaultRootWorldHasOneCaller(t *testing.T) {
	const helperPackage = module + "/test/clitest"
	const allowed = "internal/cli/default_root_cutover_parity_test.go"
	for _, f := range load(t) {
		if !slices.Contains(f.imports, helperPackage) {
			continue
		}
		fset := token.NewFileSet()
		tree, err := parser.ParseFile(fset, f.path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		helper := importAliases(tree)[helperPackage]
		ast.Inspect(tree, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok && helper != "" && identifier(sel.X) == helper &&
				sel.Sel.Name == "NewDefaultRootWorld" && !strings.HasSuffix(filepath.ToSlash(f.path), allowed) {
				t.Errorf("%s: clitest.NewDefaultRootWorld is reserved for %s", fset.Position(sel.Pos()), allowed)
			}
			return true
		})
	}
}

// TestNoBuildSetsThePureGoUserLookup keeps every build off the build tag
// that selects os/user's pure-Go reader. invoke.HomeDir answers the
// account's home when HOME is unset or empty, as Rust's home_dir does. On
// macOS a build without cgo still asks libSystem (getpwuid_r) and finds it;
// with that tag os/user reads /etc/passwd alone, where macOS keeps no
// ordinary account, and the lookup fails for every user ("unknown userid").
func TestNoBuildSetsThePureGoUserLookup(t *testing.T) {
	tag := "osuser" + "go"
	repository := filepath.Dir(moduleRoot(t))
	for _, tree := range []string{moduleRoot(t), filepath.Join(repository, ".github"), filepath.Join(repository, "scripts")} {
		if _, err := os.Stat(tree); err != nil {
			if tree == moduleRoot(t) {
				t.Fatal(err)
			}
			// A source tree without the repository's own build files has
			// no build line of theirs to read.
			t.Logf("%s is not present: %v", tree, err)
			continue
		}
		err := filepath.WalkDir(tree, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if name := d.Name(); name == ".git" || name == "node_modules" {
					return filepath.SkipDir
				}
				return nil
			}
			// Prose may name the tag; a build line may not set it.
			if !d.Type().IsRegular() || strings.HasSuffix(path, ".md") {
				return nil
			}
			source, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if strings.Contains(string(source), tag) {
				t.Errorf("%s names the %s build tag; the account's home would not be found on macOS", path, tag)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// Only _test.go files are exempt. Include bare references as well as calls:
// the attachment reader selects a parser by assigning its function value.
func forbiddenColabV1Reference(t *testing.T, path string, source []byte) bool {
	t.Helper()
	if strings.HasSuffix(path, "_test.go") || !strings.Contains(string(source), "ParseObjectJSON") {
		return false
	}
	switch path {
	case "internal/colabmodel/attachment.go", "internal/colabmodel/publication.go",
		"internal/adapters/storage/colabstore/migrate.go":
		return false
	}
	tree, err := parser.ParseFile(token.NewFileSet(), path, source, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	var definition *ast.Ident
	if path == "internal/colabmodel/object.go" {
		for _, decl := range tree.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.Name == "ParseObjectJSON" {
				definition = fn.Name
			}
		}
	}
	for node := range ast.Preorder(tree) {
		if id, ok := node.(*ast.Ident); ok && id.Name == "ParseObjectJSON" && id != definition {
			return true
		}
	}
	return false
}

func TestColabV1ObjectParserStaysInNamedReaders(t *testing.T) {
	for _, f := range load(t) {
		if f.test {
			continue
		}
		src, err := os.ReadFile(f.path)
		if err != nil {
			t.Fatal(err)
		}
		path := f.pkg + "/" + filepath.Base(f.path)
		if forbiddenColabV1Reference(t, path, src) {
			t.Errorf("%s: ParseObjectJSON outside the Pages v1 readers", path)
		}
	}
}

func TestColabV1ObjectParserGuardProbe(t *testing.T) {
	const definition = "package colabmodel\nfunc ParseObjectJSON() {}\n"
	const alias = "package store\nvar parse = model.ParseObjectJSON"
	for _, row := range []struct {
		path, source string
		forbidden    bool
	}{
		{"internal/colabmodel/object.go", definition, false},
		{"internal/colabmodel/object.go", definition + "var parse = ParseObjectJSON", true},
		{"internal/colabmodel/other.go", "package colabmodel\nfunc read(){ParseObjectJSON()}", true},
		{"internal/adapters/storage/colabstore/migrate.go", alias, false},
		{"internal/adapters/storage/colabstore/other.go", alias, true},
		{"internal/adapters/storage/colabstore/other_test.go", alias, false},
		{"internal/other/migrate.go", alias, true},
		{"internal/other/note.go", "package other\n// ParseObjectJSON", false},
	} {
		if got := forbiddenColabV1Reference(t, row.path, []byte(row.source)); got != row.forbidden {
			t.Errorf("%s: forbidden = %t, want %t", row.path, got, row.forbidden)
		}
	}
}

// The executables with the page store on, and with Pages on the network entry
// (#8762), are for Pages’ browser tests alone: no other workflow and no other
// script may name them, so they are in no package.
func TestTestOnlyExecutablesAreNeverPackaged(t *testing.T) {
	const workflow = ".github/workflows/page-browser.yml"
	for name, may := range map[string]map[string]int{
		"unpackaged-page-store-on": {
			workflow:                    4, // build, its name, copy, chmod
			"go/scripts/build-colab.sh": -1,
		},
		"unpackaged-network-colab": {workflow: 3}, // build, copy, chmod
		"networkcolab":             {workflow: 1}, // the build tag
	} {
		t.Run(name, func(t *testing.T) { namedOnlyIn(t, name, may) })
	}
}

func namedOnlyIn(t *testing.T, name string, may map[string]int) {
	root := filepath.Join(moduleRoot(t), "..")
	for _, dir := range []string{".github", "go/scripts", "scripts", "typescript/scripts", "extensions/tmt-colab/scripts"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			got, want := strings.Count(string(data), name), may[rel]
			if want >= 0 && got != want || want < 0 && got == 0 {
				t.Errorf("%s names %s %d times, want %d", rel, name, got, want)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// Every invocation must exercise the same Go artifact that ships on a release cut.
func TestColabReleaseCutUsesShippedBinary(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(moduleRoot(t), "..", ".github", "workflows", "page-browser.yml"))
	if err != nil {
		t.Fatal(err)
	}
	workflow := string(data)
	for _, step := range []string{
		`sh go/scripts/build-colab.sh extensions/tmt-colab/typescript/app/dist go/bin/tmt-page "$(cat go/internal/colabcmd/VERSION)"`,
		`cp go/bin/tmt go/bin/tmt-remote go/bin/tmt-page "$out/real-binaries/"`,
		`sha256sum --strict --quiet --check SHA256SUMS`,
		`cp -R "$src/real-binaries" go/bin/real-binaries`,
		`TMT_COLAB_BINARY: ${{ github.workspace }}/go/bin/real-binaries/tmt-page`,
		`COLAB_SERVE_EXECUTABLE: ${{ github.workspace }}/go/bin/real-binaries/tmt-page`,
	} {
		if strings.Count(workflow, step) != 1 {
			t.Errorf("expected one shipped Pages step %q", step)
		}
	}
	lower := strings.ToLower(workflow)
	for _, marker := range []string{"rust", "cargo", "matrix.colab", "reference_sha", "id: reference", "install-colab-", "download-colab-reference"} {
		if strings.Contains(lower, marker) {
			t.Errorf("Pages must use the shipped Go product on every run, found %q", marker)
		}
	}
}
