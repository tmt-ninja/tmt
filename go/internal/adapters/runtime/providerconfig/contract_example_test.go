package providerconfig

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestContractExampleMatchesReaderAndJSON(t *testing.T) {
	doc, err := os.ReadFile("../../../../../contracts/extension-api.md")
	if err != nil {
		t.Fatal(err)
	}
	section := contractSection(t, string(doc), "## Provider launch configuration")
	tomlExample := singleFencedBlock(t, section, "toml")
	jsonExample := singleFencedBlock(t, section, "json")

	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	if err := os.WriteFile(path, []byte(tomlExample), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, failure := Read(dir)
	if failure != nil {
		t.Fatalf("contract example failed Read: %v", failure)
	}
	if !cfg.Present() {
		t.Fatalf("contract example should mark Config.Present() true")
	}

	// Command override: bare name takes executable, empty args take tail.
	execName, args, fromFile := cfg.ApplyCommand("agy", "agy", nil)
	wantExec := "/opt/example/agy"
	wantArgs := []string{"--model", "example-model"}
	if !fromFile || execName != wantExec || !slices.Equal(args, wantArgs) {
		t.Fatalf("ApplyCommand(bare, nil) = (%q, %q, %v); want (%q, %q, true)",
			execName, args, fromFile, wantExec, wantArgs)
	}
	// Explicit path keeps that path while taking configured args.
	execName, args, fromFile = cfg.ApplyCommand("agy", "/custom/agy", nil)
	if !fromFile || execName != "/custom/agy" || !slices.Equal(args, wantArgs) {
		t.Fatalf("ApplyCommand(path, nil) = (%q, %q, %v); want (/custom/agy, %q, true)",
			execName, args, fromFile, wantArgs)
	}
	// Nonempty CLI args replace configured tail as a unit.
	execName, args, fromFile = cfg.ApplyCommand("agy", "agy", []string{"--own"})
	if !fromFile || execName != wantExec || !slices.Equal(args, []string{"--own"}) {
		t.Fatalf("ApplyCommand(bare, own) = (%q, %q, %v); want (%q, [--own], true)",
			execName, args, fromFile, wantExec)
	}

	// Environment override: sorted KEY=VALUE including empty value.
	wantEnv := []string{"EXAMPLE_EMPTY=", "EXAMPLE_LIMIT=500000"}
	if gotEnv := cfg.ChildEnvironment("agy"); !slices.Equal(gotEnv, wantEnv) {
		t.Fatalf("ChildEnvironment(agy) = %q; want %q", gotEnv, wantEnv)
	}

	// JSON example: additive path field and matching agy Defaults entry.
	var shown struct {
		Path      string     `json:"path"`
		Providers []Defaults `json:"providers"`
	}
	if err := json.Unmarshal([]byte(jsonExample), &shown); err != nil {
		t.Fatalf("contract JSON example invalid: %v", err)
	}
	if !strings.HasSuffix(shown.Path, "/"+FileName) {
		t.Fatalf("contract JSON path = %q; want suffix /%s", shown.Path, FileName)
	}
	if len(shown.Providers) != 1 || shown.Providers[0].Provider != "agy" {
		t.Fatalf("contract JSON providers = %+v; want single agy entry", shown.Providers)
	}
	var gotAgy Defaults
	for _, entry := range cfg.Show() {
		if entry.Provider == "agy" {
			gotAgy = entry
		}
	}
	if !reflect.DeepEqual(gotAgy, shown.Providers[0]) {
		t.Fatalf("Show()[agy] = %+v\ncontract JSON  = %+v", gotAgy, shown.Providers[0])
	}

	// Mutating the extracted example to break a rule must be rejected by Read.
	for _, tc := range []struct {
		name   string
		mutate func(string) string
		want   string
	}{
		{"unknown provider", func(s string) string { return strings.Replace(s, "[agy]", "[bogus]", 1) }, "unknown provider"},
		{"reserved env", func(s string) string { return strings.Replace(s, "EXAMPLE_LIMIT =", "TMT_HOME =", 1) }, "invalid or reserved environment variable"},
		{"dash executable", func(s string) string { return strings.Replace(s, `"/opt/example/agy"`, `"-agy"`, 1) }, "invalid command executable"},
		{"non-string env", func(s string) string { return strings.Replace(s, `"500000"`, `500000`, 1) }, "environment values must be strings without NUL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := tc.mutate(tomlExample)
			if bad == tomlExample {
				t.Fatalf("mutation %q did not change the example", tc.name)
			}
			badDir := t.TempDir()
			if err := os.WriteFile(filepath.Join(badDir, FileName), []byte(bad), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, failure := Read(badDir); failure == nil || !strings.Contains(failure.Reason, tc.want) {
				t.Fatalf("mutated example %q: got %v; want reason %q", tc.name, failure, tc.want)
			}
		})
	}
}

func contractSection(t *testing.T, doc, heading string) string {
	t.Helper()
	start := strings.Index(doc, "\n"+heading+"\n")
	if start < 0 {
		t.Fatalf("heading %q not found in contract", heading)
	}
	body := doc[start+len("\n"+heading+"\n"):]
	if end := strings.Index(body, "\n## "); end >= 0 {
		body = body[:end]
	}
	return body
}

func singleFencedBlock(t *testing.T, section, lang string) string {
	t.Helper()
	open := "```" + lang + "\n"
	first := strings.Index(section, open)
	if first < 0 {
		t.Fatalf("no ```%s block in contract section", lang)
	}
	if strings.Contains(section[first+len(open):], open) {
		t.Fatalf("expected exactly one ```%s block in contract section", lang)
	}
	rest := section[first+len(open):]
	closeIdx := strings.Index(rest, "\n```")
	if closeIdx < 0 {
		t.Fatalf("unterminated ```%s block in contract section", lang)
	}
	return rest[:closeIdx+1]
}
