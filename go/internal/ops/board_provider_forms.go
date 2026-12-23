package ops

import (
	"sort"
	"strings"
)

// Provider forms (workspace/observe.rs ProviderForm): questions, plan
// approvals and permission requests a member's provider holds open, read
// with every view through forms.list.

type providerOption struct {
	label       string
	description *string
}

type providerQuestion struct {
	text     string
	header   *string
	choice   string
	options  []providerOption
	freeText bool
}

type providerTool struct{ name, summary string }

type providerForm struct {
	formID, identityID string
	openedMS           uint64
	kind               string
	questions          []providerQuestion
	tool               *providerTool
	plan               *string
	truncated          bool
	answerable         bool
	answerIn           string
}

func (f providerForm) equal(other providerForm) bool {
	return Encode(f.object()) == Encode(other.object())
}

// object is the form as Core listed it, for comparison.
func (f providerForm) object() *Object {
	var questions []any
	for _, question := range f.questions {
		var options []any
		for _, option := range question.options {
			options = append(options, Obj("label", option.label, "description", nullableText(option.description)))
		}
		questions = append(questions, Obj("text", question.text, "header", nullableText(question.header), "choice", question.choice,
			"options", options, "freeText", question.freeText))
	}
	var tool any
	if f.tool != nil {
		tool = Obj("name", f.tool.name, "summary", f.tool.summary)
	}
	return Obj("formId", f.formID, "identityId", f.identityID, "openedMs", Num(f.openedMS), "kind", f.kind, "questions", questions,
		"tool", tool, "plan", nullableText(f.plan), "truncated", f.truncated, "answerable", f.answerable, "answerIn", f.answerIn)
}

func nullableText(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}

func (f providerForm) valid() bool {
	fits := func(value string, limit int) bool { return len(value) <= limit }
	if !uuidLike(f.formID) || !uuidLike(f.identityID) || f.kind != "question" && f.kind != "permission" && f.kind != "planApproval" ||
		f.answerIn != "client" && f.answerIn != "terminal" || f.answerable != (f.answerIn == "client") || len(f.questions) > 4 {
		return false
	}
	for _, question := range f.questions {
		if !fits(question.text, 2048) || question.header != nil && !fits(*question.header, 256) ||
			question.choice != "single" && question.choice != "multiple" || len(question.options) > 8 {
			return false
		}
		for _, option := range question.options {
			if !fits(option.label, 256) || option.description != nil && !fits(*option.description, 2048) {
				return false
			}
		}
	}
	return (f.tool == nil || fits(f.tool.name, 256) && fits(f.tool.summary, 2048)) && (f.plan == nil || fits(*f.plan, 64*1024))
}

func (f providerForm) summary() string {
	switch f.kind {
	case "question":
		if len(f.questions) == 0 {
			return "Question"
		}
		question := f.questions[0]
		var labels []string
		for _, option := range question.options {
			labels = append(labels, option.label)
		}
		if len(labels) == 0 {
			return question.text
		}
		return question.text + " · " + strings.Join(labels, " / ")
	case "permission":
		if f.tool == nil {
			return "Permission"
		}
		return f.tool.name + " · " + strings.SplitN(toolRequest(f.tool.summary), "\n", 2)[0]
	}
	if f.plan == nil {
		return "Plan approval"
	}
	return *f.plan
}

// optionalText reads key as absent, null or a string; false for anything else.
func optionalTextField(value any, key string) (*string, bool) {
	object, ok := value.(*Object)
	if !ok {
		return nil, false
	}
	field := object.Get(key)
	if field == nil {
		return nil, true
	}
	text, ok := field.(string)
	if !ok {
		return nil, false
	}
	return &text, true
}

// parseProviderForms is observe.rs provider_forms: the whole list or nothing.
func parseProviderForms(value any) ([]providerForm, bool) {
	rows, ok := Arr(Path(value, "forms"))
	if !ok || len(rows) > 1024 {
		return nil, false
	}
	forms := make([]providerForm, 0, len(rows))
	for _, row := range rows {
		form, ok := parseProviderForm(row)
		if !ok || !form.valid() {
			return nil, false
		}
		forms = append(forms, form)
	}
	sort.SliceStable(forms, func(i, j int) bool { return forms[i].openedMS < forms[j].openedMS })
	ids := map[string]bool{}
	for _, form := range forms {
		if ids[form.formID] {
			return nil, false
		}
		ids[form.formID] = true
	}
	return forms, true
}

func parseProviderForm(row any) (providerForm, bool) {
	var form providerForm
	if questions := Path(row, "questions"); questions != nil {
		list, ok := Arr(questions)
		if !ok {
			return form, false
		}
		for _, item := range list {
			var question providerQuestion
			var okText, okChoice, okFree bool
			question.text, okText = Str(Path(item, "text"))
			header, okHeader := optionalTextField(item, "header")
			question.header = header
			question.choice, okChoice = Str(Path(item, "choice"))
			question.freeText, okFree = Path(item, "freeText").(bool)
			options, okOptions := Arr(Path(item, "options"))
			if !okText || !okHeader || !okChoice || !okFree || !okOptions {
				return form, false
			}
			for _, entry := range options {
				label, okLabel := Str(Path(entry, "label"))
				description, okDescription := optionalTextField(entry, "description")
				if !okLabel || !okDescription {
					return form, false
				}
				question.options = append(question.options, providerOption{label, description})
			}
			form.questions = append(form.questions, question)
		}
	}
	if tool := Path(row, "tool"); tool != nil {
		name, okName := Str(Path(tool, "name"))
		summary, okSummary := Str(Path(tool, "summary"))
		if !okName || !okSummary {
			return form, false
		}
		form.tool = &providerTool{name, summary}
	}
	var okID, okIdentity, okOpened, okKind, okTruncated, okAnswerable, okIn, okPlan bool
	form.formID, okID = Str(Path(row, "formId"))
	form.identityID, okIdentity = Str(Path(row, "identityId"))
	form.openedMS, okOpened = U64(Path(row, "openedMs"))
	form.kind, okKind = Str(Path(row, "kind"))
	form.plan, okPlan = optionalTextField(row, "plan")
	form.truncated, okTruncated = Path(row, "truncated").(bool)
	form.answerable, okAnswerable = Path(row, "answerable").(bool)
	form.answerIn, okIn = Str(Path(row, "answerIn"))
	return form, okID && okIdentity && okOpened && okKind && okPlan && okTruncated && okAnswerable && okIn
}

// readProviderForms is one forms.list read; false when it failed or is unsupported.
func readProviderForms(core *Core) ([]providerForm, bool) {
	document, err := core.API("forms.list", Obj())
	if err != nil {
		return nil, false
	}
	return parseProviderForms(document)
}

// memberForms is the snapshot's forms of identity.
func (s *OpsWorkspaceSnapshot) memberForms(identity string) []providerForm {
	var forms []providerForm
	for _, form := range s.Forms {
		if form.identityID == identity {
			forms = append(forms, form)
		}
	}
	return forms
}
