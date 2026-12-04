package cli

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
)

func TestGuidedSetupAppliedJSONOutcomeOrder(t *testing.T) {
	plan := guidedExtensionPlan{
		{product: "ops", selected: true}, {product: "remote", selected: true},
		{product: "colab", selected: true}, {product: "digest", selected: true},
	}
	installed := orderedCompleteObject{
		{"extension", "ops"}, {"installed", true}, {"changed", true}, {"version", "1.2.3"},
		{"executable", "/private/ops"},
		{"skills", orderedCompleteObject{{"status", "current"}, {"available", []string{"ops"}}}},
		{"retiredSquadHint", "fixture hint"},
	}
	failure := bindingFailure("EXTENSION_INSTALL_FAILED", "fixture refuses before activation", 1)
	failure.Suggestion = "Keep the installed prefix."
	outcomes := map[string]guidedSetupProductOutcome{
		"ops": {payload: installed}, "remote": {failure: failure},
		"digest": {payload: guidedSetupOutcomePayload("digest", false, "current")},
	}
	report, status, err := guidedSetupAppliedDocument(install.GuidedSetupHooks{}, plan, guidedSetupAgentOutcome{
		skipped: []string{"/private/tmt-inbox", "/private/tmt"},
		errors:  []guidedSetupError{{Code: "SETUP_ERROR", Message: "first"}, {Code: "SETUP_ERROR", Message: "second"}},
	}, outcomes, []extensionAction{{"setup", "use", []string{"tmt", "setup"}, "Set up agents and optional features"}})
	if err != nil || status != 1 {
		t.Fatalf("partial setup: status=%d error=%v", status, err)
	}
	if installed.get("selected") != nil || installed.get("status") != nil {
		t.Fatal("projection mutated the supplied installation payload")
	}
	assertGuidedJSON(t, report, `{
  "detectedProviders":[],"integrations":[],"agents":[],"plan":[],"kept":[],
  "applied":true,"skipped":["/private/tmt-inbox","/private/tmt"],
  "extensions":[
    {"extension":"ops","installed":true,"changed":true,"version":"1.2.3","executable":"/private/ops","skills":{"status":"current","available":["ops"]},"retiredSquadHint":"fixture hint","selected":true,"status":"installed"},
    {"extension":"remote","selected":true,"status":"failed","error":{"code":"EXTENSION_INSTALL_FAILED","message":"fixture refuses before activation","suggestion":"Keep the installed prefix."},"retry":"tmt setup --yes"},
    {"extension":"colab","selected":true,"status":"skipped","reason":"Remote is not ready; Colab needs Remote. Rerun: tmt setup --yes"},
    {"extension":"digest","installed":true,"changed":false,"skills":{"status":"current"},"selected":true,"status":"current"}
  ],
  "guidance":{"actions":[{"id":"setup","kind":"use","argv":["tmt","setup"],"description":"Set up agents and optional features"}]},
  "agentErrors":[{"code":"SETUP_ERROR","message":"first"},{"code":"SETUP_ERROR","message":"second"}],
  "error":{"code":"SETUP_INCOMPLETE","message":"Some setup items need attention. Completed items were kept. Rerun: tmt setup --yes"}
}`)
}

func TestGuidedSetupAppliedJSONSelectionAndStatus(t *testing.T) {
	for _, tc := range []struct {
		name       string
		ops        int
		remote     int
		warning    bool
		omitDigest bool
		wantStatus int
		wantRows   []string
	}{
		{name: "success", wantRows: []string{"installed", "current", "installed", "installed"}},
		{name: "ordinary-independent-failure", ops: 1, wantStatus: 1,
			wantRows: []string{"failed", "current", "installed", "installed"}},
		{name: "successful-remote-with-warning", warning: true, wantStatus: 1,
			wantRows: []string{"installed", "needs_attention", "installed", "installed"}},
		{name: "interruption-before-colab", remote: 130, omitDigest: true, wantStatus: 130,
			wantRows: []string{"installed", "interrupted", "skipped", "not_selected"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := guidedExtensionPlan{
				{product: "ops", selected: true}, {product: "remote", selected: true},
				{product: "colab", selected: true}, {product: "digest", selected: !tc.omitDigest},
			}
			outcomes := make(map[string]guidedSetupProductOutcome)
			for _, row := range plan {
				outcomes[row.product] = guidedSetupProductOutcome{payload: guidedSetupOutcomePayload(row.product, row.product != "remote", "current")}
			}
			if tc.ops != 0 {
				outcomes["ops"] = guidedSetupProductOutcome{failure: bindingFailure("EXTENSION_INSTALL_FAILED", "ops failed", tc.ops)}
			}
			if tc.remote != 0 {
				outcomes["remote"] = guidedSetupProductOutcome{failure: bindingFailure("EXTENSION_INSTALL_FAILED", "interrupted before activation", tc.remote)}
			}
			if tc.warning {
				outcomes["remote"] = guidedSetupProductOutcome{payload: guidedSetupOutcomePayload("remote", true, "warning")}
			}
			report, status, err := guidedSetupAppliedDocument(install.GuidedSetupHooks{}, plan, guidedSetupAgentOutcome{}, outcomes, nil)
			if err != nil || status != tc.wantStatus || (report.Error != nil) != (status != 0) {
				t.Fatalf("status=%d report=%+v error=%v", status, report, err)
			}
			wire, err := json.Marshal(report.Extensions)
			if err != nil {
				t.Fatal(err)
			}
			var rows []struct {
				Status string `json:"status"`
			}
			if err := json.Unmarshal(wire, &rows); err != nil {
				t.Fatal(err)
			}
			var statuses []string
			for _, row := range rows {
				statuses = append(statuses, row.Status)
			}
			if !reflect.DeepEqual(statuses, tc.wantRows) {
				t.Fatalf("statuses=%v want=%v", statuses, tc.wantRows)
			}
			if status == 130 {
				assertGuidedJSON(t, report.Extensions[2:], `[
  {"extension":"colab","selected":true,"status":"skipped","reason":"Setup was interrupted. Rerun: tmt setup --yes"},
  {"extension":"digest","selected":false,"status":"not_selected"}
]`)
			}
		})
	}
}

