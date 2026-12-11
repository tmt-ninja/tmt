package core

type FormKind string

const (
	FormQuestion     FormKind = "question"
	FormPermission   FormKind = "permission"
	FormPlanApproval FormKind = "planApproval"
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
	Truncated bool              `json:"truncated"`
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
	Decision  *bool
	Questions []FormQuestionAnswer
}

type FormQuestionAnswer struct {
	Picks []uint64
	Other *string
}
