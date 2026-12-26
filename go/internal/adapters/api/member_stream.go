//go:build darwin || linux

package api

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/headless"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const (
	memberSettings  = "member.settings"
	memberStream    = "member.stream"
	memberInterrupt = "member.interrupt"
	memberHeadless  = "member.headlessCheck"

	memberStreamWaitMs = 20_000
	maxAnswerReason    = 4096
)

type memberStreamDocument struct {
	IdentityID core.IdentityID `json:"identityId"`
	headless.Stream
}

func (s *requestSession) respondMemberStream(ctx context.Context, request Request) (any, *Fault) {
	var input struct {
		ID     core.IdentityID `json:"identityId"`
		After  uint64          `json:"after"`
		WaitMs uint64          `json:"waitMs"`
	}
	if !decodeObject(request.Input, &input) || !validOpsReferenceID(string(input.ID)) || input.WaitMs > memberStreamWaitMs {
		return nil, invalid()
	}
	pane, fault := s.headlessPane(ctx, input.ID)
	if fault != nil {
		return nil, fault
	}
	stream, err := headless.ReadStream(ctx, s.root, pane, input.After, time.Duration(input.WaitMs)*time.Millisecond)
	if err != nil {
		return nil, memberSilent()
	}
	return memberStreamDocument{IdentityID: input.ID, Stream: *stream}, nil
}

func (s *requestSession) respondMemberSettings(ctx context.Context, raw jsontext.Value) (any, *Fault) {
	var input headless.SettingsRequest
	if !decodeObject(raw, &input) || !validOpsReferenceID(string(input.IdentityID)) {
		return nil, invalid()
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	return MemberSettings(ctx, s.root, s.store, input)
}

// MemberSettings is shared by the command and API.
func MemberSettings(ctx context.Context, root home.Root, store ports.Store, input headless.SettingsRequest) (*headless.SettingsDocument, *Fault) {
	pane, fault := memberPane(ctx, store, input.IdentityID)
	if fault != nil {
		return nil, fault
	}
	doc, err := headless.Settings(ctx, root, pane, input)
	if refused, ok := errors.AsType[*headless.Refusal](err); ok {
		return nil, &Fault{Code: "MEMBER_SETTINGS_REFUSED", Message: refused.Reason}
	}
	if err != nil || doc == nil {
		return nil, memberSilent()
	}
	return doc, nil
}

// HeadlessRefusal is what stands between a member and a headless restart.
type HeadlessRefusal struct {
	Code     string `json:"code"`
	Reason   string `json:"reason"`
	NextStep string `json:"nextStep,omitempty"`
}

// respondMemberHeadless asks before a person chooses. It changes nothing, and
// a restart checks again.
func (s *requestSession) respondMemberHeadless(ctx context.Context, raw jsontext.Value) (any, *Fault) {
	id, ok := decodeMemberID(raw)
	if !ok {
		return nil, invalid()
	}
	if s.board.HeadlessCheck == nil {
		return nil, unavailable()
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	identity, _, err := readOpsIdentityBinding(ctx, s.store, id)
	if err != nil {
		return nil, unavailable()
	}
	if identity == nil {
		return nil, &Fault{Code: "NAME_NOT_FOUND", Message: "The selected identity was not found."}
	}
	refusal, err := s.board.HeadlessCheck(ctx, s.store, id)
	if err != nil {
		return nil, unavailable()
	}
	return struct {
		IdentityID core.IdentityID  `json:"identityId"`
		Possible   bool             `json:"possible"`
		Refusal    *HeadlessRefusal `json:"refusal,omitempty"`
	}{id, refusal == nil, refusal}, nil
}

func decodeMemberID(raw jsontext.Value) (core.IdentityID, bool) {
	var input struct {
		ID core.IdentityID `json:"identityId"`
	}
	return input.ID, decodeObject(raw, &input) && validOpsReferenceID(string(input.ID))
}

func (s *requestSession) respondMemberInterrupt(ctx context.Context, raw jsontext.Value) (any, *Fault) {
	id, ok := decodeMemberID(raw)
	if !ok {
		return nil, invalid()
	}
	pane, fault := s.headlessPane(ctx, id)
	if fault != nil {
		return nil, fault
	}
	if err := headless.Interrupt(ctx, s.root, pane); err != nil {
		return nil, memberSilent()
	}
	return map[string]any{"identityId": id, "interrupted": true}, nil
}

func (s *requestSession) headlessPane(ctx context.Context, id core.IdentityID) (string, *Fault) {
	if fault := s.open(ctx); fault != nil {
		return "", fault
	}
	return memberPane(ctx, s.store, id)
}
func memberPane(ctx context.Context, store ports.Store, id core.IdentityID) (string, *Fault) {
	var identity *core.Identity
	var pane string
	if err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		if identity, err = tx.Identities().FindByID(id); err != nil || identity == nil {
			return err
		}
		pane, err = headlessPaneOf(tx, id)
		return err
	}); err != nil {
		return "", unavailable()
	}
	if identity == nil {
		return "", &Fault{Code: "NAME_NOT_FOUND", Message: "The selected identity was not found."}
	}
	if pane == "" {
		return "", &Fault{Code: "MEMBER_NOT_HEADLESS", Message: "This member has a terminal or does not run; read its terminal instead."}
	}
	return pane, nil
}

// headlessPaneOf is where a headless member's runner listens, or empty.
func headlessPaneOf(tx ports.StoreTx, id core.IdentityID) (string, error) {
	metadata, err := tx.Identities().ReadMetadata(id)
	if err != nil || metadata[core.MemberHeadlessKey] == "" {
		return "", err
	}
	binding, err := tx.Bindings().FindByIdentity(id)
	if err != nil || binding == nil || binding.Server.Host != core.BuiltinHost {
		return "", err
	}
	return binding.PaneID, nil
}

