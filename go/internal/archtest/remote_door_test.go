package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const doorPackage = "internal/adapters/remote/door"

// Only tmt-remote can open a door: a clock, the board, Digest and Colab do not
// even contain the code.
func TestOnlyRemoteContainsTheDoor(t *testing.T) {
	imports := map[string][]string{}
	for _, f := range load(t) {
		if f.test {
			continue
		}
		for _, name := range f.imports {
			if name, ok := strings.CutPrefix(name, module+"/"); ok {
				imports[f.pkg] = append(imports[f.pkg], name)
			}
		}
	}
	contains := func(command string) bool {
		seen, queue := map[string]bool{}, []string{command}
		for len(queue) > 0 {
			dir := queue[0]
			queue = queue[1:]
			if dir == doorPackage {
				return true
			}
			if seen[dir] {
				continue
			}
			seen[dir] = true
			queue = append(queue, imports[dir]...)
		}
		return false
	}
	commands := 0
	for dir := range imports {
		if !strings.HasPrefix(dir, "cmd/") {
			continue
		}
		commands++
		if got, want := contains(dir), dir == "cmd/tmt-remote"; got != want {
			t.Errorf("%s contains the Remote door = %t; want %t", dir, got, want)
		}
	}
	if commands < 5 {
		t.Fatalf("found only %d commands", commands)
	}
}

// Each listener in the door package starts in one of the two functions that
// only Admission calls.
func TestEveryDoorListenerNeedsAdmission(t *testing.T) {
	calls := map[string][]string{}
	for _, f := range load(t) {
		if f.pkg != doorPackage || f.test {
			continue
		}
		syntax, err := parser.ParseFile(token.NewFileSet(), f.path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, declaration := range syntax.Decls {
			function, ok := declaration.(*ast.FuncDecl)
			if !ok {
				continue
			}
			ast.Inspect(function, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if !ok {
					return true
				}
				name := ""
				switch target := call.Fun.(type) {
				case *ast.Ident:
					name = target.Name
				case *ast.SelectorExpr:
					name = target.Sel.Name
				}
				if name == "bind" || name == "bindLoopback" || strings.HasPrefix(name, "Listen") {
					calls[name] = append(calls[name], filepath.Base(f.path)+":"+function.Name.Name)
				}
				return true
			})
		}
	}
	for name, want := range map[string]string{
		"bindLoopback": "admission.go:Loopback",
		"bind":         "admission.go:Network",
	} {
		if got := strings.Join(calls[name], " "); got != want {
			t.Errorf("%s is called from %q; want %q", name, got, want)
		}
		delete(calls, name)
	}
	for name, callers := range calls {
		for _, caller := range callers {
			if !slices.Contains([]string{"http.go:bindLoopback", "network.go:bind"}, caller) {
				t.Errorf("%s calls %s without admission", caller, name)
			}
		}
	}
}

// The outgoing line answers one question. It cannot reach a door, an operation, a
// page or a store of this computer, so nothing that comes over it can either. The
// door, which lets requests in, does not know the line.
func TestTheOutgoingLineAndTheDoorAreApart(t *testing.T) {
	const line = "internal/adapters/remote/line"
	lines, doors := 0, 0
	for _, f := range load(t) {
		if f.test {
			continue
		}
		switch f.pkg {
		case line:
			lines++
			for _, name := range f.imports {
				if strings.HasPrefix(name, module+"/") || slices.Contains([]string{"os", "os/exec", "net", "syscall"}, name) {
					t.Errorf("%s imports %s", f.path, name)
				}
			}
		case doorPackage:
			doors++
			if slices.Contains(f.imports, module+"/"+line) {
				t.Errorf("%s imports the line", f.path)
			}
		}
	}
	if lines == 0 || doors == 0 {
		t.Fatalf("found %d files of the line and %d of the door", lines, doors)
	}
}
