//go:build nativecompat && !trial

package remotestore

import "github.com/tmt-ninja/tmt/go/internal/sys"

func publishObjectFile(part, path string) error {
	return sys.RenameNoReplace(part, path)
}
