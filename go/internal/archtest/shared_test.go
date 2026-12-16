package archtest

import "testing"

// Shared runtime packages cannot acquire a product dependency. The transport
// and its wire package share one root. Only the effectful leaves reach sys.
func sharedLeaf(pkg string) string {
	for _, root := range []string{"internal/clistyle", "internal/extobjects", "internal/colabmodel", "internal/extstate", "internal/invoke", "internal/adapters/extserve"} {
		if under(pkg, root) {
			return root
		}
	}
	return ""
}

func leafAllows(pkg, target string, test bool) bool {
	root := sharedLeaf(pkg)
	if under(target, root) {
		return true
	}
	if test && root != "internal/extobjects" && under(target, "test") {
		return true
	}
	switch root {
	case "internal/extstate":
		return target == "internal/sys" || target == sqliteOpenPackage
	case "internal/invoke", "internal/adapters/extserve":
		return target == "internal/sys"
	default:
		return false
	}
}

func TestSharedLeafBoundaries(t *testing.T) {
	for _, pkg := range []string{"internal/clistyle", "internal/extobjects/carrier", "internal/colabmodel", "internal/extstate", "internal/invoke", "internal/adapters/extserve"} {
		if sharedLeaf(pkg) == "" || !leafAllows(pkg, pkg, false) {
			t.Errorf("unrecognized leaf %s", pkg)
		}
		for _, bad := range []string{"internal/core", "internal/adapters/storage", "internal/output", "internal/flavor", "test/clitest", sharedLeaf(pkg) + "extra"} {
			if leafAllows(pkg, bad, false) {
				t.Errorf("%s admitted %s", pkg, bad)
			}
		}
		sys := pkg == "internal/extstate" || pkg == "internal/invoke" || pkg == "internal/adapters/extserve"
		if leafAllows(pkg, "internal/sys", false) != sys || leafAllows(pkg, sqliteOpenPackage, false) != (pkg == "internal/extstate") {
			t.Errorf("wrong system or SQLite permission for %s", pkg)
		}
	}
	if !leafAllows("internal/extobjects/carrier", "internal/extobjects", false) || leafAllows("internal/extobjects", "test/clitest", true) {
		t.Fatal("transport no longer isolated with its wire package")
	}
}
