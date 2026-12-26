//go:build darwin || linux

package headless

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// SettingsRequest leaves absent keys untouched. Null drops an override.
type SettingsRequest struct {
	IdentityID core.IdentityID `json:"identityId"`
	Set        map[string]any  `json:"set,omitempty"`
}

type Setting struct {
	Value     any    `json:"value"`
	Source    string `json:"source"`
	Supported bool   `json:"supported"`
	Reason    string `json:"reason,omitempty"`
}

type SettingsDocument struct {
	IdentityID core.IdentityID `json:"identityId"`
	Driver     core.DriverName `json:"driver"`
	Applies    string          `json:"applies"`
	Model      Setting         `json:"model"`
	Effort     Setting         `json:"effort"`
	Fast       Setting         `json:"fast"`
	Permission Setting         `json:"permission"`
	MCP        Setting         `json:"mcp"`
}

func Settings(ctx context.Context, root home.Root, pane string, input SettingsRequest) (*SettingsDocument, error) {
	answer, err := ask(ctx, root, pane, request{Do: "settings", Settings: &input})
	return answer.Settings, err
}

func setting[T comparable](own, inherited *T, reason string) Setting {
	s := Setting{Source: "inherited", Supported: reason == "", Reason: reason}
	if own != nil {
		s.Source = "own"
		s.Value = *own
	} else if inherited != nil {
		s.Value = *inherited
	}
	return s
}

func patchOptions(old core.TurnOptions, patch map[string]any) (core.TurnOptions, error) {
	for k, v := range patch {
		switch k {
		case "model", "effort":
			var token *string
			if v != nil {
				word, ok := v.(string)
				if !ok || !core.ValidTurnSetting(word) {
					return old, fmt.Errorf("invalid %s", k)
				}
				token = &word
			}
			if k == "model" {
				old.Model = token
			} else {
				old.Effort = token
			}
		case "fast":
			old.Fast = nil
			if v != nil {
				b, ok := v.(bool)
				if !ok {
					return old, errors.New("fast must be true or false")
				}
				old.Fast = &b
			}
		default:
			return old, errors.New("only model, effort and fast can be changed here")
		}
	}
	return old, nil
}

type codexModel struct {
	Model   string `json:"model"`
	Efforts []struct {
		Name string `json:"reasoningEffort"`
	} `json:"supportedReasoningEfforts"`
	Tiers []struct {
		ID string `json:"id"`
	} `json:"serviceTiers"`
}

func (c *Codex) describe(ctx context.Context, id core.IdentityID, options core.TurnOptions) (*SettingsDocument, error) {
	doc := &SettingsDocument{IdentityID: id, Driver: core.DriverCodex, Applies: "nextTurn",
		Model: setting(options.Model, c.defaults.Model, ""), Effort: setting(options.Effort, c.defaults.Effort, ""), Fast: setting(options.Fast, c.defaults.Fast, ""),
		Permission: Setting{Source: "inherited", Reason: "Live permission changes are unavailable."},
		MCP:        Setting{Source: "inherited", Reason: "Switching servers for one member is unavailable."}}
	var page struct {
		Data   []codexModel `json:"data"`
		Cursor string       `json:"nextCursor"`
	}
	params := map[string]any{}
	for range 8 {
		page.Data = nil
		page.Cursor = ""
		if err := c.wire.call(ctx, "model/list", params, &page); err != nil {
			return nil, errors.New("Codex did not report its models")
		}
		for _, model := range page.Data {
			if model.Model != doc.Model.Value {
				continue
			}
			supported := false
			for _, e := range model.Efforts {
				if e.Name == doc.Effort.Value {
					supported = true
				}
			}
			if !supported {
				doc.Effort.Supported = false
				doc.Effort.Reason = "This model does not offer that effort."
			}
			if !slices.ContainsFunc(model.Tiers, func(t struct {
				ID string `json:"id"`
			}) bool { return t.ID == "priority" }) {
				doc.Fast.Supported = false
				doc.Fast.Reason = "This model does not offer fast mode."
			}
			return doc, nil
		}
		if page.Cursor == "" {
			break
		}
		params["cursor"] = page.Cursor
	}
	for _, field := range []*Setting{&doc.Model, &doc.Effort, &doc.Fast} {
		field.Supported = false
		field.Reason = "Codex did not list this model."
	}
	return doc, nil
}

// ChangeSettings serializes with Send. Codex applies thread settings also to
// messages already waiting in its queue, without steering the running turn.
func (c *Codex) ChangeSettings(ctx context.Context, input SettingsRequest, load func() (core.TurnOptions, error), save func(core.TurnOptions) error) (*SettingsDocument, error) {
	c.sending.Lock()
	defer c.sending.Unlock()
	ctx, cancel := context.WithTimeout(ctx, codexCallBudget)
	defer cancel()
	old, err := load()
	if err != nil {
		return nil, err
	}
	next, err := patchOptions(old, input.Set)
	if err != nil {
		return nil, err
	}
	doc, err := c.describe(ctx, input.IdentityID, next)
	if err != nil || len(input.Set) == 0 {
		return doc, err
	}
	if !doc.Model.Supported {
		return nil, errors.New(doc.Model.Reason)
	}
	if !doc.Effort.Supported && (next.Effort != nil || input.Set["effort"] != nil) {
		return nil, errors.New(doc.Effort.Reason)
	}
	if !doc.Fast.Supported && next.Fast != nil && *next.Fast {
		return nil, errors.New(doc.Fast.Reason)
	}
	apply := func(values core.TurnOptions) error {
		params := map[string]any{"threadId": c.thread}
		for key := range input.Set {
			switch key {
			case "model":
				params[key] = setting(values.Model, c.defaults.Model, "").Value
			case "effort":
				params[key] = setting(values.Effort, c.defaults.Effort, "").Value
			case "fast":
				tier := "default"
				if setting(values.Fast, c.defaults.Fast, "").Value == true {
					tier = "priority"
				}
				params["serviceTier"] = tier
			}
		}
		return c.wire.call(ctx, "thread/settings/update", params, nil)
	}
	if err := apply(next); err != nil {
		return nil, errors.New("Codex did not confirm the settings change")
	}
	if err := save(next); err != nil {
		if apply(old) != nil {
			return nil, errors.New("the change could not be saved or undone; restart this member")
		}
		return nil, err
	}
	c.mu.Lock()
	c.effort = ""
	c.mu.Unlock()
	return doc, nil
}
