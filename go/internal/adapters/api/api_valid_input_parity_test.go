package api

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// validInputCase is one minimal valid input for an operation, taken from
// native api/*.rs decoders. {ada}, {bob} and {id} are filled per runtime;
// identity names the envelope's originator for attributed writes.
type validInputCase struct {
	operation, input, identity string
}

// validInputCases is batch 1 of the valid-input audit: operations without a
// TypeScript test and without a paired byte test, that need no live host.
// Cases run in order on one world, so later reads see earlier writes.
var validInputCases = []validInputCase{
	{"tick.status", `{}`, ""},
	{"consumption.limits", `{}`, ""},
	{"drivers.models", `{}`, ""},
	{"user.identity", `{}`, ""},
	{"user.person", `{}`, ""},
	{"consumption.retired", `{"fromMs":0}`, ""},
	{"digest.policy.show", `{"identities":["{ada}"]}`, ""},
	{"digest.stats.show", `{"identities":["{ada}","{bob}"]}`, ""},
	{"digest.checklist.dueNow", `{"identityId":"{ada}"}`, ""},
	{"digest.checklist.read", `{"identityId":"{ada}"}`, ""},
	{"digest.checklist.read", `{"identityId":"{ada}","checklistId":"{id}","limit":1,"after":0}`, ""},
	{"digest.policy.set", `{"identityId":"{ada}","ownerIdentityId":"{bob}","setterIdentityId":"{bob}","expectedRevision":0,"untilMs":{until}}`, ""},
	{"digest.policy.show", `{"identities":["{ada}"]}`, ""},
	{"digest.policy.clear", `{"identityId":"{ada}","ownerIdentityId":"{bob}","setterIdentityId":"{bob}","expectedRevision":1}`, ""},
	{"digest.receiving.sync", `{"expectedRevision":0,"enabled":true,"defaultReceiving":{"mode":"direct"},"members":[{"identityId":"{ada}","receiving":{"mode":"batch","intervalMs":60000}}]}`, ""},
	{"extensions.uses", `{"extension":"ops","feature":"board"}`, ""},
	{"identityHooks.register", `{"consumer":"audit","identityId":"{ada}","reference":"ref-1"}`, ""},
	{"identityHooks.pending", `{"consumer":"audit","limit":8}`, ""},
	{"identityHooks.attempt", `{"consumer":"audit","identityId":"{ada}","reference":"ref-1"}`, ""},
	{"identityHooks.ack", `{"consumer":"audit","identityId":"{ada}","reference":"ref-1"}`, ""},
	{"identityHooks.pending", `{"consumer":"audit","limit":8}`, ""},
	{"skills.list", `{"identityId":"{ada}"}`, ""},
	{"forms.list", `{}`, ""},
	{"forms.list", `{"identityId":"{ada}"}`, ""},
	{"forms.answer", `{"formId":"{id}","answer":{"decision":"allow"}}`, ""},
	{"dispatch.show", `{"operationId":"{id}"}`, ""},
	{"rooms.roster", `{"room":"general"}`, ""},
	{"rooms.retire", `{"roomId":"{id}","expectedRevision":1}`, "{ada}"},
	{"references.resolve", `{"identityIds":["{ada}","{id}"],"roomIds":["{id}"]}`, ""},
	{"notes.read", `{"identityId":"{ada}"}`, ""},
	{"requests.sendNow", `{"requestId":"req_{id}"}`, "{ada}"},
	{"requests.ack", `{"items":[{"requestId":"req_{id}","revision":1}]}`, "{ada}"},
	{"keptReplies.remove", `{"key":"req_{id}"}`, ""},
	{"identity.meta.apply", `{"identityId":"{ada}","changes":[{"key":"team","expect":"absent","then":{"set":"go"}}]}`, ""},
	{"identity.rename", `{"identityId":"{bob}","expectedName":"Bob","name":"Robert"}`, ""},
	{"references.resolve", `{"identityIds":["{bob}"]}`, ""},
}

