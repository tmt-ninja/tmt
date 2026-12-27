package colabmodel

import (
	"bytes"
	"testing"
)

func TestAPageViewOpensOnlyForTheStateItWasSealedFor(t *testing.T) {
	right := PageViewContext{Space: "space", Page: "page", Epoch: 3, Name: "content"}
	secret, body := [32]byte{1}, []byte("the page")
	sealed, err := SealPageView(right, secret, body)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := OpenPageView(right, secret, sealed); err != nil || !bytes.Equal(got, body) {
		t.Fatalf("%q %v", got, err)
	}
	again, err := SealPageView(right, secret, body)
	if err != nil || bytes.Equal(again, sealed) || bytes.Contains(sealed, body) {
		t.Fatal("a seal was repeated or shows its text", err)
	}
	for name, change := range map[string]func(*PageViewContext){
		"space": func(c *PageViewContext) { c.Space = "other" },
		"page":  func(c *PageViewContext) { c.Page = "other" },
		"epoch": func(c *PageViewContext) { c.Epoch = 4 },
		"name":  func(c *PageViewContext) { c.Name = "other" },
		"split": func(c *PageViewContext) { c.Space, c.Page = "spacep", "age" },
	} {
		other := right
		change(&other)
		if _, err := OpenPageView(other, secret, sealed); err == nil {
			t.Errorf("opened for another %s", name)
		}
	}
	if _, err := OpenPageView(right, [32]byte{2}, sealed); err == nil {
		t.Error("opened with another secret")
	}
	for at := range sealed {
		bad := bytes.Clone(sealed)
		bad[at] ^= 1
		if _, err := OpenPageView(right, secret, bad); err == nil {
			t.Fatalf("opened with byte %d changed", at)
		}
		if _, err := OpenPageView(right, secret, sealed[:at]); err == nil {
			t.Fatalf("opened %d bytes", at)
		}
	}
}
