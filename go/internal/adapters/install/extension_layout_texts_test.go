package install

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// Native's prefix-based inspection (native_install/managed.rs
// inspect_product_prefix :68-70) admits the layout first
// (publication.rs existing_identity :91-115): the prefix, then lib, bin,
// the product's directory and its releases, each a real directory.
// Anything else there is "Native installation directory is occupied by
// another entry." (directory :60-75) and a missing one is the io error.
// Go refused the same states with "invalid native extension installation"
// and with os.Lstat's own text.
//
// Every path is below t.TempDir, the function resolves no home and writes
// nothing.
func TestExtensionLayoutRefusalsUseNativeTexts(t *testing.T) {
	const occupied = "Native installation directory is occupied by another entry."
	const missing = "No such file or directory (os error 2)"
	for _, row := range []struct {
		name   string
		break_ func(t *testing.T, prefix, elsewhere string)
		want   string
	}{
		{"lib is a link", func(t *testing.T, prefix, elsewhere string) { relink(t, filepath.Join(prefix, "lib"), elsewhere) }, occupied},
		{"the product directory is a link", func(t *testing.T, prefix, elsewhere string) {
			relink(t, filepath.Join(prefix, "lib", "tmt-ops"), elsewhere)
		}, occupied},
		{"releases is a link", func(t *testing.T, prefix, elsewhere string) {
			relink(t, filepath.Join(prefix, "lib", "tmt-ops", "releases"), elsewhere)
		}, occupied},
		{"bin is a file", func(t *testing.T, prefix, _ string) {
			if err := os.RemoveAll(filepath.Join(prefix, "bin")); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(prefix, "bin"), nil, 0600); err != nil {
				t.Fatal(err)
			}
		}, occupied},
		{"releases is missing", func(t *testing.T, prefix, _ string) {
			if err := os.Remove(filepath.Join(prefix, "lib", "tmt-ops", "releases")); err != nil {
				t.Fatal(err)
			}
		}, missing},
		// Native looks at bin before the product's directory.
		{"bin is missing and the product directory is a file", func(t *testing.T, prefix, _ string) {
			if err := os.RemoveAll(filepath.Join(prefix, "bin")); err != nil {
				t.Fatal(err)
			}
			if err := os.RemoveAll(filepath.Join(prefix, "lib", "tmt-ops")); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(prefix, "lib", "tmt-ops"), nil, 0600); err != nil {
				t.Fatal(err)
			}
		}, missing},
	} {
		t.Run(row.name, func(t *testing.T) {
			world, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			prefix, elsewhere := filepath.Join(world, "prefix"), filepath.Join(world, "elsewhere")
			for _, dir := range []string{filepath.Join(prefix, "bin"), filepath.Join(prefix, "lib", "tmt-ops", "releases")} {
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			row.break_(t, prefix, elsewhere)
			_, err = inspectExtensionReceipt(prefix, "ops")
			if err == nil || err.Error() != row.want {
				t.Fatalf("inspection = %v\n  want %s", err, row.want)
			}
			// The use check and the use rows ask the error whether the
			// product is missing: the native text keeps its cause.
			if errors.Is(err, fs.ErrNotExist) != (row.want == missing) {
				t.Fatalf("errors.Is(%v, fs.ErrNotExist) = %t", err, row.want != missing)
			}
		})
	}
}

// relink moves a directory aside and leaves a link to it in its place.
func relink(t *testing.T, path, elsewhere string) {
	t.Helper()
	if err := os.Rename(path, elsewhere); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, path); err != nil {
		t.Fatal(err)
	}
}
