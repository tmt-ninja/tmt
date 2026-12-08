package install

import (
	"strings"
	"testing"
)

// Native tmt-adapters native_install/uses.rs parse (:258-333) with invalid()
// (:246-251): each rule has its own sentence, and the rules are checked in
// this order. An extension author installing a candidate archive reads it.
func TestExtensionUsesDeclarationSaysWhichRuleAsNative(t *testing.T) {
	use := func(feature, label, extension, requires string) string {
		return `{"feature":` + feature + `,"label":` + label + `,"extension":` + extension + `,"requires":` + requires + `}`
	}
	good := use(`"sync"`, `"Sync"`, `"remote"`, `">=1.2.3"`)
	nine := strings.TrimSuffix(strings.Repeat(good+",", 9), ",")
	for _, row := range []struct{ line, body, want string }{
		{":259-261", `{"version":1,"uses":[],"x":"` + strings.Repeat("a", 4096) + `"}`, "larger than 4 KiB"},
		{":262", `{"version":1,"uses":[]`, "not JSON"},
		{":262", `{"version":1,"uses":[]} {}`, "not JSON"},
		{":262 (serde's nesting limit)", `{"version":1,"uses":` + strings.Repeat("[", 128) + strings.Repeat("]", 128) + `}`, "not JSON"},
		{":263-274", `[]`, "expected version, uses and optional requiresCli and messageProtocols"},
		{":263-274", `{"version":1}`, "expected version, uses and optional requiresCli and messageProtocols"},
		{":263-274", `{"version":1,"uses":[],"extra":true}`, "expected version, uses and optional requiresCli and messageProtocols"},
		{":275-277", `{"version":2,"uses":[]}`, "unsupported version"},
		{":275-277", `{"version":1.0,"uses":[]}`, "unsupported version"},
		{":275-277", `{"version":"1","uses":[]}`, "unsupported version"},
		{":278-286", `{"version":1,"uses":[],"requiresCli":"1.2.3"}`, "requiresCli must be >=X.Y.Z or >=X.Y.Z-pre"},
		{":278-286", `{"version":1,"uses":[],"requiresCli":">=1.2.3+build"}`, "requiresCli must be >=X.Y.Z or >=X.Y.Z-pre"},
		{":278-286", `{"version":1,"uses":[],"requiresCli":null}`, "requiresCli must be >=X.Y.Z or >=X.Y.Z-pre"},
		{":287-291, :336-352", `{"version":1,"uses":[],"messageProtocols":[]}`, "messageProtocols must list one to eight ascending versions from 1 to 255"},
		{":287-291, :336-352", `{"version":1,"uses":[],"messageProtocols":[2,1]}`, "messageProtocols must list one to eight ascending versions from 1 to 255"},
		{":287-291, :336-352", `{"version":1,"uses":[],"messageProtocols":[0]}`, "messageProtocols must list one to eight ascending versions from 1 to 255"},
		{":287-291, :336-352", `{"version":1,"uses":[],"messageProtocols":[256]}`, "messageProtocols must list one to eight ascending versions from 1 to 255"},
		{":287-291, :336-352", `{"version":1,"uses":[],"messageProtocols":[1.0]}`, "messageProtocols must list one to eight ascending versions from 1 to 255"},
		{":292-295", `{"version":1,"uses":{}}`, "uses must be a list of at most 8"},
		{":292-295", `{"version":1,"uses":[` + nine + `]}`, "uses must be a list of at most 8"},
		{":298-301", `{"version":1,"uses":["sync"]}`, "each use needs exactly feature, label, extension, requires"},
		{":298-301", `{"version":1,"uses":[{"feature":"sync","label":"Sync","extension":"remote"}]}`, "each use needs exactly feature, label, extension, requires"},
		{":298-301", `{"version":1,"uses":[` + strings.TrimSuffix(good, "}") + `,"more":1}]}`, "each use needs exactly feature, label, extension, requires"},
		{":303-305", `{"version":1,"uses":[` + use(`"Sync"`, `"Sync"`, `"remote"`, `">=1.2.3"`) + `]}`, "feature must match [a-z][a-z0-9-]{0,31}"},
		{":303-305", `{"version":1,"uses":[` + use(`7`, `"Sync"`, `"remote"`, `">=1.2.3"`) + `]}`, "feature must match [a-z][a-z0-9-]{0,31}"},
		{":306-311", `{"version":1,"uses":[` + use(`"sync"`, `""`, `"remote"`, `">=1.2.3"`) + `]}`, "label must be 1 to 48 printable characters"},
		{":306-311", `{"version":1,"uses":[` + use(`"sync"`, `"a‮b"`, `"remote"`, `">=1.2.3"`) + `]}`, "label must be 1 to 48 printable characters"},
		{":312-314", `{"version":1,"uses":[` + use(`"sync"`, `"Sync"`, `"ops"`, `">=1.2.3"`) + `]}`, "extension must be another installable official extension"},
		{":312-314", `{"version":1,"uses":[` + use(`"sync"`, `"Sync"`, `"cli"`, `">=1.2.3"`) + `]}`, "extension must be another installable official extension"},
		{":315-317", `{"version":1,"uses":[` + use(`"sync"`, `"Sync"`, `"remote"`, `"1.2.3"`) + `]}`, "requires must be >=X.Y.Z or >=X.Y.Z-pre"},
		{":318-320", `{"version":1,"uses":[` + good + `,` + good + `]}`, "duplicate feature"},
		// The first broken rule is the one named: the top level before a use.
		{"order", `{"version":3,"uses":[` + use(`"Sync"`, `""`, `"ops"`, `"x"`) + `]}`, "unsupported version"},
		{"order", `{"version":1,"uses":[` + use(`"Sync"`, `""`, `"ops"`, `"x"`) + `],"requiresCli":"x"}`, "requiresCli must be >=X.Y.Z or >=X.Y.Z-pre"},
		{"order", `{"version":1,"uses":[` + use(`"sync"`, `""`, `"ops"`, `"x"`) + `]}`, "label must be 1 to 48 printable characters"},
	} {
		_, err := parseExtensionDeclaration("ops", []byte(row.body))
		if err == nil || err.Error() != "Invalid TMT-USES.json: "+row.want {
			t.Errorf("uses.rs %s: %.80s\n   got %v\n  want Invalid TMT-USES.json: %s", row.line, row.body, err, row.want)
		}
	}
	declaration, err := parseExtensionDeclaration("ops", []byte(` {"uses":[`+good+`],"version":1,"requiresCli":">=5.0.0-alpha.1","messageProtocols":[1,3],"version":1} `))
	if err != nil || len(declaration.Uses) != 1 || declaration.Uses[0].Feature != "sync" || declaration.Uses[0].Requires != ">=1.2.3" ||
		declaration.RequiresCLI != ">=5.0.0-alpha.1" || len(declaration.MessageProtocols) != 2 || declaration.MessageProtocols[1] != 3 {
		t.Errorf("a valid declaration = %+v (%v)", declaration, err)
	}
}
