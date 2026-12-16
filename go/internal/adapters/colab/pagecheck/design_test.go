package pagecheck

import (
	"encoding/json"
	"flag"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

var updateCatalog = flag.Bool("update-catalog", false, "refresh the page checker catalog from the checked-out design release")

func TestCatalog(t *testing.T) {
	const root = "../../../../../"
	var c designCatalog
	c.GeneratedFrom = []string{
		"extensions/tmt-colab/rust/tmt-colab/src/page_check/page_ui.json",
		"extensions/tmt-colab/contracts/vectors/page-elements-v1.json",
		"design/systems/shared-attributes.json",
		"design/systems/finding-texts.json",
	}
	for _, path := range c.GeneratedFrom {
		readJSON(t, root+path, &c)
	}
	var b struct {
		System, Version, Hash, Prefix, TokensCSS string
		Components                               []struct {
			Tag, CSS string
			Props    map[string]property
		}
	}
	const bundle = "design/systems/tmt-gui/generated/bundle.json"
	c.GeneratedFrom = append(c.GeneratedFrom, bundle)
	readJSON(t, root+bundle, &b)
	c.System, c.Version, c.Hash, c.Prefix = b.System, b.Version, b.Hash, b.Prefix
	c.Components = map[string]map[string]property{}
	c.Tokens = tokenName.FindAllString(b.TokensCSS, -1)
	for _, component := range b.Components {
		c.Components[component.Tag] = component.Props
		c.Tokens = append(c.Tokens, tokenName.FindAllString(component.CSS, -1)...)
	}
	slices.Sort(c.Tokens)
	c.Tokens = slices.Compact(c.Tokens)
	if *updateCatalog {
		raw, err := json.MarshalIndent(c, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile("catalog.json", append(raw, '\n'), 0644); err != nil {
			t.Fatal(err)
		}
		return
	}
	if !reflect.DeepEqual(c, catalog) {
		t.Fatal("catalog drift: run go test ./internal/adapters/colab/pagecheck -run '^TestCatalog$' -args -update-catalog")
	}
}

func TestDesignVectors(t *testing.T) {
	var cases []struct {
		Tag, Text, Style string
		Attrs            map[string]string
		Codes            []string
	}
	readJSON(t, vectors+"design-component-check-v1.json", &cases)
	if len(cases) < 25 {
		t.Fatal("missing design cases")
	}
	for _, c := range cases {
		src := "<meta name=\"tmt-ds\" content=\"tmt-gui\">\n"
		line := 2
		if c.Style != "" {
			src += "<style>" + c.Style + "</style>\n"
			line++
		}
		src += "<" + c.Tag
		for key, val := range c.Attrs {
			src += " " + key + "=\"" + val + "\""
		}
		src += ">" + c.Text + "</" + c.Tag + ">"
		report, err := Check(src)
		if err != nil {
			t.Fatal(err)
		}
		var codes []string
		for _, f := range report.Findings {
			codes = append(codes, f.Code)
			if f.Line != line || f.Fix == "" || strings.Contains(f.Fix, "{tag}") {
				t.Errorf("%s: %+v", src, f)
			}
		}
		if !slices.Equal(codes, c.Codes) {
			t.Errorf("%s: %v want %v", src, codes, c.Codes)
		}
	}
	var names []struct {
		Tag, Prefix, Near string
		Tags              []string
	}
	readJSON(t, vectors+"design-nearest-tag-v1.json", &names)
	if len(names) < 9 {
		t.Fatal("missing closest-name cases")
	}
	for _, c := range names {
		if got := nearest(c.Tag, c.Prefix, c.Tags); got != c.Near {
			t.Errorf("%s: %s want %s", c.Tag, got, c.Near)
		}
	}
}

func TestRepairUsesLiteralAttributeValue(t *testing.T) {
	report, err := Check(`<meta name="tmt-ds" content="tmt-gui"><tmt-ui-button variant='{allowed}"'></tmt-ui-button>`)
	if err != nil || len(report.Findings) != 1 {
		t.Fatalf("%v %v", report.Findings, err)
	}
	f := report.Findings[0]
	if f.Code != "invalid-ds-prop" || !strings.Contains(f.Fix, `variant="{allowed}"".`) || !strings.Contains(f.Fix, "default, outline, secondary, ghost, destructive, link") {
		t.Fatal(f)
	}
}