func TestGuidedSetupAppliedJSONUsesFrozenFailures(t *testing.T) {
	planned := bindingFailure("EXTENSION_INSTALLATION_INVALID", "frozen refusal", 1)
	planned.Suggestion = "not passed through a frozen plan rejection"
	extensions := guidedExtensionPlan{{product: "ops", selected: true, failure: planned}}
	outcomes := map[string]guidedSetupProductOutcome{
		"ops": {payload: guidedSetupOutcomePayload("ops", true, "current")},
	}
	report, status, err := guidedSetupAppliedDocument(install.GuidedSetupHooks{}, extensions, guidedSetupAgentOutcome{}, outcomes, nil)
	if err != nil || status != 1 {
		t.Fatalf("planned refusal: status=%d error=%v", status, err)
	}
	assertGuidedJSON(t, report.Extensions, `[
  {"extension":"ops","selected":true,"status":"failed","error":{"code":"EXTENSION_INSTALLATION_INVALID","message":"frozen refusal"},"retry":"tmt setup --yes"}
]`)

	extensions[0].failure = nil
	if _, _, err := guidedSetupAppliedDocument(install.GuidedSetupHooks{}, extensions, guidedSetupAgentOutcome{}, nil, nil); err == nil {
		t.Fatal("missing selected product outcome was accepted")
	}
	report, status, err = guidedSetupAppliedDocument(install.GuidedSetupHooks{}, nil, guidedSetupAgentOutcome{
		errors: []guidedSetupError{{Code: "SETUP_ERROR", Message: "agent failure"}},
	}, nil, nil)
	if err != nil || status != 1 || report.Error == nil {
		t.Fatalf("agent-only failure: status=%d report=%+v error=%v", status, report, err)
	}
}

func guidedSetupOutcomePayload(product string, changed bool, skillStatus string) orderedCompleteObject {
	return orderedCompleteObject{
		{"extension", product}, {"installed", true}, {"changed", changed},
		{"skills", orderedCompleteObject{{"status", skillStatus}}},
	}
}

func TestGuidedSetupOnlyResolvesAdmittedProducts(t *testing.T) {
	plan := guidedExtensionPlan{
		{product: "ops", selected: true, failure: bindingFailure("EXTENSION_INSTALLATION_INVALID", "already refused", 1)},
		{product: "remote", selected: true},
		{product: "colab", selected: true},
		{product: "digest"},
	}
	var calls, notices []string
	report, status, err := collectGuidedSetupApplied(install.GuidedSetupHooks{}, plan, guidedSetupAgentOutcome{}, nil,
		func(product string) guidedSetupProductOutcome {
			calls = append(calls, product)
			return guidedSetupProductOutcome{failure: bindingFailure("EXTENSION_INSTALL_FAILED", "cancelled", 130)}
		},
		func(product, status, _ string, _ guidedSetupProductOutcome) error {
			notices = append(notices, product+":"+status)
			return nil
		})
	if err != nil || status != 130 || report.Error == nil || report.ready != 0 ||
		!reflect.DeepEqual(calls, []string{"remote"}) ||
		!reflect.DeepEqual(notices, []string{"ops:failed", "remote:interrupted", "colab:skipped"}) {
		t.Fatalf("calls=%v notices=%v status=%d report=%+v error=%v", calls, notices, status, report, err)
	}
}
