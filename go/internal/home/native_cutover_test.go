package home

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestClassifyNativeRootCutoverPrivateSelection(t *testing.T) {
	for _, test := range []struct {
		name, xdg, preferred, legacy, want string
	}{
		{name: "absent"},
		{name: "preferred", preferred: "directory", want: ".config/tmux-team"},
		{name: "legacy without preferred", legacy: "directory", want: ".tmux-team"},
		{name: "legacy configured", preferred: "directory", legacy: "configured", want: ".tmux-team"},
		{name: "both configured", preferred: "configured", legacy: "configured", want: ".config/tmux-team"},
		{name: "xdg excludes legacy", xdg: "xdg", legacy: "configured"},
		{name: "xdg takes precedence", xdg: "xdg", preferred: "directory", legacy: "configured", want: "xdg/tmux-team"},
	} {
		t.Run(test.name, func(t *testing.T) {
			world := t.TempDir()
			base := ".config"
			if test.xdg != "" {
				base = test.xdg
			}
			preferred := filepath.Join(world, base, "tmux-team")
			legacy := filepath.Join(world, ".tmux-team")
			for _, fixture := range []struct{ path, state string }{{preferred, test.preferred}, {legacy, test.legacy}} {
				if fixture.state == "" {
					continue
				}
				if err := os.MkdirAll(fixture.path, 0700); err != nil {
					t.Fatal(err)
				}
				if fixture.state == "configured" {
					if err := os.WriteFile(filepath.Join(fixture.path, "config.json"), []byte("{}"), 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
			current := filepath.Join(world, base, "tmt")
			got, err := classifyNativeRootCutover(envOf(map[string]string{"XDG_CONFIG_HOME": test.xdg}),
				world, world, os.Stat, os.Lstat)
			var want *nativeRootCutover
			if test.want != "" {
				want = &nativeRootCutover{former: filepath.Join(world, test.want), current: current}
			}
			if err != nil || (got == nil) != (want == nil) || got != nil &&
				(got.former != want.former || got.current != want.current || !got.source.IsDir()) {
				t.Fatalf("candidate = %+v (%v), want %+v", got, err, want)
			}
			if _, err := os.Lstat(current); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("current directory was created: %v", err)
			}
			for _, fixture := range []struct{ path, state string }{{preferred, test.preferred}, {legacy, test.legacy}} {
				if fixture.state == "configured" {
					if body, err := os.ReadFile(filepath.Join(fixture.path, "config.json")); err != nil || string(body) != "{}" {
						t.Fatalf("former config changed: %q (%v)", body, err)
					}
				}
			}
		})
	}
}

func TestClassifyNativeRootCutoverDatabaseInspectionOrder(t *testing.T) {
	world := t.TempDir()
	current := filepath.Join(world, ".config", "tmt")
	former := filepath.Join(world, ".config", "tmux-team")
	inspect := []string{
		current,
		filepath.Join(current, "tmt.db"),
		filepath.Join(current, "tmux-team.db"),
		filepath.Join(former, "tmt.db"),
		filepath.Join(former, "tmux-team.db"),
	}
	denied := errors.New("fixture denied inspection")
	for _, test := range []struct {
		name     string
		present  string
		fail     string
		last     int
		explicit string
		wantErr  string
	}{
		{name: "explicit bypass", explicit: "selected", last: -1},
		{name: "current database", present: inspect[1], last: 1},
		{name: "former basename in current root", present: inspect[2], last: 2},
		{name: "competing database", present: inspect[3], last: 3, wantErr: competingNativeCutoverText(current, former, inspect[3])},
		{name: "competing former basename", present: inspect[4], last: 4, wantErr: competingNativeCutoverText(current, former, inspect[4])},
		{name: "destination inspection failed", fail: inspect[0], last: 0, wantErr: "Cannot inspect " + current + ": " + denied.Error()},
		{name: "database inspection failed", fail: inspect[2], last: 2, wantErr: "Cannot inspect " + inspect[2] + ": " + denied.Error()},
		{name: "sibling inspection failed", fail: inspect[3], last: 3, wantErr: "Cannot inspect " + inspect[3] + ": " + denied.Error()},
		{name: "no database", last: 4},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls []string
			stat := func(path string) (fs.FileInfo, error) {
				t.Fatalf("unexpected following inspection of %s", path)
				return nil, nil
			}
			lstat := func(path string) (fs.FileInfo, error) {
				calls = append(calls, path)
				switch path {
				case test.fail:
					return nil, denied
				case current, test.present:
					return nil, nil
				default:
					return nil, fs.ErrNotExist
				}
			}
			got, err := classifyNativeRootCutover(envOf(map[string]string{"TMT_HOME": test.explicit}), world, world, stat, lstat)
			if got != nil || (err == nil) != (test.wantErr == "") || err != nil && err.Error() != test.wantErr {
				t.Fatalf("candidate = %+v (%v), want no candidate and error %q", got, err, test.wantErr)
			}
			if len(calls) != test.last+1 || len(calls) > 0 && !reflect.DeepEqual(calls, inspect[:test.last+1]) {
				t.Fatalf("lstat order = %v, want %v", calls, inspect[:test.last+1])
			}
		})
	}
}

func competingNativeCutoverText(current, former, database string) string {
	return fmt.Sprintf("Refusing to initialize %s/tmt.db while the former database %s exists. Move the current Core data directory %s aside first, then move the former Core data directory %s to %s as a whole before retrying.",
		current, database, current, former, current)
}

func TestClassifyNativeRootCutoverRefusesUnsafeFormer(t *testing.T) {
	for _, kind := range []string{"file", "symlink", "inspection failure"} {
		t.Run(kind, func(t *testing.T) {
			world := t.TempDir()
			base := filepath.Join(world, "xdg")
			current, former := filepath.Join(base, "tmt"), filepath.Join(base, "tmux-team")
			if err := os.MkdirAll(base, 0700); err != nil {
				t.Fatal(err)
			}
			var err error
			switch kind {
			case "file":
				err = os.WriteFile(former, []byte("keep"), 0600)
			case "symlink":
				err = os.Symlink(world, former)
			}
			if err != nil {
				t.Fatal(err)
			}
			wantDetail := "former default is not a directory"
			lstat := os.Lstat
			if kind == "inspection failure" {
				wantDetail = "fixture denied inspection"
				lstat = func(path string) (fs.FileInfo, error) {
					if path == former {
						return nil, errors.New(wantDetail)
					}
					return os.Lstat(path)
				}
			}
			got, err := classifyNativeRootCutover(envOf(map[string]string{"XDG_CONFIG_HOME": base}), world, world, os.Stat, lstat)
			want := fmt.Sprintf("Cannot move Core data directory %s to %s: %s. Refusing to initialize separate state.", former, current, wantDetail)
			if got != nil || err == nil || err.Error() != want {
				t.Fatalf("candidate = %+v (%v), want %q", got, err, want)
			}
			if _, err := os.Lstat(current); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("destination was created: %v", err)
			}
			switch kind {
			case "file":
				if body, err := os.ReadFile(former); err != nil || string(body) != "keep" {
					t.Fatalf("former bytes changed: %q (%v)", body, err)
				}
			case "symlink":
				if link, err := os.Readlink(former); err != nil || link != world {
					t.Fatalf("former link changed: %q (%v)", link, err)
				}
			}
		})
	}
}
