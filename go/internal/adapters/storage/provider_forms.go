package storage

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"math"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var _ ports.ProviderFormStore = (*Storage)(nil)

const providerFormsProjection = `SELECT f.form_id,f.identity_id,f.opened_ms,f.document,f.provider_version,f.sent_ms
	FROM provider_forms f JOIN bindings b ON b.id=f.binding_id AND b.identity_id=f.identity_id`

func (s *Storage) ProviderForms(ctx context.Context, identity *core.IdentityID) ([]core.StoredProviderForm, error) {
	var forms []core.StoredProviderForm
	err := s.transact(ctx, true, func(r records) error {
		var err error
		forms, err = scanRows(r, providerFormsProjection+`
			WHERE ?1 IS NULL OR f.identity_id=?1 ORDER BY f.opened_ms,f.form_id`, scanProviderForm, identity)
		return err
	})
	return forms, err
}

func (s *Storage) ProviderForm(ctx context.Context, formID string) (*core.StoredProviderForm, error) {
	var form *core.StoredProviderForm
	err := s.transact(ctx, true, func(r records) error {
		row, err := scanProviderForm(r.one(providerFormsProjection+" WHERE f.form_id=?", formID))
		form, err = optional(&row, err)
		return err
	})
	if err != nil {
		return nil, err
	}
	return form, nil
}

func (s *Storage) MarkProviderFormSent(ctx context.Context, formID string, nowMs uint64) (bool, error) {
	var changed int64
	err := s.transact(ctx, false, func(r records) error {
		result, err := r.exec("UPDATE provider_forms SET sent_ms=? WHERE form_id=? AND sent_ms IS NULL",
			min(nowMs, math.MaxInt64), formID)
		if err != nil {
			return err
		}
		changed, err = result.RowsAffected()
		return err
	})
	return err == nil && changed == 1, err
}

func scanProviderForm(row scanner) (core.StoredProviderForm, error) {
	var stored core.StoredProviderForm
	var opened int64
	var sent *int64
	var document []byte
	if err := row.Scan(&stored.FormID, &stored.IdentityID, &opened, &document, &stored.ProviderVersion, &sent); err != nil {
		return core.StoredProviderForm{}, err
	}
	stored.OpenedMs = uint64(max(opened, 0))
	if sent != nil && *sent >= 0 {
		stored.SentMs = new(uint64(*sent))
	}
	form, err := decodeStoredProviderForm(document)
	stored.Form = form
	return stored, err
}

var errStoredProviderForm = errors.New("a stored provider form is unreadable")

// Required fields use pointers so a missing or null field is not accepted as
// a zero value. Native stored forms ignore unknown fields.
func decodeStoredProviderForm(document []byte) (core.ProviderForm, error) {
	var wire struct {
		Kind      core.FormKind  `json:"kind"`
		ToolUseID *string        `json:"toolUseId"`
		Questions jsontext.Value `json:"questions"`
		Tool      *struct {
			Name    *string `json:"name"`
			Summary *string `json:"summary"`
		} `json:"tool"`
		Plan      *string `json:"plan"`
		Truncated *bool   `json:"truncated"`
	}
	if err := json.Unmarshal(document, &wire); err != nil ||
		wire.Truncated == nil ||
		(wire.Kind != core.FormQuestion && wire.Kind != core.FormPermission && wire.Kind != core.FormPlanApproval) {
		return core.ProviderForm{}, errStoredProviderForm
	}
	result := core.ProviderForm{Kind: wire.Kind, Plan: wire.Plan, Truncated: *wire.Truncated}
	if wire.Tool != nil {
		if wire.Tool.Name == nil || wire.Tool.Summary == nil {
			return core.ProviderForm{}, errStoredProviderForm
		}
		result.Tool = &core.FormTool{Name: *wire.Tool.Name, Summary: *wire.Tool.Summary}
	}
	if wire.Questions != nil {
		var questions []struct {
			Text    *string         `json:"text"`
			Header  *string         `json:"header"`
			Choice  core.FormChoice `json:"choice"`
			Options *[]struct {
				Label       *string `json:"label"`
				Description *string `json:"description"`
			} `json:"options"`
			FreeText *bool `json:"freeText"`
		}
		if wire.Questions.Kind() != '[' || json.Unmarshal(wire.Questions, &questions) != nil {
			return core.ProviderForm{}, errStoredProviderForm
		}
		for _, question := range questions {
			if question.Text == nil || question.FreeText == nil || question.Options == nil ||
				(question.Choice != core.FormSingle && question.Choice != core.FormMultiple) {
				return core.ProviderForm{}, errStoredProviderForm
			}
			options := make([]core.FormOption, 0, len(*question.Options))
			for _, option := range *question.Options {
				if option.Label == nil {
					return core.ProviderForm{}, errStoredProviderForm
				}
				options = append(options, core.FormOption{Label: *option.Label, Description: option.Description})
			}
			result.Questions = append(result.Questions, core.FormQuestionRow{
				Text: *question.Text, Header: question.Header, Choice: question.Choice, Options: options, FreeText: *question.FreeText,
			})
		}
	}
	return result, nil
}

// RecordProviderForm follows the native post-activity, best-effort writer.
// The caller has already proved the binding and its waiting period.
func (s *Storage) RecordProviderForm(ctx context.Context, event ports.ProviderFormObservation) (string, error) {
	form := event.Form
	document, err := json.Marshal(struct {
		Kind      core.FormKind          `json:"kind"`
		ToolUseID *string                `json:"toolUseId,omitempty"`
		Questions []core.FormQuestionRow `json:"questions,omitempty"`
		Tool      *core.FormTool         `json:"tool,omitempty"`
		Plan      *string                `json:"plan,omitempty"`
		Truncated bool                   `json:"truncated"`
	}{form.Kind, event.ToolUseID, form.Questions, form.Tool, form.Plan, form.Truncated})
	if err != nil {
		return "", err
	}
	var id string
	err = s.transact(ctx, false, func(r records) error {
		if _, err := r.exec(`DELETE FROM provider_forms WHERE binding_id=? AND (opened_ms<? OR provider_session<>?)`,
			event.BindingID, min(event.WaitingSinceMs, math.MaxInt64), event.Session); err != nil {
			return err
		}
		if event.ToolUseID != nil {
			err := r.one(`SELECT form_id FROM provider_forms WHERE binding_id=? AND json_extract(document,'$.toolUseId')=?`,
				event.BindingID, *event.ToolUseID).Scan(&id)
			if !isNoRows(err) {
				return err
			}
		}
		var err error
		id, err = newStorageUUID()
		if err != nil {
			return err
		}
		_, err = r.exec(`INSERT INTO provider_forms(form_id,binding_id,identity_id,provider_session,kind,opened_ms,document,provider_version)
			VALUES(?,?,?,?,?,?,?,?)`, id, event.BindingID, event.IdentityID, event.Session, form.Kind,
			min(event.OpenedAtMs, math.MaxInt64), string(document), event.ProviderVersion)
		return err
	})
	if err != nil {
		return "", err
	}
	return id, nil
}