func memberSilent() *Fault {
	return &Fault{Code: "MEMBER_UNAVAILABLE", Message: "The headless agent does not answer. It may have ended; start it again."}
}

type headlessForm struct {
	identity core.IdentityID
	pane     string
	question headless.Question
}

// headlessForms reads what headless members ask. Their questions live in
// their runners: only a runner can answer one, and it ends with its runner.
// silent says that a runner did not answer, so that a form may be missing.
func (s *requestSession) headlessForms(ctx context.Context, only *core.IdentityID) (forms []headlessForm, silent bool, err error) {
	panes := make(map[core.IdentityID]string)
	var order []core.IdentityID
	if err := s.store.Read(ctx, func(tx ports.StoreTx) error {
		members, err := tx.Identities().ListMatchingMetadata([]core.MetadataFilter{{Key: core.MemberHeadlessKey}})
		if err != nil {
			return err
		}
		for _, member := range members {
			if only != nil && *only != member.ID {
				continue
			}
			pane, err := headlessPaneOf(tx, member.ID)
			if err != nil {
				return err
			}
			if pane != "" {
				order, panes[member.ID] = append(order, member.ID), pane
			}
		}
		return nil
	}); err != nil {
		return nil, false, err
	}
	listening := make([]string, 0, len(order))
	for _, id := range order {
		listening = append(listening, panes[id])
	}
	for at, asked := range headless.QuestionsOf(ctx, s.root, listening) {
		silent = silent || asked.Silent
		for _, question := range asked.Questions {
			forms = append(forms, headlessForm{order[at], listening[at], question})
		}
	}
	return forms, silent, nil
}

func (f headlessForm) document(person bool) opsFormDocument {
	return opsFormDocument{ProviderForm: f.question.Form, FormID: f.question.ID, IdentityID: f.identity,
		OpenedMs: f.question.OpenedMs, Answerable: person && !f.question.Form.Truncated, AnswerIn: "client"}
}

// answersAsPerson: no agent is above this process. Core cannot prove a person;
// the runner looks again at whoever sends the answer.
func answersAsPerson(ctx context.Context) bool {
	below, err := runtime.Observer{Process: process.Runner{}}.BelowAgent(ctx, os.Getpid())
	return err == nil && !below
}

func (s *requestSession) answerHeadless(ctx context.Context, form headlessForm, given opsFormAnswer) (any, *Fault) {
	answer, fault := headlessAnswer(form.question.Form, given)
	if fault != nil {
		return nil, fault
	}
	err := headless.Answer(ctx, s.root, form.pane, form.question.ID, *answer)
	var refused *headless.Refusal
	switch {
	case err == nil:
		return formAnswered{form.question.ID, true}, nil
	case errors.Is(err, headless.ErrNoRunner):
		return nil, formClosed()
	case !errors.As(err, &refused):
		return nil, headlessUncertain()
	}
	switch refused.Kind {
	case headless.RefusedAgent:
		return nil, &Fault{Code: "HUMAN_REQUIRED", Message: "Only a person answers this, from their own terminal or the board there. Nothing was answered: " + refused.Reason + "."}
	case headless.RefusedGone:
		return nil, formClosed()
	case headless.RefusedUnfit:
		return nil, formAnswerInvalid("The answer does not fit the form.")
	case headless.RefusedLost:
		return nil, headlessUncertain()
	}
	return nil, &Fault{Code: "FORM_DELIVERY_FAILED", Message: "The agent did not take the answer: " + refused.Reason + "."}
}

func headlessUncertain() *Fault {
	return &Fault{Code: "FORM_DELIVERY_UNCERTAIN", Message: "The answer was sent, but the agent did not confirm it. Read the member's stream before anything else; do not resend."}
}

func headlessAnswer(form core.ProviderForm, given opsFormAnswer) (*core.FormAnswer, *Fault) {
	var answer *core.FormAnswer
	switch form.Kind {
	case core.FormPermission, core.FormPlanApproval:
		if given.Decision == nil || given.Choices != nil || given.Other != nil || given.Values != nil {
			return nil, formAnswerInvalid("This form takes a decision: allow or deny.")
		}
		if form.Truncated && *given.Decision == "allow" {
			return nil, formAnswerInvalid("This form was too large to show whole, so it can only be denied.")
		}
		answer = &core.FormAnswer{Decision: new(*given.Decision == "allow")}
	case core.FormFields:
		if given.Choices != nil || given.Other != nil || (given.Values == nil) == (given.Decision == nil) ||
			given.Decision != nil && *given.Decision != "deny" {
			return nil, formAnswerInvalid("This form takes values by field name, or the decision deny.")
		}
		if given.Decision != nil {
			answer = &core.FormAnswer{Decision: new(false)}
		} else {
			answer = &core.FormAnswer{Values: given.Values}
		}
	default:
		if given.Values != nil {
			return nil, formAnswerInvalid("A question form takes choices, and optional other text.")
		}
		var fault *Fault
		if answer, fault = validateOpsFormAnswer(form, given); fault != nil {
			return nil, fault
		}
	}
	if given.Reason != nil {
		reason := strings.TrimSpace(*given.Reason)
		if answer.Decision == nil || *answer.Decision || reason == "" || len(reason) > maxAnswerReason {
			return nil, formAnswerInvalid("A reason goes with a refusal only, and has at most 4096 bytes.")
		}
		answer.Reason = &reason
	}
	return answer, nil
}
