package ops

import "testing"

func TestTOMLKeepsOrderTypesAndRefusesDuplicates(t *testing.T) {
	doc, err := ParseTOML(`me = "ada"
z = 1
[squad.product]
layout = "team"
rows.columns = ["a", "b"]
inline = { b = 2, a = 1.5 }
[[squad.product.section]]
name = "one"
[[squad.product.section]]
name = "two"
[board]
when = 2026-12-11
`)
	if err != nil {
		t.Fatal(err)
	}
	if got := doc.Keys(); len(got) != 4 || got[0] != "me" || got[1] != "z" || got[2] != "squad" || got[3] != "board" {
		t.Fatalf("keys = %v", got)
	}
	product, _ := TableLike(doc.Get("squad").(*TOMLTable).Get("product"))
	if product.Get("layout") != "team" || product.Keys()[1] != "rows" {
		t.Fatalf("product = %v", product.Keys())
	}
	inline := product.Get("inline").(*TOMLTable)
	if !inline.Inline || inline.Keys()[0] != "b" || inline.Get("a") != 1.5 || inline.Get("b") != int64(2) {
		t.Fatalf("inline = %+v", inline)
	}
	sections := product.Get("section").(TOMLArrayOfTables)
	if len(sections) != 2 || sections[1].Get("name") != "two" {
		t.Fatalf("sections = %+v", sections)
	}
	if doc.Get("board").(*TOMLTable).Get("when") != TOMLDatetime("2026-12-11") {
		t.Fatal("datetime")
	}
	for _, bad := range []string{"a = 1\na = 2", "[x]\n[x]", "a = { b = 1 }\n[a]", "a = 1\na.b = 2", "a = "} {
		if _, err := ParseTOML(bad); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
	if _, err := ParseTOML("[a.b]\n[a]\nc = 1"); err != nil {
		t.Errorf("implicit table defined later: %v", err)
	}
}
