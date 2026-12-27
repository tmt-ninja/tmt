package colabcmd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pagecheck"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

var (
	errDesignInvalid = errors.New("COLAB_DESIGN_RELEASE_INVALID")
	errNoRelease     = errors.New("COLAB_DESIGN_RELEASE_NOT_FOUND")
)

type designRelease struct {
	Version    string `json:"version"`
	Bundle     string `json:"bundle"`
	Attachment string `json:"attachment"`
}
type designSystem struct {
	id         string
	builtin    []byte
	Name       string            `json:"name"`
	Prefix     string            `json:"prefix"`
	Components []jsontext.Value  `json:"components"`
	Releases   []designRelease   `json:"releases"`
	Proposals  []libraryProposal `json:"libraryProposals"`
}

func (c *command) design(ctx context.Context, args []string) error {
	if len(args) > 0 && args[0] == "library" {
		return c.designLibrary(ctx, args[1:])
	}
	list := len(args) == 1 && (args[0] == "ls" || args[0] == "list")
	if !list && (len(args) != 2 || args[0] != "show") {
		return errInputInvalid
	}
	var name, version string
	if !list {
		name, version, _ = strings.Cut(args[1], "@")
	}
	space, systems, direct, err := c.designSystems(ctx, name)
	if err != nil {
		return err
	}
	if list {
		return c.listDesign(space, systems)
	}
	system, err := pickDesign(systems, name, direct)
	if err != nil {
		return err
	}
	return c.showDesign(ctx, space, system, version)
}

// designSystems reads the built-in system and every Design root of the local
// space; direct is the page a name resolves to, if any.
func (c *command) designSystems(ctx context.Context, name string) (space *string, systems []designSystem, direct string, err error) {
	if c.app == nil {
		return nil, nil, "", says(errDesignInvalid, "This build of Colab has no browser app inside, so it has no design systems. Install a released build with tmt upgrade.")
	}
	raw, err := fs.ReadFile(c.app, "design.json")
	if err != nil {
		return nil, nil, "", err
	}
	var built struct {
		designSystem
		System  string `json:"system"`
		Version string `json:"version"`
		Hash    string `json:"hash"`
	}
	if json.Unmarshal(raw, &built) != nil {
		return nil, nil, "", errDesignInvalid
	}
	built.id, built.builtin = built.System, raw
	built.Releases = []designRelease{{Version: built.Version, Bundle: built.Hash}}
	systems = []designSystem{built.designSystem}
	err = serve.ReadLocal(ctx, c.root, c.exe, func(o *page.Owner) error {
		catalog, err := o.Store.Catalog(ctx, o.Key)
		if err != nil {
			return err
		}
		space = &catalog.Space
		if name != "" {
			if id, err := resolvePage(ctx, o, name); err == nil {
				direct = id
			}
		}
		for _, p := range catalog.Pages {
			if !slices.Contains(p.Projects, "tmt:design-system") {
				continue
			}
			v, err := o.Read(ctx, p.ID)
			if err != nil {
				continue
			}
			source, _ := v.Content["html"].(string)
			config, _, ok := designBlock(source)
			system := designSystem{id: p.ID}
			if ok && json.Unmarshal([]byte(config), &system) == nil {
				systems = append(systems, system)
			}
		}
		return nil
	})
	if err != nil && err != fs.ErrNotExist {
		return nil, nil, "", err
	}
	return space, systems, direct, nil
}

// pickDesign resolves a system: IDs take precedence; for names and tag
// prefixes, local systems win over the built-in one.
func pickDesign(systems []designSystem, name, direct string) (designSystem, error) {
	for _, system := range systems {
		if system.id == name || system.id == direct {
			return system, nil
		}
	}
	for _, group := range [][]designSystem{systems[1:], systems[:1]} {
		for _, system := range group {
			if system.Prefix == name || designName(system.Name) == designName(name) {
				return system, nil
			}
		}
	}
	return designSystem{}, errors.New("COLAB_DESIGN_SYSTEM_NOT_FOUND")
}

const designBlockOpen = `<script type="application/json" data-tmt-ds="design-system">`

// designBlock finds a Design root's configuration block: its JSON and the
// byte range of that JSON in source.
func designBlock(source string) (config string, at [2]int, ok bool) {
	start := strings.Index(source, designBlockOpen)
	if start < 0 {
		return "", at, false
	}
	start += len(designBlockOpen)
	length := strings.Index(source[start:], "</script>")
	if length < 0 {
		return "", at, false
	}
	return source[start : start+length], [2]int{start, start + length}, true
}

// Rust matches names case-insensitively only for ASCII letters.
func designName(name string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, name)
}

func (c *command) listDesign(space *string, systems []designSystem) error {
	var entries []object
	var rows []clistyle.DetailField
	for _, s := range systems {
		versions := make([]string, 0, len(s.Releases))
		var latest any
		label := "none"
		for _, r := range s.Releases {
			versions = append(versions, r.Version)
			latest = r.Version
			label = r.Version
		}
		entries = append(entries, object{"system": s.id, "name": s.Name, "prefix": s.Prefix, "latest": latest, "versions": versions, "components": len(s.Components), "builtIn": s.builtin != nil})
		rows = append(rows, clistyle.DetailField{Label: "system", Value: strings.Join([]string{s.Name, s.Prefix, "latest " + label, s.id}, " · ")})
	}
	if c.json {
		return c.print(object{"spaceId": space, "systems": entries})
	}
	return clistyle.WriteDetail(c.out, clistyle.Terminal{}, "DESIGN SYSTEMS", rows)
}

