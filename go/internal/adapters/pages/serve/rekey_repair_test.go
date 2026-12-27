package serve

import (
	"strings"
	"testing"
)

// Rust's repair vectors: exact full and short image sources change; text
// that only mentions a reference, other attributes and every other byte
// stay.
func TestRepairReferencesChangesOnlyImageSources(t *testing.T) {
	const old, new = "20000000-0000-4000-8000-000000000092", "30000000-0000-4000-8000-000000000092"
	source := "é\n<img src='colab-attachment:" + old + "'><img src=\"colab-attachment:20000000\"> xcolab-attachment:" + old + " colab-attachment:" + old + ".png colab-attachment:" + old + "?x colab-attachment:200000000 colab-attachment:" + new + " 🦀"
	want := strings.Replace(source, "'colab-attachment:"+old+"'", "'colab-attachment:"+new+"'", 1)
	want = strings.Replace(want, "\"colab-attachment:20000000\"", "\"colab-attachment:"+new+"\"", 1)
	if got, ok := repairReferences(source, old, new, true); !ok || got != want {
		t.Fatal(ok, got)
	}
	if got, ok := repairReferences("unrelated é 🦀", old, new, true); !ok || got != "unrelated é 🦀" {
		t.Fatal(ok, got)
	}
	// Without the short form, the prefix reference stays.
	if got, ok := repairReferences(source, old, new, false); !ok || !strings.Contains(got, "\"colab-attachment:20000000\"") {
		t.Fatal(ok, got)
	}
	// A reference inside a comment is inert; an unterminated tag refuses.
	if got, ok := repairReferences("<!-- <img src=\"colab-attachment:"+old+"\"> -->", old, new, true); !ok || strings.Contains(got, new) {
		t.Fatal(ok, got)
	}
	if _, ok := repairReferences("<img src=\"colab-attachment:"+old, old, new, true); ok {
		t.Fatal("an unterminated tag was repaired")
	}
}
