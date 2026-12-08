package output

import (
	"bytes"
	"encoding/json"
	"io"
)

// EncodeJSON writes one JSON document and a newline, as every --json report
// and every JSON file of TMT is written: Marshal's text, so native's
// serde_json escapes. indent is the pretty-print unit, or empty for the
// compact form. Reports and file writers both use it.
func EncodeJSON(w io.Writer, value any, indent string) error {
	text, err := Marshal(value)
	if err != nil {
		return err
	}
	if indent != "" {
		var pretty bytes.Buffer
		if err := json.Indent(&pretty, text, "", indent); err != nil {
			return err
		}
		text = pretty.Bytes()
	}
	_, err = w.Write(append(text, '\n'))
	return err
}
