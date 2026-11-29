//go:build darwin || linux

package cli

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

const (
	testChannelBinding    = "11111111-1111-4111-8111-111111111111"
	testChannelGeneration = "22222222-2222-4222-8222-222222222222"
)

func privateChannelRoot(t *testing.T) home.Root {
	t.Helper()
	world := t.TempDir()
	t.Setenv("HOME", filepath.Join(world, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(world, "xdg"))
	t.Setenv("TMT_HOME", filepath.Join(world, "native"))
	t.Setenv(flavor.EnvHome, filepath.Join(world, "state"))
	root, err := home.Resolve(os.LookupEnv, filepath.Join(world, "home"))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func TestChannelExactAbsentSelectorsDoNotCreateState(t *testing.T) {
	root := privateChannelRoot(t)
	app := application{}
	assertResponse(t, app, []string{"channel", "inspect", "--binding", testChannelBinding, "--json"}, 0,
		map[string]any{"bindingId": testChannelBinding, "enrollments": []any{}})
	assertResponse(t, app, []string{"channel", "recover", "--binding", testChannelBinding, "--generation", testChannelGeneration, "--json"}, 0,
		map[string]any{"bindingId": testChannelBinding, "generation": testChannelGeneration, "recovered": false})
	assertResponse(t, app, []string{"channel", "inspect", "--binding", "invalid", "--json"}, 1,
		map[string]any{"error": map[string]any{
			"code": "USAGE_ERROR", "message": "--binding takes the UUID that talk or " + flavor.Binary + ` channel inspect printed, not "invalid".`,
		}})
	if _, err := os.Lstat(root.Dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("exact selectors created state: %v", err)
	}
}

func TestChannelInspectAndRecoverExactAbandonedGeneration(t *testing.T) {
	root := privateChannelRoot(t)
	dir := channel.ClaudeDirectory(root)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(dir, testChannelBinding+".json")
	body := fmt.Sprintf(`{"version":1,"bindingId":%q,"generation":%q,"launchOwner":{"pid":1073741824,"start":"ps-v1:Sat Jan 1 00:00:00 2000"},"claude":null}`,
		testChannelBinding, testChannelGeneration)
	if err := os.WriteFile(record, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	app := application{}
	var out, diagnostic bytes.Buffer
	if status := app.run(t.Context(), []string{"channel", "inspect", "--binding", testChannelBinding}, &out, &diagnostic); status != 0 ||
		diagnostic.Len() != 0 || !strings.Contains(out.String(), "unconfirmed") ||
		!strings.Contains(out.String(), flavor.Binary+" channel recover --binding "+testChannelBinding+" --generation "+testChannelGeneration) {
		t.Fatalf("inspection exit %d, stdout %q, stderr %q", status, &out, &diagnostic)
	}
	if got, err := os.ReadFile(record); err != nil || string(got) != body {
		t.Fatalf("inspection altered the record: %q %v", got, err)
	}
	wrongGeneration := "33333333-3333-4333-8333-333333333333"
	assertResponse(t, app, []string{"channel", "recover", "--binding", testChannelBinding, "--generation", wrongGeneration, "--json"}, 1,
		map[string]any{"error": map[string]any{
			"code":       "CHANNEL_ENROLLMENT_CHANGED",
			"message":    fmt.Sprintf("Binding %s's claude enrollment is generation %s, not %s. Nothing was removed.", testChannelBinding, testChannelGeneration, wrongGeneration),
			"suggestion": "Check it with: " + flavor.Binary + " channel inspect --binding " + testChannelBinding,
		}})
	args := []string{"channel", "recover", "--binding", testChannelBinding, "--generation", testChannelGeneration, "--json"}
	assertResponse(t, app, args, 0, map[string]any{
		"bindingId": testChannelBinding, "generation": testChannelGeneration, "recovered": true,
		"driver": "claude", "removed": []any{record}, "kept": []any{},
	})
	if _, err := os.Lstat(record); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("recovery did not remove the exact record: %v", err)
	}
	assertResponse(t, app, args, 0, map[string]any{
		"bindingId": testChannelBinding, "generation": testChannelGeneration, "recovered": false,
	})
	if _, err := os.Lstat(root.Database); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("exact recovery created a database: %v", err)
	}
}
