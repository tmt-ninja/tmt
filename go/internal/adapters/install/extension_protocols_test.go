//go:build darwin || linux

package install

import (
	"slices"
	"testing"
)

// Native native_install/uses_tests.rs
// message_protocols_are_one_to_eight_ascending_versions_and_nothing_else_is_admitted.
func TestMessageProtocolsAreOneToEightAscendingVersions(t *testing.T) {
	for name, text := range map[string]string{
		"empty":         `{"version":1,"messageProtocols":[],"uses":[]}`,
		"zero":          `{"version":1,"messageProtocols":[0],"uses":[]}`,
		"above 255":     `{"version":1,"messageProtocols":[256],"uses":[]}`,
		"descending":    `{"version":1,"messageProtocols":[2,1],"uses":[]}`,
		"duplicate":     `{"version":1,"messageProtocols":[1,1],"uses":[]}`,
		"a string":      `{"version":1,"messageProtocols":["1"],"uses":[]}`,
		"not a list":    `{"version":1,"messageProtocols":1,"uses":[]}`,
		"nine versions": `{"version":1,"messageProtocols":[1,2,3,4,5,6,7,8,9],"uses":[]}`,
		"another key":   `{"version":1,"messageProtocols":[1],"channels":[1],"uses":[]}`,
	} {
		if _, err := parseExtensionDeclaration("remote", []byte(text)); err == nil {
			t.Errorf("%s admitted", name)
		}
	}
	both, err := parseExtensionDeclaration("remote", []byte(`{"version":1,"requiresCli":">=0.0.1","messageProtocols":[1,3],"uses":[]}`))
	if err != nil || !slices.Equal(both.MessageProtocols, []uint8{1, 3}) || both.RequiresCLI != ">=0.0.1" {
		t.Fatalf("declared protocols: %+v %v", both, err)
	}
	none, err := parseExtensionDeclaration("remote", []byte(`{"version":1,"uses":[]}`))
	if err != nil || len(none.MessageProtocols) != 0 {
		t.Fatalf("undeclared protocols: %+v %v", none, err)
	}
}
