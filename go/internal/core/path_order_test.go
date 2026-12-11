package core

import "testing"

// Rust's Path ordering is by components (std::path, "impl Ord for Path");
// native relies on it wherever it sorts a Vec<PathBuf> or a struct that
// holds one (setup/record.rs RecordedHooks :17-26, owned.rs owned_by
// :946-961). These rows are that documented rule, not a run of native.
func TestComparePathsOrdersByComponents(t *testing.T) {
	for _, row := range []struct {
		a, b string
		want int
	}{
		{"/h/.claude/settings.json", "/h/.claude-work/settings.json", -1},
		{"/h/a/z", "/h/a b/z", -1},
		{"/h/a/z", "/h/a.b/z", -1},
		{"/h/a/z", "/h/a+b/z", -1},
		{"/h/a", "/h/a/b", -1},
		{"/h/b", "/h/a/z", 1},
		{"/h/a", "/h/a", 0},
		{"/h//a/", "/h/a", 0},
		{"/h/./a", "/h/a", 0},
		{"/h/../a", "/h/a", -1},
		{"a", "/a", 1},
		{"./a", "a", -1},
	} {
		if got := ComparePaths(row.a, row.b); got != row.want {
			t.Errorf("ComparePaths(%q, %q) = %d, want %d", row.a, row.b, got, row.want)
		}
		if got := ComparePaths(row.b, row.a); got != -row.want {
			t.Errorf("ComparePaths(%q, %q) = %d, want %d", row.b, row.a, got, -row.want)
		}
	}
}
