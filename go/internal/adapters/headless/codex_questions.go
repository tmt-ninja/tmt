//go:build darwin || linux

package headless

import (
	"cmp"
	"context"
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// ask turns a request of Codex into an open question. One that TMT does not
// know is refused to Codex at once, so its turn never waits for nobody.
func (c *Codex) ask(message wireMessage) {
	var asked struct {
		Thread    string  `json:"threadId"`
		ItemID    string  `json:"itemId"`
		Reason    *string `json:"reason"`
		Command   *string `json:"command"`
		Folder    *string `json:"cwd"`
		Kind      string  `json:"kind"`
		GrantRoot *string `json:"grantRoot"`
		// What an allowed command may do beside it.
		Extra   json.RawMessage `json:"additionalPermissions"`
		Network *struct {
			Host     string `json:"host"`
			Protocol string `json:"protocol"`
		} `json:"networkApprovalContext"`
		Server    string `json:"serverName"`
		Mode      string `json:"mode"`
		Message   string `json:"message"`
		URL       string `json:"url"`
		Questions []struct {
			ID       string `json:"id"`
			Header   string `json:"header"`
			Question string `json:"question"`
			Other    bool   `json:"isOther"`
			Secret   bool   `json:"isSecret"`
			Options  []struct {
				Label       string `json:"label"`
				Description string `json:"description"`
			} `json:"options"`
		} `json:"questions"`
		Meta struct {
			Approval string          `json:"codex_approval_kind"`
			Tool     string          `json:"tool_name"`
			Params   json.RawMessage `json:"tool_params"`
		} `json:"_meta"`
		Schema struct {
			Properties map[string]formProperty `json:"properties"`
			Required   []string                `json:"required"`
		} `json:"requestedSchema"`
	}
	refuseAs := func(what string) {
		_ = c.wire.send(context.Background(), map[string]any{"id": message.ID, "error": wireError{Code: -32601, Message: "TMT cannot ask this"}})
		c.emit(Event{Kind: EventNotice, Text: "Codex asked for something that TMT cannot show" + what + " (" + message.Method + "). It was refused."})
	}
	refuse := func() { refuseAs("") }
	if json.Unmarshal(message.Params, &asked) != nil {
		refuse()
		return
	}
	if c.ofHelper(asked.Thread) {
		refuseAs(", for a helper of its own")
		return
	}
	question := &codexQuestion{request: message.ID}
	switch message.Method {
	case "item/commandExecution/requestApproval":
		if blank(asked.Command) || blank(asked.Folder) || asked.Kind != "" && asked.Kind != "command" {
			refuse() // Nobody can allow what cannot be shown.
			return
		}
		if extra := string(asked.Extra); extra != "" && extra != "null" {
			asked.Reason = addLine(asked.Reason, "It asks for these permissions as well: "+extra)
		}
		if asked.Network != nil {
			asked.Reason = addLine(asked.Reason, "It wants to reach "+asked.Network.Host+" ("+asked.Network.Protocol+").")
		}
		question.form = core.ProviderForm{Kind: core.FormPermission, Tool: &core.FormTool{Name: "command",
			Summary: *asked.Command, Command: asked.Command, Folder: asked.Folder, Reason: asked.Reason}}
		question.reply = codexDecision
	case "item/fileChange/requestApproval":
		c.mu.Lock()
		files := c.changes[asked.ItemID]
		c.mu.Unlock()
		if len(files) == 0 || !blank(asked.GrantRoot) {
			refuse()
			return
		}
		names := make([]string, 0, len(files))
		for _, file := range files {
			names = append(names, file.Path)
		}
		question.form = core.ProviderForm{Kind: core.FormPermission, Tool: &core.FormTool{Name: "files",
			Summary: strings.Join(names, ", "), Files: files, Reason: asked.Reason}}
		question.reply = codexDecision
	case "item/tool/requestUserInput":
		var ids []string
		for _, one := range asked.Questions {
			if one.Secret {
				refuse()
				return
			}
			row := core.FormQuestionRow{Text: one.Question, Choice: core.FormSingle, FreeText: one.Other || len(one.Options) == 0}
			if one.Header != "" {
				row.Header = &one.Header
			}
			row.Options = make([]core.FormOption, 0, len(one.Options))
			for _, option := range one.Options {
				row.Options = append(row.Options, core.FormOption{Label: option.Label, Description: &option.Description})
			}
			ids = append(ids, one.ID)
			question.form.Questions = append(question.form.Questions, row)
		}
		if len(ids) == 0 {
			refuse()
			return
		}
		question.form.Kind = core.FormQuestion
		question.reply = func(answer core.FormAnswer) (any, error) {
			return codexAnswers(ids, question.form.Questions, answer)
		}
	case "mcpServer/elicitation/request":
		switch {
		case asked.Meta.Approval == "mcp_tool_call":
			if asked.Server == "" || asked.Meta.Tool == "" {
				refuse()
				return
			}
			call := string(asked.Meta.Params)
			if call == "" || call == "null" {
				call = "{}" // Codex leaves them out of a call without arguments.
			}
			question.form = core.ProviderForm{Kind: core.FormPermission, Tool: &core.FormTool{
				Name: asked.Server + "." + asked.Meta.Tool, Summary: asked.Message, Command: &call}}
			question.reply = func(answer core.FormAnswer) (any, error) {
				if answer.Decision == nil {
					return nil, ErrAnswerUnfit
				}
				return elicited(*answer.Decision, nil), nil
			}
		case asked.Mode == "form":
			fields, ok := formFields(asked.Schema.Properties, asked.Schema.Required)
			if !ok {
				refuse()
				return
			}
			title := asked.Server + ": " + asked.Message
			question.form = core.ProviderForm{Kind: core.FormFields, Message: &title, Fields: fields}
			question.reply = func(answer core.FormAnswer) (any, error) {
				if answer.Decision != nil && !*answer.Decision {
					return elicited(false, nil), nil
				}
				if !fitsFields(fields, answer.Values) {
					return nil, ErrAnswerUnfit
				}
				return elicited(true, answer.Values), nil
			}
		default:
			refuse()
			return
		}
	default:
		refuse()
		return
	}
	form := question.form
	question.bytes = jsonBytes(form)
	c.answering.Lock()
	c.mu.Lock()
	// Two questions under one ID cannot be told apart later on, neither in an
	// answer nor when Codex calls one over. So neither stays open.
	before, replaced := c.asking(message.ID)
	delete(c.questions, before)
	open := question.bytes
	for _, other := range c.questions {
		open += other.bytes
	}
	fits := question.bytes <= questionBytes && open <= openQuestionBytes && replaced == nil
	c.asked++
	id := strconv.FormatUint(c.asked, 10)
	if fits {
		c.questions[id] = question
	}
	c.mu.Unlock()
	c.answering.Unlock()
	if replaced != nil {
		c.emit(Event{Kind: EventQuestionGone, ID: before, Answer: replaced.sent})
		refuseAs(", under the ID of a question that was still open")
		return
	}
	if !fits {
		refuseAs(" for its size")
		return
	}
	c.emit(Event{Kind: EventQuestionOpened, ID: id, Question: &form})
}

func blank(text *string) bool { return text == nil || strings.TrimSpace(*text) == "" }

func addLine(text *string, line string) *string {
	if !blank(text) {
		line = *text + "\n" + line
	}
	return &line
}

func codexDecision(answer core.FormAnswer) (any, error) {
	if answer.Decision == nil {
		return nil, ErrAnswerUnfit
	}
	if *answer.Decision {
		return map[string]string{"decision": "accept"}, nil
	}
	return map[string]string{"decision": "decline"}, nil
}

func elicited(allow bool, values map[string]any) any {
	if !allow {
		return map[string]any{"action": "decline"}
	}
	if values == nil {
		values = map[string]any{}
	}
	return map[string]any{"action": "accept", "content": values}
}

func codexAnswers(ids []string, rows []core.FormQuestionRow, answer core.FormAnswer) (any, error) {
	if len(answer.Questions) != len(ids) {
		return nil, ErrAnswerUnfit
	}
	type answered struct {
		Answers []string `json:"answers"`
	}
	answers := make(map[string]answered, len(ids))
	for i, given := range answer.Questions {
		var picked []string
		for _, pick := range given.Picks {
			if pick >= uint64(len(rows[i].Options)) {
				return nil, ErrAnswerUnfit
			}
			picked = append(picked, rows[i].Options[pick].Label)
		}
		if given.Other != nil {
			if !rows[i].FreeText {
				return nil, ErrAnswerUnfit
			}
			picked = append(picked, *given.Other)
		}
		if len(picked) != 1 {
			return nil, ErrAnswerUnfit
		}
		answers[ids[i]] = answered{picked}
	}
	return map[string]any{"answers": answers}, nil
}

type formProperty struct {
	Type        string   `json:"type"`
	Title       string   `json:"title"`
	Description *string  `json:"description"`
	Enum        []string `json:"enum"`
	OneOf       []struct {
		Const string `json:"const"`
	} `json:"oneOf"`
}

// formFields reads the flat schema that MCP allows. An unknown type makes the
// whole form unfit to show: a field left out could not be answered.
func formFields(properties map[string]formProperty, required []string) ([]core.FormField, bool) {
	names := make([]string, 0, len(properties))
	for name := range properties {
		names = append(names, name)
	}
	slices.Sort(names)
	fields := make([]core.FormField, 0, len(names))
	for _, name := range names {
		property := properties[name]
		field := core.FormField{Name: name, Title: cmp.Or(property.Title, name), Description: property.Description,
			Required: slices.Contains(required, name), Options: property.Enum}
		for _, option := range property.OneOf {
			field.Options = append(field.Options, option.Const)
		}
		switch {
		case property.Type == "string" && len(field.Options) != 0:
			field.Type = core.FormFieldChoice
		case property.Type == "string":
			field.Type = core.FormFieldText
		case property.Type == "number" || property.Type == "integer" || property.Type == "boolean":
			field.Type = core.FormFieldType(property.Type)
		default:
			return nil, false
		}
		fields = append(fields, field)
	}
	return fields, true
}

func fitsFields(fields []core.FormField, values map[string]any) bool {
	known := 0
	for _, field := range fields {
		value, given := values[field.Name]
		if !given {
			if field.Required {
				return false
			}
			continue
		}
		known++
		var fits bool
		switch field.Type {
		case core.FormFieldBoolean:
			_, fits = value.(bool)
		case core.FormFieldNumber, core.FormFieldInteger:
			var number float64
			number, fits = value.(float64)
			fits = fits && (field.Type == core.FormFieldNumber || number == math.Trunc(number))
		default:
			var text string
			text, fits = value.(string)
			fits = fits && len(text) <= core.FormMaxOtherBytes &&
				(field.Type == core.FormFieldText || slices.Contains(field.Options, text))
		}
		if !fits {
			return false
		}
	}
	return known == len(values)
}
