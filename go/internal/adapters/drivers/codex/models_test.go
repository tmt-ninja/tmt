//go:build darwin || linux

package codex

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// Maps drivers/codex/models.rs::listed_slugs_come_from_the_cache_in_file_order
// and an_unusable_cache_falls_back_to_the_maintained_lists.
func TestLaunchModelsUsesOnlyListedSlugsInCacheOrder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", home)
	models, fromProvider, err := LaunchModels()
	if err != nil || fromProvider || len(models) != 11 || models[0] != "gpt-6.3-astra" {
		t.Fatalf("missing cache: %v, %v, %v", models, fromProvider, err)
	}
	fallback := models

	path := filepath.Join(home, "models_cache.json")
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"models":[{"slug":"second","visibility":"list","unknown":true},
		{"slug":"hidden","visibility":"hide"},{"slug":"first","visibility":"list"},
		{"slug":"second","visibility":"list"},{"slug":"","visibility":"list"}]}`)
	models, fromProvider, err = LaunchModels()
	if err != nil || !fromProvider || !slices.Equal(models, []string{"second", "first"}) {
		t.Fatalf("listed models: %v, %v, %v", models, fromProvider, err)
	}

	write(`{"models":[{"slug":"valid","visibility":"list"},{"visibility":"list"}]}`)
	models, fromProvider, err = LaunchModels()
	if err != nil || fromProvider || !slices.Equal(models, fallback) {
		t.Fatalf("invalid cache: %v, %v, %v", models, fromProvider, err)
	}
}
