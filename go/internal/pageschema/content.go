package colabschema

import "github.com/tmt-ninja/tmt/go/internal/colabmodel"

// MaxStateBytes bounds a page's decoded state and its projected source.
const MaxStateBytes = 24 * 1024 * 1024

// shellExcluded are the ordinary-page keys a shell page never carries.
var shellExcluded = []string{"work", "creator", "questions", "template", "fromTemplate",
	"pageState", "resources", "owner", "priority", "next", "blocked", "team", "agent"}

// ValidateContent admits a content projection: `html` and `meta`, and on a
// page of blocks its `blocks` root, with every metadata key in the closed
// grammar and the page-type combinations the native decoder allows.
func ValidateContent(roots map[string]any) error {
	meta, ok := roots["meta"].(map[string]any)
	if !ok {
		return ErrInvalid
	}
	pageType, _ := meta["pageType"].(string)
	blocks := pageType == "blocks"
	html, ok := roots["html"].(string)
	expected := 2
	if blocks {
		expected++
	}
	if len(roots) != expected || !ok || len(html) > MaxStateBytes {
		return ErrInvalid
	}
	if blocks {
		value, found := roots["blocks"]
		if !found || ValidateBlocks(value) != nil {
			return ErrInvalid
		}
	}
	for key, value := range meta {
		if !ValidMetaValue(key, value) {
			return ErrInvalid
		}
	}
	_, hasReason := meta["layoutReason"]
	layout, _ := meta["layout"].(string)
	// The reason belongs to a canvas and to nothing else.
	if hasReason != (layout == "canvas") || has(meta, "shell") && has(meta, "layout") {
		return ErrInvalid
	}
	shell := pageType == "shell"
	if has(meta, "shell") != shell ||
		shell && hasAny(meta, shellExcluded...) ||
		// A page of blocks keeps no template and no layout; only it carries
		// the conversion time, the frozen legacy layout and where a topic was.
		blocks && hasAny(meta, "template", "layout", "layoutReason") ||
		!blocks && hasAny(meta, "convertedAt", "topicOf") ||
		// The page of a kept whiteboard is that board: it holds no text, no file and nothing it came from.
		has(meta, "board") && (!blocks || len(obj(roots["blocks"])) > 0 || html != "" || hasAny(meta, "convertedAt", "topicOf", "fromTemplate", "attachments")) ||
		has(meta, "legacyLayout") && (!blocks || !has(meta, "convertedAt")) ||
		shell && html != "" ||
		shell && has(meta, "attachments") {
		return ErrInvalid
	}
	return nil
}

// ValidMetaValue checks a single field. ValidateContent additionally
// checks the relationships between fields on a completed page.
func ValidMetaValue(key string, value any) bool {
	switch key {
	case "title":
		_, ok := value.(string)
		return ok
	case "publisherAgent", "originalAuthor":
		return validPublisherLabel(value)
	case "creationRecipient":
		recipient, ok := closedObject(value, []string{"machineId", "agentId"}, nil)
		if !ok {
			return false
		}
		agent, ok := recipient["agentId"].(string)
		_, machine := generatedProjectionID(recipient["machineId"])
		return ok && machine && colabmodel.ValidCoreID(agent)
	case "creator":
		return validCreator(value)
	case "questions":
		return validQuestions(value)
	case "template", "fromTemplate":
		return validTemplateMetadata(key, value)
	case "attachments":
		raw, ok := marshalProjection(value)
		return ok && colabmodel.ValidDocumentAttachments(raw)
	case "layout":
		return value == "column" || value == "full" || value == "canvas"
	case "layoutReason":
		return validLayoutReason(value)
	case "pageType":
		return value == "shell" || value == "blocks"
	case "convertedAt":
		return validProjectionMillis(value)
	case "topicOf":
		return validTopicOf(value)
	case "board":
		return validBoardOf(value)
	case "legacyLayout":
		layout, ok := value.(map[string]any)
		return ok && validLegacyLayout(layout)
	case "shell":
		return validShellMetadata(value)
	case "work":
		return validWorkMetadata(value)
	case "pageState":
		return value == "todo" || value == "in-progress" || value == "done"
	case "icon":
		return validPageIcon(value)
	case "resources":
		return validResources(value)
	case "owner", "priority", "next", "blocked", "team", "agent":
		return validPageWorkField(key, value)
	default:
		return false
	}
}

func has(object map[string]any, key string) bool {
	_, found := object[key]
	return found
}

func hasAny(object map[string]any, keys ...string) bool {
	for _, key := range keys {
		if has(object, key) {
			return true
		}
	}
	return false
}