func (c *command) showDesign(ctx context.Context, space *string, s designSystem, version string) error {
	i := len(s.Releases) - 1
	if version != "" {
		i = slices.IndexFunc(s.Releases, func(r designRelease) bool { return r.Version == version })
	}
	if i < 0 {
		return errNoRelease
	}
	release := s.Releases[i]
	raw := s.builtin
	if raw == nil {
		if !attachmentPrefix.MatchString(release.Attachment) {
			return errNoRelease
		}
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		var read serve.AttachmentRead
		if err := c.post(ctx, serve.AttachReadPath, serve.AttachReadRequest{Version: 1, Page: s.id, Attachment: release.Attachment}, &read); err != nil {
			return err
		}
		var ok bool
		raw, ok = colabmodel.Binary(read.Bytes, colabmodel.AttachmentPlaintextBytes)
		if !ok {
			return errDesignInvalid
		}
	}
	return c.printDesign(space, s.id, release, raw)
}

// Hash JSON in written key order, excluding only the top-level hash. A map
// round trip would reorder properties and change the release identity.
func designHash(raw []byte) string {
	d := jsontext.NewDecoder(bytes.NewReader(raw))
	var buf bytes.Buffer
	e := jsontext.NewEncoder(&buf)
	for {
		t, err := d.ReadToken()
		if err != nil {
			return ""
		}
		if d.StackDepth() == 1 && t.Kind() == '"' && t.String() == "hash" {
			if _, n := d.StackIndex(1); n%2 == 1 {
				if d.SkipValue() != nil {
					return ""
				}
				continue
			}
		}
		switch t.Kind() {
		case '"':
			t = jsontext.String(t.String())
		case '0':
			n, err := t.Float()
			if err != nil || math.Abs(n) >= 1e21 || (n != 0 && math.Abs(n) < 1e-6) {
				return ""
			}
			if t.String() == "-0" {
				t = jsontext.Int(0)
			} else if strconv.FormatFloat(n, 'f', -1, 64) != t.String() {
				return ""
			}
		}
		if e.WriteToken(t) != nil {
			return ""
		}
		if d.StackDepth() == 0 {
			break
		}
	}
	return fmt.Sprintf("sha256-%x", sha256.Sum256(bytes.TrimSuffix(buf.Bytes(), []byte("\n"))))
}

func (c *command) printDesign(space *string, id string, r designRelease, raw []byte) error {
	var b struct {
		Name       string         `json:"name"`
		Prefix     string         `json:"prefix"`
		Version    string         `json:"version"`
		Hash       string         `json:"hash"`
		Principles jsontext.Value `json:"principles"`
		TokensCSS  string         `json:"tokensCss"`
		Components []struct {
			Tag      string           `json:"tag"`
			CSS      string           `json:"css"`
			Props    jsontext.Value   `json:"props"`
			Slots    jsontext.Value   `json:"slots"`
			Examples []jsontext.Value `json:"examples"`
		} `json:"components"`
	}
	if json.Unmarshal(raw, &b) != nil || b.Version != r.Version || b.Hash == "" || b.Hash != r.Bundle || designHash(raw) != b.Hash {
		return errDesignInvalid
	}
	lock := id + "@" + r.Version + "#" + r.Bundle
	meta := func(v string) string { return `<meta name="tmt-ds" content="` + v + `">` }
	rows := []clistyle.DetailField{{Label: "system", Value: b.Name + " · " + id}, {Label: "version", Value: b.Version}, {Label: "pin", Value: meta(id)}, {Label: "lock", Value: meta(lock)}}
	styles := []string{b.TokensCSS}
	components := make([]object, 0, len(b.Components))
	for _, v := range b.Components {
		styles = append(styles, v.CSS)
		if v.Examples == nil {
			v.Examples = []jsontext.Value{}
		}
		components = append(components, object{"tag": v.Tag, "props": v.Props, "slots": v.Slots, "examples": v.Examples})
		if !c.json {
			rows = append(rows, clistyle.DetailField{Label: "component", Value: "<" + v.Tag + "> " + designProps(v.Props)})
		}
	}
	tokens := pagecheck.ReleaseTokens(styles...)
	if c.json {
		return c.print(object{"spaceId": space, "system": id, "name": b.Name, "prefix": b.Prefix, "version": b.Version, "pin": id, "meta": meta(id), "lock": lock, "lockMeta": meta(lock), "principles": b.Principles, "components": components, "tokens": tokens})
	}
	rows = append(rows, clistyle.DetailField{Label: "examples", Value: "use --json"}, clistyle.DetailField{Label: "tokens", Value: fmt.Sprintf("%d (use --json)", len(tokens))})
	return clistyle.WriteDetail(c.out, clistyle.Terminal{}, "DESIGN SYSTEMS", rows)
}

func designProps(raw jsontext.Value) string {
	d := jsontext.NewDecoder(bytes.NewReader(raw))
	if t, err := d.ReadToken(); err != nil || t.Kind() != '{' {
		return ""
	}
	var fields []string
	for d.PeekKind() == '"' {
		key, err := d.ReadToken()
		if err != nil {
			break
		}
		name := key.String()
		var spec struct {
			Type string   `json:"type"`
			Enum []string `json:"enum"`
		}
		if json.UnmarshalDecode(d, &spec) != nil {
			break
		}
		if spec.Enum != nil {
			fields = append(fields, name+"="+strings.Join(spec.Enum, "|"))
		} else {
			if spec.Type == "" {
				spec.Type = "string"
			}
			fields = append(fields, name+":"+spec.Type)
		}
	}
	return strings.Join(fields, " ")
}
