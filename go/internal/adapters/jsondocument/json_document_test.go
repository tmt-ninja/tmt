package jsondocument

import "testing"

// Native tmt-adapters json_document.rs normalize_numbers, as JSON.parse and
// JSON.stringify treat a number.
func TestNormalizeFollowsJavaScriptNumbers(t *testing.T) {
	for input, want := range map[string]string{
		`1`:                    `1`,
		`1.0`:                  `1`,
		`1e3`:                  `1000`,
		`4.2e1`:                `42`,
		`-0`:                   `0`,
		`-3.0`:                 `-3`,
		`1.5`:                  `1.5`,
		`1e400`:                `null`,
		`-1e400`:               `null`,
		`9007199254740993`:     `9007199254740992`,
		`18446744073709551616`: `18446744073709552000`,
		`"1.0"`:                `"1.0"`,
		`{"version":1.0,"capturedAtMs":1e3,"name":"1e3","nested":[2.0,{"pid":4.2e1}],"dup":1.0,"dup":2}`: `{"version":1,"capturedAtMs":1000,"name":"1e3","nested":[2,{"pid":42}],"dup":1,"dup":2}`,
		` [ true , null , 0.5 ] `: `[true,null,0.5]`,
	} {
		got, err := Normalize([]byte(input))
		if err != nil || string(got) != want {
			t.Errorf("Normalize(%s) = %s, %v; want %s", input, got, err, want)
		}
	}
	for _, invalid := range []string{``, `{`, `{"a":1}{"b":2}`, `1 2`, `01`, `{"a":}`, `nul`,
		`{"a":1}!`, `true tru`, `[1]]`, `{"a":1},`, `1.0x`, "{\"a\":1}\x00"} {
		if got, err := Normalize([]byte(invalid)); err == nil {
			t.Errorf("Normalize(%q) = %s, want an error", invalid, got)
		}
	}
}
