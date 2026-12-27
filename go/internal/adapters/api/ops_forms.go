package api

import (
	"context"
	"encoding/json/jsontext"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const (
	opsFormsList   = "forms.list"
	opsFormsAnswer = "forms.answer"
)

type opsFormAnswer struct {
	Choices  *[][]*uint64 `json:"choices"`
	Other    *[]*string   `json:"other"`
	Decision *string      `json:"decision"`
	// Reason and Values are for the forms of headless members.
	Reason *string        `json:"reason"`
	Values map[string]any `json:"values"`
}

type opsFormAnswerInput struct {
	FormID string         `json:"formId"`
	Answer *opsFormAnswer `json:"answer"`
}

func decodeOpsFormAnswer(raw jsontext.Value) (opsFormAnswerInput, bool) {
	var input opsFormAnswerInput
	if !decodeObject(raw, &input) || !validOpsReferenceID(input.FormID) || input.Answer == nil {
		return opsFormAnswerInput{}, false
	}
	answer := input.Answer
	if answer.Decision != nil && *answer.Decision != "allow" && *answer.Decision != "deny" {
		return opsFormAnswerInput{}, false
	}
	if answer.Choices != nil {
		for _, choices := range *answer.Choices {
			if choices == nil || slices.Contains(choices, nil) {
				return opsFormAnswerInput{}, false
			}
		}
	}
	return input, true
}

type opsFormDocument struct {
	core.ProviderForm
	FormID     string          `json:"formId"`
	IdentityID core.IdentityID `json:"identityId"`
	OpenedMs   uint64          `json:"openedMs"`
	Answerable bool            `json:"answerable"`
	AnswerIn   string          `json:"answerIn"`
}

func (s *requestSession) respondOpsFormsList(ctx context.Context, raw jsontext.Value) (any, *Fault) {
	var input struct {
		ID *core.IdentityID `json:"identityId"`
	}
	if !decodeObject(raw, &input) || input.ID != nil && !validOpsReferenceID(string(*input.ID)) {
		return nil, invalid()
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	if input.ID != nil {
		identity, _, err := readOpsIdentityBinding(ctx, s.store, *input.ID)
		if err != nil {
			return nil, unavailable()
		}
		if identity == nil {
			return nil, &Fault{Code: "NAME_NOT_FOUND", Message: "The selected identity was not found."}
		}
	}
	forms, err := s.store.ProviderForms(ctx, input.ID)
	if err != nil {
		return nil, unavailable()
	}
	open := make([]opsFormDocument, 0, len(forms))
	for _, stored := range forms {
		session, err := readOpsOpenForm(ctx, s.store, stored)
		if err != nil {
			return nil, unavailable()
		}
		if session == nil {
			continue
		}
		keys := opsFormKeys(session, stored, sampleOpsForm(stored.Form))
		document := opsFormDocument{
			ProviderForm: stored.Form, FormID: stored.FormID, IdentityID: stored.IdentityID,
			OpenedMs: stored.OpenedMs, Answerable: keys != nil, AnswerIn: "terminal",
		}
		if document.Answerable {
			document.AnswerIn = "client"
		}
		open = append(open, document)
	}
	asked, _, err := s.headlessForms(ctx, input.ID)
	if err != nil {
		return nil, unavailable()
	}
	person := len(asked) != 0 && answersAsPerson(ctx)
	for _, form := range asked {
		open = append(open, form.document(person))
	}
	return map[string]any{"forms": open}, nil
}

type opsOpenForm struct {
	binding core.Binding
	driver  core.DriverName
}

func readOpsOpenForm(ctx context.Context, store ports.Store, form core.StoredProviderForm) (*opsOpenForm, error) {
	var session *opsOpenForm
	err := store.Read(ctx, func(tx ports.StoreTx) error {
		identity, err := tx.Identities().FindByID(form.IdentityID)
		if err != nil || identity == nil {
			return err
		}
		bindings := tx.Bindings()
		binding, err := bindings.FindByIdentity(form.IdentityID)
		if err != nil || binding == nil {
			return err
		}
		display, err := bindings.ReadRuntimeDisplay(form.IdentityID)
		if err != nil || display == nil || display.Activity == nil {
			return err
		}
		key, activity := binding.Session, display.Activity
		if key.RuntimeState == "running" && key.Runtime != nil && key.ProviderSessionID != nil &&
			*key.ProviderSessionID == display.Session && activity.Session == display.Session &&
			activity.Runtime == *key.Runtime && activity.Phase == core.DigestPhaseWaiting &&
			form.OpenedMs >= activity.SinceMs {
			session = &opsOpenForm{binding: *binding, driver: display.Driver}
		}
		return nil
	})
	return session, err
}

func opsFormKeys(session *opsOpenForm, form core.StoredProviderForm, answer *core.FormAnswer) []ports.KeyStep {
	if answer == nil || form.SentMs != nil || form.ProviderVersion == nil ||
		session.binding.Server.Host != "tmux" || session.driver != core.DriverClaude {
		return nil
	}
	return claude.FormKeys(form.Form, *form.ProviderVersion, *answer)
}

func sampleOpsForm(form core.ProviderForm) *core.FormAnswer {
	switch form.Kind {
	case core.FormPlanApproval:
		return &core.FormAnswer{Decision: new(true)}
	case core.FormQuestion:
		answers := make([]core.FormQuestionAnswer, 0, len(form.Questions))
		for _, question := range form.Questions {
			if len(question.Options) == 0 {
				return nil
			}
			answers = append(answers, core.FormQuestionAnswer{Picks: []uint64{0}})
		}
		return &core.FormAnswer{Questions: answers}
	default:
		return nil
	}
}

func validateOpsFormAnswer(form core.ProviderForm, answer opsFormAnswer) (*core.FormAnswer, *Fault) {
	switch form.Kind {
	case core.FormPermission:
		return nil, formDeliveryUnsupported("A permission form is answered in the member's terminal only.")
	case core.FormPlanApproval:
		if answer.Decision == nil || answer.Choices != nil || answer.Other != nil {
			return nil, formAnswerInvalid("A plan approval takes a decision: allow or deny.")
		}
		return &core.FormAnswer{Decision: new(*answer.Decision == "allow")}, nil
	}
	if form.Truncated {
		return nil, formAnswerInvalid("This question form was too large to show whole, so it is answered in the member's terminal.")
	}
	if answer.Choices == nil || answer.Decision != nil {
		return nil, formAnswerInvalid("A question form takes choices, and optional other text.")
	}
	choices := *answer.Choices
	if len(choices) != len(form.Questions) || answer.Other != nil && len(*answer.Other) != len(choices) {
		return nil, formAnswerInvalid("Give one choice list, and at most one other text, per question, in order.")
	}
	checked := &core.FormAnswer{Questions: make([]core.FormQuestionAnswer, 0, len(choices))}
	for i, question := range form.Questions {
		var other *string
		if answer.Other != nil {
			other = (*answer.Other)[i]
		}
		picks := make([]uint64, 0, len(choices[i]))
		for _, index := range choices[i] {
			picks = append(picks, *index)
		}
		slices.Sort(picks)
		count := len(picks)
		picks = slices.Compact(picks)
		repeated := len(picks) != count
		textOK := true
		if other != nil {
			count++
			textOK = question.FreeText && *other != "" && len(*other) <= core.FormMaxOtherBytes &&
				!strings.ContainsFunc(*other, unicode.IsControl)
		}
		inRange := len(picks) == 0 || picks[len(picks)-1] < uint64(len(question.Options))
		if !inRange || repeated || !textOK || count == 0 ||
			(question.Choice == core.FormSingle && count != 1) {
			return nil, formAnswerInvalid("A choice is out of range or repeated, a single choice has not exactly one answer, or the other text is empty, too long, has control characters or is not taken.")
		}
		checked.Questions = append(checked.Questions, core.FormQuestionAnswer{Picks: picks, Other: other})
	}
	return checked, nil
}

func (s *requestSession) respondOpsFormsAnswer(ctx context.Context, raw jsontext.Value) (any, *Fault) {
	input, ok := decodeOpsFormAnswer(raw)
	if !ok {
		return nil, invalid()
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	form, err := s.store.ProviderForm(ctx, input.FormID)
	if err != nil {
		return nil, unavailable()
	}
	if form == nil {
		asked, silent, err := s.headlessForms(ctx, nil)
		if err != nil {
			return nil, unavailable()
		}
		for _, form := range asked {
			if form.question.ID == input.FormID {
				return s.answerHeadless(ctx, form, *input.Answer)
			}
		}
		if silent {
			return nil, &Fault{Code: "MEMBER_UNAVAILABLE", Message: "No form has this ID, but a headless agent did not say what it asks. Nothing was answered; try again."}
		}
		return nil, &Fault{Code: "FORM_NOT_FOUND", Message: "No form has this ID."}
	}
	session, err := readOpsOpenForm(ctx, s.store, *form)
	if err != nil {
		return nil, unavailable()
	}
	if session == nil {
		return nil, formClosed()
	}
	if input.Answer.Reason != nil || input.Answer.Values != nil {
		return nil, formAnswerInvalid("A form in a terminal takes no reason and no values.")
	}
	answer, fault := validateOpsFormAnswer(form.Form, *input.Answer)
	if fault != nil {
		return nil, fault
	}
	if form.SentMs != nil {
		return nil, formAlreadySent()
	}
	keys := opsFormKeys(session, *form, answer)
	if keys == nil {
		return nil, formDeliveryUnsupported("This provider version or terminal host takes no answer from a client; answer the form in the member's terminal.")
	}
	binding := session.binding
	identity, current, err := readOpsIdentityBinding(ctx, s.store, form.IdentityID)
	if err != nil {
		return nil, unavailable()
	}
	if identity == nil {
		return nil, formClosed()
	}
	path, err := exec.LookPath("tmux")
	if err != nil {
		return nil, unavailable()
	}
	client := tmux.Client{Path: path, Process: process.Runner{}}
	probe, err := client.ProbeBindings(ctx, binding.Server, []string{binding.PaneID})
	if err != nil {
		return nil, unavailable()
	}
	evidence, _ := core.EvaluateBinding(*identity, current, probe)
	switch evidence {
	case core.BindingEndpointLost:
		return nil, formClosed()
	case core.BindingActive:
		if !reflect.DeepEqual(current, &binding) {
			return nil, formClosed()
		}
	default:
		return nil, unavailable()
	}

	pane := ports.PaneRef{Server: binding.Server.Socket, PaneID: binding.PaneID}
	if scrolled, err := client.PaneInMode(ctx, pane); err != nil {
		return nil, unavailable()
	} else if scrolled {
		return nil, formPaneInMode()
	}
	marked, err := s.store.MarkProviderFormSent(ctx, form.FormID, uint64(time.Now().UnixMilli()))
	if err != nil {
		return nil, unavailable()
	}
	if !marked {
		return nil, formAlreadySent()
	}
	if err := client.SendFormKeys(ctx, pane, keys); err != nil {
		return nil, formUncertain()
	}
	if fault := waitOpsFormClose(ctx, s.store, *form); fault != nil {
		return nil, fault
	}
	return formAnswered{form.FormID, true}, nil
}

// formAnswered is native api/forms.rs :177 json!({"formId", "delivered"}),
// in that order; a map would print delivered first.
type formAnswered struct {
	FormID    string `json:"formId"`
	Delivered bool   `json:"delivered"`
}

func waitOpsFormClose(ctx context.Context, store ports.Store, form core.StoredProviderForm) *Fault {
	deadline := time.Now().Add(5 * time.Second)
	for {
		session, err := readOpsOpenForm(ctx, store, form)
		if err != nil {
			return unavailable()
		}
		if session == nil {
			return nil
		}
		if !time.Now().Before(deadline) {
			return formUncertain()
		}
		timer := time.NewTimer(100 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return formUncertain()
		case <-timer.C:
		}
	}
}

func formClosed() *Fault {
	return &Fault{Code: "FORM_CLOSED", Message: "The form is no longer open: it was answered, or its turn ended."}
}
func formAlreadySent() *Fault {
	return &Fault{Code: "FORM_ANSWER_SENT", Message: "An answer to this form was already sent; check the member's terminal."}
}
func formUncertain() *Fault {
	return &Fault{Code: "FORM_DELIVERY_UNCERTAIN", Message: "The keys were sent but the provider did not confirm the answer; check the member's terminal and answer there. Do not resend."}
}
func formPaneInMode() *Fault {
	// Short: the board shows it in one line and cuts the rest.
	return formDeliveryUnsupported("Not answered: its pane is scrolled. Press q there, then retry.")
}
func formDeliveryUnsupported(message string) *Fault {
	return &Fault{Code: "FORM_DELIVERY_UNSUPPORTED", Message: message}
}
func formAnswerInvalid(message string) *Fault {
	return &Fault{Code: "FORM_ANSWER_INVALID", Message: message}
}
