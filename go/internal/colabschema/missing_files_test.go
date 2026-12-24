package colabschema

import (
	"slices"
	"testing"
)

func TestMissingFilesAreNamedAsThePageNamesThem(t *testing.T) {
	const here, away = "30000000-0000-4000-8000-000000000001", "40000000-0000-4000-8000-000000000001"
	shows := func(name, id string) fieldsMap {
		return fieldsMap{"type": "image", "props": fieldsMap{"files": []any{fieldsMap{"name": name, "href": "colab-attachment:" + id}}}}
	}
	deleted := shows("old.txt", "50000000-0000-4000-8000-000000000001")
	deleted["deleted"] = "1"
	blocks := fieldsMap{"a": shows("a.txt", here), "b": shows("b.txt", away), "c": shows("short.txt", here[:8]), "d": deleted,
		"e": fieldsMap{"type": "image", "props": fieldsMap{"images": []any{fieldsMap{"src": "colab-attachment:60000000-0000-4000-8000-000000000001"}}}}}
	if got := MissingFiles(blocks, []string{here}); !slices.Equal(got, []string{"60000000-0000-4000-8000-000000000001", "b.txt"}) {
		t.Fatal(got)
	}
}
