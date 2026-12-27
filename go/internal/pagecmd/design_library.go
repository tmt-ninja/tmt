package colabcmd

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// An agent proposes an added library; only the owner's click in the browser
// adds or declines it (#8034, colab-v1.md "Proposals"). Nothing here fetches,
// and the CLI has no verb that adds, approves or declines.

// pendingProposals is USER_LIBRARY_COUNT, the most proposals pending at once.
const pendingProposals = 8

// The compiler's alias rule (validUserLibraryAlias): built-in group names are
// taken. design-library-names-v1.json pins it against compiler.mjs.
var libraryAliasPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)

func validLibraryAlias(alias string) bool {
	return libraryAliasPattern.MatchString(alias) && !slices.Contains([]string{"icons", "layers", "dates"}, alias)
}

type libraryProposal struct {
	ID         string `json:"id"`
	Package    string `json:"package"`
	Version    string `json:"version"`
	Alias      string `json:"alias,omitempty"`
	Proposer   string `json:"proposer"`
	ProposedAt string `json:"proposedAt"`
	State      string `json:"state"`
}

// designRoot is what this command reads of a Design root's block; every
// other member is carried through unchanged.
type designRoot struct {
	Runtime       string `json:"runtime"`
	UserLibraries []struct {
		Name    string `json:"name"`
		Package string `json:"package"`
		Version string `json:"version"`
	} `json:"userLibraries"`
	Proposals []libraryProposal `json:"libraryProposals"`
}

func (c *command) designLibrary(ctx context.Context, args []string) error {
	switch {
	case len(args) >= 3 && args[0] == "propose":
		return c.proposeLibrary(ctx, args[1], args[2], args[3:])
	case len(args) == 2 && args[0] == "proposals":
		return c.libraryProposals(ctx, args[1])
	}
	return fmt.Errorf("%w: design library takes propose or proposals; only the owner adds or declines a proposal, in the browser", errInputInvalid)
}

func (c *command) designRootSystem(ctx context.Context, name string) (*string, designSystem, error) {
	space, systems, direct, err := c.designSystems(ctx, name)
	if err != nil {
		return nil, designSystem{}, err
	}
	system, err := pickDesign(systems, name, direct)
	if err != nil {
		return nil, designSystem{}, err
	}
	if system.builtin != nil {
		return nil, designSystem{}, fmt.Errorf("%w: the built-in design system takes no libraries", errInputInvalid)
	}
	return space, system, nil
}

func (c *command) proposeLibrary(ctx context.Context, name, spec string, flags []string) error {
	var alias string
	switch {
	case len(flags) == 0:
	case len(flags) == 2 && flags[0] == "--alias":
		alias = flags[1]
	case len(flags) == 1 && strings.HasPrefix(flags[0], "--alias="):
		alias = strings.TrimPrefix(flags[0], "--alias=")
	default:
		return errInputInvalid
	}
	// A scoped package starts with @: the version follows the last one.
	at := strings.LastIndex(spec, "@")
	if at <= 0 || !serve.ValidLibraryPackage(spec[:at], spec[at+1:]) {
		return fmt.Errorf("%w: give PACKAGE@VERSION with an exact version", errInputInvalid)
	}
	if alias != "" && !validLibraryAlias(alias) {
		return fmt.Errorf("%w: the alias is lowercase letters, digits and dashes, starts with a letter, and is not icons, layers or dates", errInputInvalid)
	}
	space, system, err := c.designRootSystem(ctx, name)
	if err != nil {
		return err
	}
	publisher := serve.PublisherLabel(c.core, c.stop.Load)
	proposal := libraryProposal{ID: newID(), Package: spec[:at], Version: spec[at+1:], Alias: alias, Proposer: "agent", ProposedAt: time.Now().UTC().Format(time.RFC3339Nano), State: "pending"}
	if publisher != nil && *publisher != "" {
		proposal.Proposer = *publisher
	}
	operation := newID()
	out, err := serve.Edit(ctx, c.root, c.exe, system.id, operation, func(v *page.View) (colabdecoder.ContentEdit, error) {
		var edit colabdecoder.ContentEdit
		source, ok := v.Content["html"].(string)
		meta, _ := v.Content["meta"].(object)
		if !ok || meta["pageType"] == "blocks" {
			return edit, colabstore.ErrInvalid
		}
		next, err := withProposal(source, proposal)
		if err != nil {
			return edit, err
		}
		if len(next) > 2<<20 {
			return edit, colabstore.ErrCapacity
		}
		edit.Source, edit.PublisherAgent = next, publisher
		return edit, nil
	})
	if err != nil {
		return err
	}
	if c.json {
		receipt := object{"spaceId": space, "system": system.id, "proposal": proposal, "operationId": operation, "revision": out.Revision, "changed": out.Status == "committed"}
		publicationReceipt(receipt, out)
		return c.print(receipt)
	}
	return clistyle.WriteDetail(c.out, clistyle.Terminal{}, "LIBRARY PROPOSAL", []clistyle.DetailField{
		{Label: "package", Value: proposal.Package + "@" + proposal.Version},
		{Label: "state", Value: "pending: the owner adds or declines it in the Design tab"},
		{Label: "system", Value: system.Name + " · " + system.id},
	})
}

