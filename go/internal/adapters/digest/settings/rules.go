package settings

import (
	"bytes"
	"fmt"

	"github.com/pelletier/go-toml/v2"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

type ruleFile struct {
	Version int                        `toml:"version"`
	Team    string                     `toml:"teamId"`
	Rules   map[string]core.DigestRule `toml:"rules"`
	Seats   map[string]struct {
		Rules map[string]core.DigestRule `toml:"rules"`
	} `toml:"seats"`
}

func ReadRuleFile(path, id, seat string) (string, *core.DigestRule, error) {
	data, failure := read(path)
	if failure != nil {
		return "", nil, failure
	}
	if len(data) == 0 || len(data) > 262144 {
		return "", nil, fmt.Errorf("Expected a nonempty TOML file up to 256 KiB")
	}
	var doc ruleFile
	if toml.NewDecoder(bytes.NewReader(data)).DisallowUnknownFields().Decode(&doc) != nil || doc.Version != 1 || !core.ValidUUID(doc.Team) {
		return "", nil, fmt.Errorf("Invalid v1 rules file or teamId")
	}
	rules := doc.Rules
	if seat != "" {
		rules = doc.Seats[seat].Rules
	}
	v, ok := rules[id]
	if !ok {
		return "", nil, fmt.Errorf("No matching rule for this scope")
	}
	return doc.Team, &v, nil
}
