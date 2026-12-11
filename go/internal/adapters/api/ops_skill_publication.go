//go:build darwin || linux

package api

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

const opsSkillsInstall = "skills.install"
const opsSkillsRemove = "skills.remove"

func skillConsentFault() *Fault {
	return &Fault{
		Code:    "API_CONSENT_REQUIRED",
		Message: "Skill installation changes the user's agent directories; ask the user, then send consent: true.",
	}
}

func isolatedSkillPublicationFault() *Fault {
	return &Fault{Code: "ISOLATED_INSTALLATION_REFUSED",
		Message: "Shared agent skill publication requires the merged tmt build."}
}

func respondSkillInstall(root home.Root, raw jsontext.Value) (any, *Fault) {
	if !flavor.NativeCompatible {
		return nil, isolatedSkillPublicationFault()
	}
	type file struct {
		Path    *string `json:"path"`
		Content *string `json:"content"`
	}
	type skill struct {
		Name  *string  `json:"name"`
		Files *[]*file `json:"files"`
	}
	var input struct {
		Owner   *string        `json:"owner"`
		Consent *bool          `json:"consent"`
		Force   jsontext.Value `json:"force"`
		Skills  *[]*skill      `json:"skills"`
	}
	if !decodeObject(raw, &input) || input.Owner == nil || input.Consent == nil || input.Skills == nil {
		return nil, invalid()
	}
	var force bool
	if input.Force != nil && (input.Force.Kind() == 'n' || json.Unmarshal(input.Force, &force) != nil) {
		return nil, invalid()
	}
	skills := make([]install.OwnedSkill, 0, len(*input.Skills))
	for _, wire := range *input.Skills {
		if wire == nil || wire.Name == nil || wire.Files == nil {
			return nil, invalid()
		}
		entry := install.OwnedSkill{Name: *wire.Name}
		for _, item := range *wire.Files {
			if item == nil || item.Path == nil || item.Content == nil {
				return nil, invalid()
			}
			entry.Files = append(entry.Files, install.SkillFile{Path: *item.Path, Content: *item.Content})
		}
		skills = append(skills, entry)
	}
	if !*input.Consent {
		return nil, skillConsentFault()
	}
	published, err := install.InstallOwnedSkills(root, *input.Owner, skills, force)
	if err != nil {
		fault := skillPublicationFault(err)
		for _, item := range published {
			fault.Message += "; published: " + item.Target
		}
		return nil, fault
	}
	return map[string]any{"owner": *input.Owner, "published": published}, nil
}

func respondSkillRemove(root home.Root, raw jsontext.Value) (any, *Fault) {
	if !flavor.NativeCompatible {
		return nil, isolatedSkillPublicationFault()
	}
	var input struct {
		Owner   *string    `json:"owner"`
		Consent *bool      `json:"consent"`
		Skills  *[]*string `json:"skills"`
	}
	if !decodeObject(raw, &input) || input.Owner == nil || input.Consent == nil {
		return nil, invalid()
	}
	var selection *[]string
	if input.Skills != nil {
		names := make([]string, 0, len(*input.Skills))
		for _, name := range *input.Skills {
			if name == nil {
				return nil, invalid()
			}
			names = append(names, *name)
		}
		selection = &names
	}
	if !*input.Consent {
		return nil, skillConsentFault()
	}
	result, err := install.RemoveOwnedSkills(root, *input.Owner, selection)
	if err != nil {
		return nil, skillPublicationFault(err)
	}
	return skillsRemoved{*input.Owner, result.Removed, result.Kept}, nil
}

// skillsRemoved is native api/skills.rs remove (:128-132): owner, removed,
// kept, in that order; a map would print kept first.
type skillsRemoved struct {
	Owner   string   `json:"owner"`
	Removed []string `json:"removed"`
	Kept    []string `json:"kept"`
}

func skillPublicationFault(err error) *Fault {
	var failure *install.SkillFault
	if errors.As(err, &failure) {
		return &Fault{Code: failure.Code, Message: failure.Message}
	}
	return &Fault{Code: "SKILL_INSTALL_FAILED", Message: err.Error()}
}
