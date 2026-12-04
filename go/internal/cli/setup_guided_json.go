package cli

import "github.com/tmt-ninja/tmt/go/internal/adapters/install"

type guidedSetupDocument struct {
	DetectedProviders []string                 `json:"detectedProviders"`
	Integrations      []guidedSetupIntegration `json:"integrations"`
	Agents            []guidedSetupAgent       `json:"agents"`
	Plan              []guidedSetupAction      `json:"plan"`
	Kept              []guidedSetupKept        `json:"kept"`
	Applied           bool                     `json:"applied"`
	Skipped           []string                 `json:"skipped"`
	Warnings          []string                 `json:"warnings,omitempty"`
	Extensions        []any                    `json:"extensions"`
	Guidance          guidedSetupGuidance      `json:"guidance"`
}

type guidedSetupIntegration struct {
	Provider     string `json:"provider"`
	Current      bool   `json:"current"`
	SettingsPath string `json:"settingsPath,omitempty"`
	Launcher     string `json:"launcher,omitempty"`
	PerLaunch    bool   `json:"perLaunch,omitempty"`
	Usage        bool   `json:"usage"`
	Diagnostic   string `json:"diagnostic,omitempty"`
}

type guidedSetupAgent struct {
	Name  string `json:"name"`
	State string `json:"state"`
}

type guidedSetupAction struct {
	Kind     string  `json:"kind"`
	Driver   *string `json:"driver"`
	Path     string  `json:"path,omitempty"`
	Replaces string  `json:"replaces,omitempty"`
	Usage    *bool   `json:"usage,omitempty"`
	Note     string  `json:"note,omitempty"`
}

type guidedSetupKept struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type guidedSetupGuidance struct {
	Actions []extensionAction `json:"actions"`
}

type guidedSetupExtension struct {
	Extension string                     `json:"extension"`
	Selected  bool                       `json:"selected"`
	Installed bool                       `json:"installed"`
	Version   *string                    `json:"version"`
	Status    string                     `json:"status"`
	Skills    guidedSetupExtensionSkills `json:"skills"`
}

type guidedSetupExtensionSkills struct {
	Status string `json:"status"`
}

type guidedSetupExtensionFailure struct {
	Extension string           `json:"extension"`
	Selected  bool             `json:"selected"`
	Status    string           `json:"status"`
	Error     guidedSetupError `json:"error"`
}

type guidedSetupError struct {
	Code       string             `json:"code"`
	Message    string             `json:"message"`
	Reason     string             `json:"reason,omitempty"`
	Current    map[string]*string `json:"current,omitempty"`
	Suggestion string             `json:"suggestion,omitempty"`
}

// guidedSetupCurrentDocument projects the native report without settling setup.
func guidedSetupCurrentDocument(plan install.GuidedSetupHooks, extensions guidedExtensionPlan, guidance []extensionAction) guidedSetupDocument {
	document := newGuidedSetupDocument(plan, guidance)
	for _, row := range extensions {
		document.Extensions = append(document.Extensions, currentGuidedExtensionJSON(row))
	}
	return document
}

func newGuidedSetupDocument(plan install.GuidedSetupHooks, guidance []extensionAction) guidedSetupDocument {
	document := guidedSetupDocument{
		DetectedProviders: []string{}, Integrations: []guidedSetupIntegration{}, Agents: []guidedSetupAgent{},
		Plan: []guidedSetupAction{}, Kept: []guidedSetupKept{}, Skipped: []string{}, Extensions: []any{},
		Guidance: guidedSetupGuidance{Actions: append([]extensionAction{}, guidance...)},
	}
	for _, provider := range plan.Detections {
		state := string(provider.State)
		if provider.State == install.GuidedSetupProviderConfigOnly {
			state = "configOnly"
		}
		if provider.State == install.GuidedSetupProviderPresent || provider.State == install.GuidedSetupProviderConfigOnly {
			document.DetectedProviders = append(document.DetectedProviders, provider.Provider)
		}
		document.Agents = append(document.Agents, guidedSetupAgent{Name: provider.Provider, State: state})
	}
	for _, skill := range plan.CoreSkills {
		if skill.State == install.GuidedCoreSkillCurrent {
			continue
		}
		document.Plan = append(document.Plan, guidedSetupAction{
			Kind: "skill", Driver: &skill.Provider, Path: skill.Path, Replaces: skill.PriorSource,
		})
	}
	for _, skill := range plan.OwnedSkills {
		document.Plan = append(document.Plan, guidedSetupAction{Kind: "skill", Path: skill.Path})
	}
	for _, hook := range plan.Files {
		document.addIntegration(hook.Preview())
		if warning := hook.BackupWarning(); warning != "" {
			document.Warnings = append(document.Warnings, warning)
		}
	}
	for _, launch := range plan.PerLaunch {
		document.addIntegration(launch.Plan.Preview())
	}
	if allowance := plan.Allowance; allowance != nil && allowance.Step != install.GuidedAllowanceBlocked {
		document.Plan = append(document.Plan, guidedSetupAction{
			Kind: "mod", Driver: new("claude"), Path: allowance.Path, Note: allowance.ActivationNote(),
		})
	}
	for _, kept := range plan.Kept {
		document.Kept = append(document.Kept, guidedSetupKept{Path: kept.Path, Reason: kept.Reason})
	}
	return document
}

func (d *guidedSetupDocument) addIntegration(change install.SetupChange) {
	d.Integrations = append(d.Integrations, guidedSetupIntegration{
		Provider: change.Provider, Current: !change.Changed, SettingsPath: change.SettingsPath, Launcher: change.Launcher,
		PerLaunch: change.PerLaunch, Usage: change.Usage, Diagnostic: change.Diagnostic,
	})
	if !change.Changed {
		return
	}
	row := guidedSetupAction{Kind: "hooks", Driver: &change.Provider, Path: change.SettingsPath}
	if change.PerLaunch {
		row.Kind, row.Usage = "usage", &change.Usage
	}
	d.Plan = append(d.Plan, row)
}

func currentGuidedExtensionJSON(row guidedExtensionRow) any {
	status := "not_selected"
	if row.failure != nil {
		if row.selected {
			status = "failed"
		}
		return guidedSetupExtensionFailure{Extension: row.product, Selected: row.selected, Status: status,
			Error: guidedSetupError{Code: row.failure.Code, Message: row.failure.Message}}
	}
	if row.selected {
		status = "current"
	}
	skills := "pending"
	if row.skillsCurrent {
		skills = "current"
	}
	return guidedSetupExtension{Extension: row.product, Selected: row.selected, Installed: row.version != nil,
		Version: row.version, Status: status, Skills: guidedSetupExtensionSkills{Status: skills}}
}
