//go:build (darwin || linux) && nativecompat && !trial

package install

import "os"

func init() {
	readInstalledOfflineCurrent = func(layout *os.Root, prefix string) error {
		releases, err := layout.OpenRoot("releases")
		if err != nil {
			return err
		}
		defer releases.Close()
		_, err = readOfflineCLICurrent(layout, releases, prefix, true)
		return err
	}
}
