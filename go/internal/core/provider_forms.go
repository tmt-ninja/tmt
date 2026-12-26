package core

type FormKind string

const (
	FormQuestion     FormKind = "question"
	FormPermission   FormKind = "permission"
	FormPlanApproval FormKind = "planApproval"
	// FormFields asks for typed values, as an MCP server does.
	FormFields FormKind = "form"
)

type FormChoice string

const (
	FormSingle   FormChoice = "single"
	FormMultiple FormChoice = "multiple"
)

const FormMaxOtherBytes = 2048

type ProviderForm struct {
	Kind      FormKind          `json:"kind"`
	Questions []FormQuestionRow `json:"questions,omitempty"`
	Tool      *FormTool         `json:"tool,omitempty"`
	Plan      *string           `json:"plan,omitempty"`
	// Message is what the asker says above its fields.
	Message   *string     `json:"message,omitempty"`
	Fields    []FormField `json:"fields,omitempty"`
	Truncated bool        `json:"truncated"`
}

type FormQuestionRow struct {
	Text     string       `json:"text"`
	Header   *string      `json:"header,omitempty"`
	Choice   FormChoice   `json:"choice"`
	Options  []FormOption `json:"options"`
	FreeText bool         `json:"freeText"`
}

type FormOption struct {
	Label       string  `json:"label"`
	Description *string `json:"description,omitempty"`
}

type FormTool struct {
	Name    string `json:"name"`
	Summary string `json:"summary"`
	// What an allowed permission does, exactly as the provider will do it.
	// Only a headless member's form has them.
	Command *string          `json:"command,omitempty"`
	Folder  *string          `json:"folder,omitempty"`
	Reason  *string          `json:"reason,omitempty"`
	Files   []FormFileChange `json:"files,omitempty"`
}

type FormFileChange struct {
	Path   string `json:"path"`
	Change string `json:"change"`
	// To is the new path of a file that is moved.
	To   string `json:"to,omitempty"`
	Diff string `json:"diff"`
}

type FormFieldType string

const (
	FormFieldText    FormFieldType = "text"
	FormFieldNumber  FormFieldType = "number"
	FormFieldInteger FormFieldType = "integer"
	FormFieldBoolean FormFieldType = "boolean"
	FormFieldChoice  FormFieldType = "choice"
)

type FormField struct {
	Name        string        `json:"name"`
	Title       string        `json:"title"`
	Description *string       `json:"description,omitempty"`
	Type        FormFieldType `json:"type"`
	Options     []string      `json:"options,omitempty"`
	Required    bool          `json:"required"`
}

type StoredProviderForm struct {
	FormID          string
	IdentityID      IdentityID
	OpenedMs        uint64
	Form            ProviderForm
	ProviderVersion *string
	SentMs          *uint64
}

type FormAnswer struct {
	Decision  *bool                `json:"decision,omitempty"`
	Questions []FormQuestionAnswer `json:"questions,omitempty"`
	// Reason tells the agent why something was refused.
	Reason *string `json:"reason,omitempty"`
	// Values answers a form of fields, by field name.
	Values map[string]any `json:"values,omitempty"`
}

type FormQuestionAnswer struct {
	Picks []uint64 `json:"picks,omitempty"`
	Other *string  `json:"other,omitempty"`
}
