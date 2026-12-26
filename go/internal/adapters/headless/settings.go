//go:build darwin || linux

package headless

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// SettingsRequest leaves absent keys untouched. Null drops an override.
type SettingsRequest struct {
	IdentityID core.IdentityID `json:"identityId"`
	Set        map[string]any  `json:"set,omitempty"`
}

type Setting struct {
	Choices   []string `json:"choices,omitempty"`
	Running   any      `json:"running,omitempty"`
	Value     any      `json:"value"`
	Source    string   `json:"source"`
	Supported bool     `json:"supported"`
	Reason    string   `json:"reason,omitempty"`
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
		Permission: c.permission,
		MCP:        Setting{Source: "inherited", Reason: "Switching servers for one member is unavailable."}}
	var page struct {
		Data   []codexModel `json:"data"`
		Cursor string       `json:"nextCursor"`
	}
	params := map[string]any{}
	var selected *codexModel
	for range 8 {
		page.Data = nil
		page.Cursor = ""
		if err := c.wire.call(ctx, "model/list", params, &page); err != nil {
			return nil, errors.New("Codex did not report its models")
		}
		for _, m := range page.Data {
			if !core.ValidTurnSetting(m.Model) {
				continue
			}
			doc.Model.Choices = append(doc.Model.Choices, m.Model)
			if m.Model == doc.Model.Value {
				selected = &m
			}
		}
		if page.Cursor == "" {
			break
		}
		params["cursor"] = page.Cursor
	}
	if selected == nil {
		for _, field := range []*Setting{&doc.Model, &doc.Effort, &doc.Fast} {
			field.Supported = false
			field.Reason = "Choose a model from " + strings.Join(doc.Model.Choices, ", ")
		}
		return doc, nil
	}
	for _, e := range selected.Efforts {
		if core.ValidTurnSetting(e.Name) {
			doc.Effort.Choices = append(doc.Effort.Choices, e.Name)
		}
	}
	if len(doc.Effort.Choices) == 0 {
		doc.Effort.Supported = false
		doc.Effort.Reason = "This model offers no effort choices."
	}
	doc.Fast.Supported = false
	for _, tier := range selected.Tiers {
		if tier.ID == "priority" {
			doc.Fast.Supported = true
		}
	}
	if !doc.Fast.Supported {
		doc.Fast.Reason = "This model requires fast mode off. Set fast to off in the same change."
	}
	return doc, nil
}

func (c *Codex) showRunning(doc *SettingsDocument, old core.TurnOptions, changing bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.turn == "" {
		return
	}
	if c.running == nil && changing {
		c.running = &old
	}
	if c.running == nil {
		return
	}
	show := func(field *Setting, v any) {
		if field.Value != v {
			field.Running = v
		}
	}
	show(&doc.Model, setting(c.running.Model, c.defaults.Model, "").Value)
	show(&doc.Effort, setting(c.running.Effort, c.defaults.Effort, "").Value)
	show(&doc.Fast, setting(c.running.Fast, c.defaults.Fast, "").Value)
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
	if err != nil {
		return nil, err
	}
	if len(input.Set) == 0 {
		c.showRunning(doc, old, false)
		return doc, nil
	}
	if !doc.Model.Supported {
		return nil, errors.New(doc.Model.Reason)
	}
	if effort, ok := doc.Effort.Value.(string); ok && effort != "" && !slices.Contains(doc.Effort.Choices, effort) {
		if !doc.Effort.Supported {
			return nil, errors.New(doc.Effort.Reason)
		}
		return nil, fmt.Errorf("%s does not accept %s effort. Choose %s in the same change", doc.Model.Value, effort, strings.Join(doc.Effort.Choices, ", "))
	}
	if !doc.Fast.Supported && doc.Fast.Value == true {
		return nil, errors.New(doc.Fast.Reason)
	}
	if !c.produce() {
		return nil, errors.New("Codex stopped")
	}
	defer c.producers.Done()
	c.showRunning(doc, old, true)
	apply := func(values core.TurnOptions) error {
		tier := "default"
		if setting(values.Fast, c.defaults.Fast, "").Value == true {
			tier = "priority"
		}
		params := map[string]any{"threadId": c.thread, "model": setting(values.Model, c.defaults.Model, "").Value,
			"effort": setting(values.Effort, c.defaults.Effort, "").Value, "serviceTier": tier}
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
	c.emit(Event{Kind: EventSettings})
	return doc, nil
}
