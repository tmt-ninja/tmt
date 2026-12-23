package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

func TestServiceModeNeverGuesses(t *testing.T) {
	for body, want := range map[string]string{
		"":                              "auto",
		`{}`:                            "auto",
		`{"service":{"future":1}}`:      "auto",
		`{"service":{"mode":"auto"}}`:   "auto",
		`{"service":{"mode":"manual"}}`: "manual",
		`{"service":{"mode":"Manual"}}`: "",
		`{"service":{"mode":null}}`:     "",
		`{"service":{"mode":false}}`:    "",
		`{"service":"manual"}`:          "",
		`{"service":{"mode":"manual"}`:  "",
	} {
		root := home.Root{Dir: t.TempDir()}
		root.Config = filepath.Join(root.Dir, "config.json")
		if body != "" {
			if err := os.WriteFile(root.Config, []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if got, err := ServiceMode(root); got != want || (err == nil) != (want != "") {
			t.Errorf("%s = %q, %v; want %q", body, got, err, want)
		}
	}
}
