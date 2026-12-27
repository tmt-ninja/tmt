package pagecheck

import (
	_ "embed"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
)

// The checker needs component metadata, never executable renderer code.
// TestCatalog keeps this projection in sync with the release and shared rules.
//
//go:embed catalog.json
var metadata []byte

type property struct {
	Enum []string `json:"enum,omitempty"`
	Type string   `json:"type,omitempty"`
}

type designCatalog struct {
	GeneratedFrom                                     []string
	Classes, Icons, Elements, Names, Prefixes, Tokens []string
	System, Version, Hash, Prefix                     string
	Components                                        map[string]map[string]property
	Codes                                             map[string]struct {
		Message string
		Fix     map[string]string
	}
}

var catalog = func() designCatalog {
	var c designCatalog
	if err := json.Unmarshal(metadata, &c); err != nil {
		panic(err)
	}
	return c
}()

func (r *Report) design(nodes []*element) {
	var pin *element
	for _, n := range nodes {
		if n.name != "meta" || n.attr("name") != "tmt-ds" {
			continue
		}
		if pin == nil {
			pin = n
		} else {
			r.add(n, "warning", "multiple-ds-pins").Fix = "Keep one tmt-ds meta element for this page."
		}
	}
	if pin == nil {
		return
	}
	system, lock, locked := strings.Cut(strings.TrimSpace(pin.attr("content")), "@")
	if system != catalog.System {
		return
	}
	if locked && lock != catalog.Version+"#"+catalog.Hash {
		r.fix(pin, "unknown-ds-release", "lock")
		return
	}
	sized := sizedSelectors(nodes)
	for _, n := range nodes {
		if strings.Contains(n.name, "-") && !slices.Contains(catalog.Elements, n.name) {
			r.component(n)
		}
		style := n.attr("style")
		if n.has("data-tmt-ds-scope") && !sizesItself(style) && !sized["#"+n.attr("id")] && !slices.ContainsFunc(classes(n.attr("class")), func(s string) bool { return sized["."+s] }) {
			r.fix(n, "ds-scope-unsized", "list")
		}
		if n.name == "style" {
			style += "\n" + n.text("")
		}
		if strings.Contains(style, "var(") {
			r.tokens(n, style)
		}
	}
}

func (r *Report) fix(n *element, code, variant string, args ...string) {
	args = append(args, "{tag}", n.name, "{system}", catalog.System)
	r.add(n, "warning", code).Fix = strings.NewReplacer(args...).Replace(catalog.Codes[code].Fix[variant])
}

func (r *Report) component(n *element) {
	props, ok := catalog.Components[n.name]
	if !ok {
		prefix := catalog.Prefix + "-"
		code := "unknown-ds-component"
		if !strings.HasPrefix(n.name, prefix) {
			code = "ds-prefix-mismatch"
		}
		var tags []string
		for tag := range catalog.Components {
			tags = append(tags, tag)
		}
		if near := nearest(n.name, prefix, tags); near != "" {
			r.fix(n, code, "near", "{near}", near)
		} else {
			r.fix(n, code, "list")
		}
		return
	}
	for _, a := range n.node.Attr {
		name, value := a.Key, a.Val
		p, known := props[name]
		switch {
		case !known:
			if !slices.Contains(catalog.Names, name) && !slices.ContainsFunc(catalog.Prefixes, func(prefix string) bool { return name != prefix && strings.HasPrefix(name, prefix) }) {
				r.fix(n, "invalid-ds-prop", "unknown", "{prop}", name)
			}
		case p.Enum != nil && !slices.Contains(p.Enum, value):
			r.fix(n, "invalid-ds-prop", "allowed", "{prop}", name, "{value}", value, "{allowed}", strings.Join(p.Enum, ", "))
		case p.Type == "boolean" && value != "" && value != name:
			r.fix(n, "invalid-ds-prop", "boolean", "{prop}", name, "{value}", value)
		}
	}
}