// TestAPIValidInputAnswersMatchNativeBytes sends each batch-1 valid input to
// both runtimes on the same seeded world and compares the answer bytes, exit
// code and stderr, and the rows each case changes. Only ids, times and the
// state root are normalized.
func TestAPIValidInputAnswersMatchNativeBytes(t *testing.T) {
	unknown := randomUUID(t)
	until := time.Now().Add(time.Hour).UnixMilli()
	clock := regexp.MustCompile(`("[a-zA-Z]*(Ms|At)"|"[a-z_]*_(ms|at)"):-?\d+`)
	isoTime := regexp.MustCompile(`"\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?Z"`)
	// rootsStamp hashes the skill roots, which sit under each world's root.
	rootsStamp := regexp.MustCompile(`"rootsStamp":"[0-9a-f]{64}"`)
	answers := map[string][]string{}
	forEachAPIRuntime(t, func(t *testing.T, w *apiWorld) {
		ada, bob := w.identity("Ada"), w.identity("Bob")
		// user.identity creates the person identity with a fresh id.
		var person struct{ IdentityID string }
		user := w.api("user.identity", map[string]any{})
		if user.status != 0 || json.Unmarshal(user.stdout, &person) != nil || person.IdentityID == "" {
			t.Fatalf("user.identity = %s", user.stdout)
		}
		normalize := func(text string) string {
			text = strings.NewReplacer(w.root, "<root>", ada, "<ada>", bob, "<bob>", person.IdentityID, "<user>",
				unknown, "<id>").Replace(text)
			text = rootsStamp.ReplaceAllString(isoTime.ReplaceAllString(text, `"<time>"`), `"rootsStamp":"<stamp>"`)
			return clock.ReplaceAllString(text, `$1:0`)
		}
		fill := strings.NewReplacer("{ada}", ada, "{bob}", bob, "{id}", unknown, "{until}", fmt.Sprint(until))
		var got []string
		for _, c := range validInputCases {
			envelope := `{"version":1,"operation":"` + c.operation + `","input":` + fill.Replace(c.input)
			if c.identity != "" {
				envelope += `,"identity":"` + fill.Replace(c.identity) + `"`
			}
			before := w.everyTable()
			res := w.runCli([]byte(envelope+"}"), "api")
			after := w.everyTable()
			if strings.Contains(string(res.Stdout), `"API_INPUT_INVALID"`) {
				t.Errorf("%s %s: the valid input was refused: %s", w.rt.name, c.operation, res.Stdout)
			}
			got = append(got, fmt.Sprintf("%s %s\n  answer: %s|%s|%d\n  rows: %s", c.operation, c.input,
				normalize(strings.TrimSpace(string(res.Stdout))), normalize(string(res.Stderr)), res.ExitCode,
				normalize(changedRows(t, before, after))))
		}
		answers[w.rt.name] = got
	})
	native, ok := answers["native"]
	if !ok {
		return
	}
	for i, goAnswer := range answers["go"] {
		if goAnswer != native[i] {
			t.Errorf("valid input differs\n    go: %s\nnative: %s", goAnswer, native[i])
		}
	}
}

// changedRows lists, per table in name order, the rows that differ between
// two everyTable reads, as sorted JSON.
func changedRows(t *testing.T, before, after map[string][]map[string]any) string {
	t.Helper()
	encode := func(rows []map[string]any) []string {
		out := make([]string, 0, len(rows))
		for _, row := range rows {
			data, err := json.Marshal(row)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, string(data))
		}
		slices.Sort(out)
		return out
	}
	var parts []string
	for _, table := range slices.Sorted(maps.Keys(after)) {
		old, now := encode(before[table]), encode(after[table])
		var removed, added []string
		for _, row := range old {
			if !slices.Contains(now, row) {
				removed = append(removed, row)
			}
		}
		for _, row := range now {
			if !slices.Contains(old, row) {
				added = append(added, row)
			}
		}
		if len(removed)+len(added) != 0 {
			parts = append(parts, fmt.Sprintf("%s -%v +%v", table, removed, added))
		}
	}
	return strings.Join(parts, "; ")
}
