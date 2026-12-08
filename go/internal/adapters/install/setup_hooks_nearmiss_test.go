package install

import (
	"errors"
	"testing"
)

// Near-misses of the shipped hook forms. Native decides in two steps
// (setup/document.rs owned :158-213, setup/shipped_hooks.rs matches :18-40):
// the handlers whose command contains "__hook <driver>" are the candidates;
// none is "not owned", more than one is EditedHook; for exactly one the whole
// entry must EQUAL the shipped JSON for the launcher read out of it, else
// EditedHook. A member that does not parse, or a repeated member, is
// InvalidSettings. The same recognition decides consent, refresh and
// uninstall, so each row states native's verdict, derived from those lines.
func TestShippedHookNearMissesFollowNative(t *testing.T) {
	const owned, edited, invalid, absent = "owned", "edited", "invalid", "not owned"
	c := `{"type":"command","command":"'/p/tmt' __hook claude","timeout":3}`
	a := `{"type":"command","command":"'/p/tmt' __hook agy","timeout":3}`
	handler := func(members string) string { return `{"hooks":[{` + members + `}]}` }
	for _, row := range []struct{ name, provider, matcher, body, want string }{
		{"shipped grouped", "claude", "", `{"hooks":[` + c + `]}`, owned},
		{"shipped with its matcher", "claude", "Bash", `{"matcher":"Bash","hooks":[` + c + `]}`, owned},
		{"shipped agy bare", "agy", "", a, owned},
		{"a quote in the launcher, canonical", "claude", "", handler(`"type":"command","command":"'/p/a'\\''b/tmt' __hook claude","timeout":3`), owned},
		// The comparison is on parsed values, not bytes: member order,
		// insignificant whitespace and JSON escapes do not matter.
		{"members in another order", "claude", "", handler(`"timeout":3,"command":"'/p/tmt' __hook claude","type":"command"`), owned},
		{"insignificant whitespace", "claude", "Bash", "{ \"hooks\" : [ { \"type\" : \"command\" ,\n \"command\" : \"'/p/tmt' __hook claude\" , \"timeout\" : 3 } ] , \"matcher\" : \"Bash\" }", owned},
		{"JSON escapes in the strings", "claude", "", handler(`"type":"\u0063ommand","command":"\u0027\u002fp/tmt\u0027 __hook claude","timeout":3`), owned},
		// contains() makes a mere mention a candidate (document.rs :176,
		// :188); the suffix or the quotes then fail.
		{"a foreign command that mentions the marker", "claude", "", handler(`"type":"command","command":"echo __hook claude"`), edited},
		{"a longer driver name after the marker", "claude", "", handler(`"type":"command","command":"'/p/tmt' __hook claudex","timeout":3`), edited},
		{"extra outer member", "claude", "", `{"hooks":[` + c + `],"note":1}`, edited},
		{"a matcher where none is generated", "claude", "", `{"matcher":"Bash","hooks":[` + c + `]}`, edited},
		{"a different matcher", "claude", "Bash", `{"matcher":"Edit","hooks":[` + c + `]}`, edited},
		{"the matcher missing", "claude", "Bash", `{"hooks":[` + c + `]}`, edited},
		{"a second, foreign handler", "claude", "", `{"hooks":[` + c + `,{"type":"command","command":"echo"}]}`, edited},
		{"a second owned handler", "claude", "", `{"hooks":[` + c + `,` + c + `]}`, edited},
		{"timeout 5", "claude", "", handler(`"type":"command","command":"'/p/tmt' __hook claude","timeout":5`), edited},
		// rust/Cargo.toml builds serde_json with arbitrary_precision: a Number
		// is its source text, so any other spelling of three is not "3".
		{"timeout 3.0", "claude", "", handler(`"type":"command","command":"'/p/tmt' __hook claude","timeout":3.0`), edited},
		{"timeout 3e0", "claude", "", handler(`"type":"command","command":"'/p/tmt' __hook claude","timeout":3e0`), edited},
		{"timeout 3.00", "claude", "", handler(`"type":"command","command":"'/p/tmt' __hook claude","timeout":3.00`), edited},
		{"timeout as a string", "claude", "", handler(`"type":"command","command":"'/p/tmt' __hook claude","timeout":"3"`), edited},
		{"no timeout", "claude", "", handler(`"type":"command","command":"'/p/tmt' __hook claude"`), edited},
		{"extra handler member", "claude", "", handler(`"type":"command","command":"'/p/tmt' __hook claude","timeout":3,"async":true`), edited},
		{"launcher not quoted", "claude", "", handler(`"type":"command","command":"/p/tmt __hook claude","timeout":3`), edited},
		{"launcher not absolute", "claude", "", handler(`"type":"command","command":"'p/tmt' __hook claude","timeout":3`), edited},
		{"words after the driver", "claude", "", handler(`"type":"command","command":"'/p/tmt' __hook claude --x","timeout":3`), edited},
		{"another type", "claude", "", handler(`"type":"prompt","command":"'/p/tmt' __hook claude","timeout":3`), edited},
		{"agy with an extra member", "agy", "", `{"type":"command","command":"'/p/tmt' __hook agy","timeout":3,"name":"x"}`, edited},
		{"a repeated handler member", "claude", "", handler(`"type":"x","type":"command","command":"'/p/tmt' __hook claude","timeout":3`), invalid},
		{"a repeated outer member", "claude", "", `{"hooks":[],"hooks":[` + c + `]}`, invalid},
		{"grouped entry without hooks", "claude", "", `{"command":"'/p/tmt' __hook claude"}`, invalid},
		{"command null", "claude", "", handler(`"type":"command","command":null,"timeout":3`), invalid},
		// Every handler is read before the candidates are counted
		// (document.rs :171-190): the unparsable one decides.
		{"two owned handlers, then an unparsable one", "claude", "", `{"hooks":[` + c + `,` + c + `,{"command":5}]}`, invalid},
		{"two owned handlers, then a foreign one", "claude", "", `{"hooks":[` + c + `,` + c + `,{"command":"echo"}]}`, edited},
		{"only a foreign handler", "claude", "", handler(`"type":"command","command":"echo hi"`), absent},
		// A handler without a command is skipped, not invalid (document.rs :183).
		{"a handler without a command", "claude", "", handler(`"type":"prompt","prompt":"hi"`), absent},
		// agy without a matcher is not grouped: the outer entry has no command.
		{"agy in the grouped form", "agy", "", `{"hooks":[` + a + `]}`, absent},
	} {
		launcher, err := setupEntryLauncher([]byte(row.body), row.provider, row.matcher)
		got := absent
		switch {
		case errors.Is(err, editedSetupHook):
			got = edited
		case errors.Is(err, invalidSetupSettings):
			got = invalid
		case err != nil:
			got = err.Error()
		case launcher != "":
			got = owned
		}
		if got != row.want {
			t.Errorf("%s: %s, want %s as native", row.name, got, row.want)
		}
	}
	// The same order one level up (document.rs :147-153): every entry of the
	// event is read before two owned entries are an edited hook.
	entry := `{"hooks":[` + c + `]}`
	for _, row := range []struct {
		name, body string
		want       error
	}{
		{"two owned entries", `[` + entry + `,` + entry + `]`, editedSetupHook},
		{"two owned entries, then an unparsable one", `[` + entry + `,` + entry + `,{"hooks":5}]`, invalidSetupSettings},
		{"one owned entry and a foreign one", `[` + entry + `,{"hooks":[{"type":"command","command":"echo"}]}]`, nil},
	} {
		launcher, err := setupEventLauncher([]byte(row.body), "claude", "")
		if !errors.Is(err, row.want) || row.want == nil && (err != nil || launcher != "/p/tmt") {
			t.Errorf("event with %s: %q, %v, want %v as native", row.name, launcher, err, row.want)
		}
	}
}
