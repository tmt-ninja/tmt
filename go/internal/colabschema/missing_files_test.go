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

func TestRenamedFilesAreFoundWhereverABlockNamesThem(t *testing.T) {
	const old, now, other = "30000000-0000-4000-8000-000000000001", "40000000-0000-4000-8000-000000000001", "50000000-0000-4000-8000-000000000001"
	blocks := fieldsMap{
		"a": fieldsMap{"type": "image", "props": fieldsMap{"images": []any{fieldsMap{"src": "colab-attachment:" + old}, fieldsMap{"src": "colab-attachment:" + other}}}},
		"b": fieldsMap{"type": "mockup", "props": fieldsMap{"markup": `<img src="colab-attachment:` + old[:8] + `"><img src="colab-attachment:` + old + `">`}},
		"c": fieldsMap{"type": "paragraph", "text": fieldsMap{"s": "colab-attachment:" + old}},
	}
	got := RenameFiles(blocks, map[string]string{old: now})
	if missing := MissingFiles(got, []string{now, other}); len(missing) != 0 {
		t.Fatal(missing)
	}
	if markup := obj(obj(got["b"])["props"])["markup"]; markup != `<img src="colab-attachment:`+now[:8]+`"><img src="colab-attachment:`+now+`">` {
		t.Fatal(markup)
	}
	if obj(obj(got["c"])["text"])["s"] != "colab-attachment:"+old || len(MissingFiles(blocks, []string{old, other})) != 0 {
		t.Fatal("what a person wrote, or the given page, changed")
	}
}