// withProposal is source with one pending proposal appended to its Design
// root block, after the dialog's checks; the other members keep their bytes
// and order. Like writeBlock, no < or > is left in the JSON.
func withProposal(source string, proposal libraryProposal) (string, error) {
	config, at, ok := designBlock(source)
	var root designRoot
	if !ok || json.Unmarshal([]byte(config), &root) != nil {
		return "", fmt.Errorf("%w: this page is not a Design root", errInputInvalid)
	}
	if root.Runtime != "4" && root.Runtime != "5" {
		return "", fmt.Errorf("%w: this design system's runtime takes no added libraries", errInputInvalid)
	}
	pending := 0
	for _, p := range root.Proposals {
		if p.State != "pending" {
			continue
		}
		pending++
		if p.Package == proposal.Package && p.Version == proposal.Version {
			return "", fmt.Errorf("%w: %s@%s is already proposed", errInputInvalid, p.Package, p.Version)
		}
		if proposal.Alias != "" && p.Alias == proposal.Alias {
			return "", fmt.Errorf("%w: the alias %s is already proposed", errInputInvalid, p.Alias)
		}
	}
	if pending >= pendingProposals {
		return "", fmt.Errorf("%w: %d proposals are already pending", errInputInvalid, pendingProposals)
	}
	for _, l := range root.UserLibraries {
		if l.Package == proposal.Package && l.Version == proposal.Version {
			return "", fmt.Errorf("%w: %s@%s is already added", errInputInvalid, l.Package, l.Version)
		}
		if proposal.Alias != "" && l.Name == proposal.Alias {
			return "", fmt.Errorf("%w: the alias %s is in use", errInputInvalid, l.Name)
		}
	}
	added, err := json.Marshal(proposal)
	if err != nil {
		return "", err
	}
	var out bytes.Buffer
	enc := jsontext.NewEncoder(&out)
	dec := jsontext.NewDecoder(strings.NewReader(config))
	seen := false
	if _, err := dec.ReadToken(); err != nil {
		return "", err
	}
	if err := enc.WriteToken(jsontext.BeginObject); err != nil {
		return "", err
	}
	for dec.PeekKind() != '}' {
		token, err := dec.ReadToken()
		if err != nil {
			return "", err
		}
		key := token.Clone()
		value, err := dec.ReadValue()
		if err != nil {
			return "", err
		}
		if key.String() == "libraryProposals" {
			seen = true
			var entries []jsontext.Value
			if err := json.Unmarshal(value, &entries); err != nil {
				return "", err
			}
			value, err = json.Marshal(append(entries, added))
			if err != nil {
				return "", err
			}
		}
		if err := enc.WriteToken(key); err != nil {
			return "", err
		}
		if err := enc.WriteValue(value); err != nil {
			return "", err
		}
	}
	if !seen {
		if err := enc.WriteToken(jsontext.String("libraryProposals")); err != nil {
			return "", err
		}
		if err := enc.WriteValue(jsontext.Value("[" + string(added) + "]")); err != nil {
			return "", err
		}
	}
	if err := enc.WriteToken(jsontext.EndObject); err != nil {
		return "", err
	}
	// Outside strings JSON has no < or >: escaping them in place keeps the
	// text the same value and the block unable to end its own element.
	block := strings.NewReplacer("<", `\u003c`, ">", `\u003e`).Replace(strings.TrimSpace(out.String()))
	return source[:at[0]] + block + source[at[1]:], nil
}

func (c *command) libraryProposals(ctx context.Context, name string) error {
	space, system, err := c.designRootSystem(ctx, name)
	if err != nil {
		return err
	}
	if c.json {
		return c.print(object{"spaceId": space, "system": system.id, "proposals": system.Proposals})
	}
	rows := make([]clistyle.DetailField, 0, len(system.Proposals))
	for _, p := range system.Proposals {
		value := p.Package + "@" + p.Version + " · " + p.State + " · by " + p.Proposer
		if p.Alias != "" {
			value += " · as " + p.Alias
		}
		rows = append(rows, clistyle.DetailField{Label: "proposal", Value: value})
	}
	if len(rows) == 0 {
		rows = append(rows, clistyle.DetailField{Label: "proposal", Value: "none"})
	}
	return clistyle.WriteDetail(c.out, clistyle.Terminal{}, "LIBRARY PROPOSALS · "+system.Name, rows)
}
