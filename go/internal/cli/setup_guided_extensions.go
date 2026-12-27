package cli

import (
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

type guidedExtensionRow struct {
	product       string
	selected      bool
	version       *string
	skillsCurrent bool
	failure       *output.Failure
}

type guidedExtensionPlan []guidedExtensionRow

// readGuidedExtensionPlan checks the fixed local prefix without discovering
// releases or changing the installed products.
func readGuidedExtensionPlan(root home.Root, prefix string) guidedExtensionPlan {
	plan := make(guidedExtensionPlan, 0, len(officialExtensions))
	for _, product := range officialExtensions {
		plan = append(plan, readGuidedExtensionRow(root, prefix, product.name))
	}
	return plan
}

func readGuidedExtensionRow(root home.Root, prefix, product string) guidedExtensionRow {
	installed := install.ReadExtensionInstallation(prefix, product, Version)
	return planGuidedExtensionRow(root, prefix, product, installed)
}

func planGuidedExtensionRow(root home.Root, prefix, product string, installed install.ExtensionInstallation) guidedExtensionRow {
	row := guidedExtensionRow{product: product, selected: true}
	if installed.Missing {
		return row
	}
	if installed.Version == nil {
		row.failure = bindingFailure("EXTENSION_INSTALLATION_INVALID", invalidExtensionPlanEntry(product, installed), 1)
		return row
	}
	var skillsErr error
	err := installed.WithActiveSkills(prefix, product, func(bundle []install.OwnedSkill) {
		row.skillsCurrent, skillsErr = install.OwnedSkillsCurrent(root, product, bundle)
	})
	switch {
	case err != nil:
		detail := install.ExtensionInstallation{Detail: err.Error()}
		row.failure = bindingFailure("EXTENSION_INSTALLATION_INVALID", invalidExtensionPlanEntry(product, detail), 1)
	case skillsErr != nil:
		row.failure = bindingFailure("EXTENSION_SKILLS_FAILED", skillsErr.Error()+extensionInspectSuffix(), 1)
	default:
		row.version = installed.Version
	}
	return row
}

func (p guidedExtensionPlan) current() bool {
	return !slices.ContainsFunc(p, func(row guidedExtensionRow) bool {
		return row.selected && (row.failure != nil || row.version == nil || !row.skillsCurrent)
	})
}

// toggle mirrors guided selection's two dependency transitions.
func (p guidedExtensionPlan) toggle(product string) string {
	index := p.index(product)
	if index < 0 {
		return ""
	}
	p[index].selected = !p[index].selected
	remote, page := p.index("remote"), p.index("page")
	if remote < 0 || page < 0 {
		return ""
	}
	if product == "remote" && !p[remote].selected && p[page].selected {
		p[page].selected = false
		return "The page extension was unchecked because it needs Remote."
	}
	if product == "page" && p[page].selected && !p[remote].selected {
		p[remote].selected = true
		return "Remote was checked because the page extension needs it."
	}
	return ""
}

func (p guidedExtensionPlan) index(product string) int {
	return slices.IndexFunc(p, func(row guidedExtensionRow) bool { return row.product == product })
}

func (r guidedExtensionRow) label() string {
	if r.product == "page" {
		return "page (needs remote)"
	}
	return r.product
}

func (r guidedExtensionRow) description() string {
	switch {
	case r.failure != nil:
		return "needs attention; existing installation will be preserved"
	case r.version == nil:
		return "install with bundled skills"
	case !r.skillsCurrent:
		return "installed; bundled skills need setup"
	default:
		return *r.version + " ready"
	}
}