var (
	comments  = regexp.MustCompile(`(?s)/\*.*?\*/`)
	cssRule   = regexp.MustCompile(`([^{}]+)\{([^{}]*)\}`)
	selector  = regexp.MustCompile(`^[.#][a-zA-Z_-][a-zA-Z0-9_-]*$`)
	tokenName = regexp.MustCompile(`--tmt-ui-[a-zA-Z0-9_-]*`)
)

func sizesItself(style string) bool {
	for decl := range strings.SplitSeq(asciiLower(style), ";") {
		key, val, ok := strings.Cut(decl, ":")
		if !ok {
			continue
		}
		switch strings.TrimSpace(key) {
		case "height", "block-size", "min-height", "min-block-size", "aspect-ratio":
			val = strings.TrimSpace(val)
			if rest, ok := strings.CutSuffix(val, "important"); ok {
				if bare, ok := strings.CutSuffix(strings.TrimSpace(rest), "!"); ok {
					val = strings.TrimSpace(bare)
				}
			}
			switch val {
			case "", "auto", "initial", "inherit", "unset", "revert", "revert-layer":
				continue
			}
			return true
		}
	}
	return false
}

func sizedSelectors(nodes []*element) map[string]bool {
	sized := map[string]bool{}
	for _, n := range nodes {
		if n.name != "style" {
			continue
		}
		for _, rule := range cssRule.FindAllStringSubmatch(comments.ReplaceAllString(n.text(""), ""), -1) {
			if !sizesItself(rule[2]) {
				continue
			}
			for part := range strings.SplitSeq(rule[1], ",") {
				if key := strings.TrimSpace(part); selector.MatchString(key) {
					sized[key] = true
				}
			}
		}
	}
	return sized
}

func (r *Report) tokens(n *element, style string) {
	seen := map[string]bool{}
	for {
		_, rest, ok := strings.Cut(style, "var(")
		if !ok {
			return
		}
		style = strings.TrimSpace(rest)
		if !strings.HasPrefix(style, "--tmt-ui-") {
			continue
		}
		name := tokenName.FindString(style)
		if seen[name] || slices.Contains(catalog.Tokens, name) {
			continue
		}
		seen[name] = true
		if near := nearest(name, "--tmt-ui-", catalog.Tokens); near != "" {
			r.fix(n, "unknown-ds-token", "near", "{token}", name, "{near}", near)
		} else {
			r.fix(n, "unknown-ds-token", "list", "{token}", name)
		}
	}
}

// Offer only an unambiguous match within two edits of an ASCII name.
func nearest(value, prefix string, candidates []string) string {
	name, ok := strings.CutPrefix(value, prefix)
	if !ok || len(name) > 64 || strings.IndexFunc(name, func(c rune) bool { return c > 127 }) >= 0 {
		return ""
	}
	best, match := 3, ""
	for _, candidate := range candidates {
		other, ok := strings.CutPrefix(candidate, prefix)
		if !ok || len(other) > len(name)+2 || len(name) > len(other)+2 {
			continue
		}
		var row [67]int
		for j := 0; j <= len(other); j++ {
			row[j] = j
		}
		for i := 0; i < len(name); i++ {
			diagonal := row[0]
			row[0] = i + 1
			for j := 0; j < len(other); j++ {
				prev := row[j+1]
				if name[i] != other[j] {
					diagonal++
				}
				row[j+1] = min(diagonal, prev+1, row[j]+1)
				diagonal = prev
			}
		}
		distance := row[len(other)]
		if distance < best {
			best, match = distance, candidate
		} else if distance == best {
			match = ""
		}
	}
	return match
}

// ReleaseTokens names the CSS properties a page can read from a release.
func ReleaseTokens(styles ...string) []string {
	tokens := []string{}
	for _, style := range styles {
		tokens = append(tokens, tokenName.FindAllString(style, -1)...)
	}
	slices.Sort(tokens)
	return slices.Compact(tokens)
}
