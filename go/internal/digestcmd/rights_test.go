package digestcmd

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

const (
	rightsWorker = "10000000-0000-4000-8000-000000000001"
	rightsLead   = "20000000-0000-4000-8000-000000000001"
	rightsOther  = "30000000-0000-4000-8000-000000000001"
	rightsPM     = "50000000-0000-4000-8000-000000000001"
	rightsUser   = "40000000-0000-4000-8000-000000000001"
)

// The member itself, a lead of its squad, any agent with a lead's rights and
// the user may change a digest.
func TestDigestRightsAreTheMemberLeadsAndTheUser(t *testing.T) {
	for _, test := range []struct{ name, caller, code string }{
		{"the member", rightsWorker, ""},
		{"its lead", rightsLead, ""},
		{"the user", rightsUser, ""},
		{"a terminal without an agent", "IDENTITY_REQUIRED", ""},
		{"an agent with a lead's rights in no squad", rightsPM, ""},
		{"another agent", rightsOther, "DIGEST_PERMISSION_DENIED"},
		{"an unclear caller", "CALLER_IDENTITY_AMBIGUOUS", "CALLER_IDENTITY_AMBIGUOUS"},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := coreClient{program: "/fake-core", run: func(request invoke.Request, _ func() bool) (*invoke.Output, *invoke.Error) {
				answer, status := "", 0
				switch input := string(request.Input); {
				case slices.Equal(request.Args, []string{"identity", "show", "--json"}):
					answer = `{"identity":{"id":"` + test.caller + `"}}`
					if !strings.Contains(test.caller, "-") {
						answer, status = `{"error":{"code":"`+test.caller+`","message":"no caller"}}`, 1
					}
				case strings.Contains(input, `"user.identity"`):
					answer = `{"identityId":"` + rightsUser + `"}`
				case strings.Contains(input, `"board.rooms"`):
					answer = `{"rooms":[{"id":"r1","name":"squad-one","memberIds":["` + rightsWorker + `","` + rightsLead + `"]},` +
						`{"id":"r2","name":"squad-two","memberIds":["` + rightsOther + `"]},{"id":"r3","name":"chat","memberIds":["` + rightsWorker + `"]}]}`
				case strings.Contains(input, `"rooms.roster"`) && strings.Contains(input, `"r1"`):
					answer = `{"members":[{"id":"` + rightsWorker + `","name":"worker","metadata":{}},` +
						`{"id":"` + rightsLead + `","name":"boss","metadata":{"squad.one.lead.marker":"true"}}]}`
				case strings.Contains(input, `"orchestration.read"`):
					answer = `{"leads":[{"identityId":"` + rightsPM + `","name":"pm","retired":false},{"identityId":"` + rightsOther + `","name":null,"retired":true}]}`
				default:
					t.Fatalf("unexpected Core call %q %s", request.Args, input)
				}
				return &invoke.Output{Status: invoke.ExitStatus{Code: status}, Stdout: []byte(answer)}, nil
			}}
			_, failure := client.admit(context.Background(), rightsWorker, "worker")
			if (failure == nil) != (test.code == "") || failure != nil && failure.Code != test.code {
				t.Fatalf("failure = %+v, want code %q", failure, test.code)
			}
			if test.code == "DIGEST_PERMISSION_DENIED" && !strings.Contains(failure.Message, "worker itself, its lead boss, another agent with a lead's rights or the user") {
				t.Fatalf("message = %q", failure.Message)
			}
		})
	}
}

func TestDigestTextSaysWhatThePersonNeeds(t *testing.T) {
	plain := clistyle.Terminal{}
	for _, test := range []struct {
		name  string
		write func([]byte, clistyle.Terminal) (string, *operationError)
		data  string
		want  []string
	}{
		{"status", statusText, `{"global":{"enabled":true,"default":"auto"},"members":[
			{"name":"worker","settingSource":"member","settingValue":"5m","heldCount":2,"timeToSendMs":61000,"delivery":{"state":"ok"}},
			{"name":"idle","settingSource":"default","settingValue":"default","heldCount":null,"delivery":{"state":"unknown"}}]}`,
			[]string{"Digest is on (default: auto)", "worker", "every 5m", "2 held", "sends in 61s", "auto (default)", "unknown"}},
		{"status off", statusText, `{"global":{"enabled":false,"default":"auto"},"members":[]}`, []string{"Digest is off for everyone", "No agents yet."}},
		{"decisions", decisionsText, `{"since":"24h","decisions":[{"atMs":1000,"identityId":"x","name":"worker","rule":"not_due","heldCount":1,"outcome":null}]}`,
			[]string{"last 24h", "worker", "1 held", "not due", "not sent"}},
		{"no decisions", decisionsText, `{"since":"7d","decisions":[]}`, []string{"Nothing was recorded in this time."}},
		{"report", reportText, `{"since":"24h","members":[{"id":"x","name":"worker","messages":4,"actual":{"deliveries":1},"turnsSaved":3}],"total":{"messages":4,"actual":{"deliveries":1},"turnsSaved":3}}`,
			[]string{"4 messages", "1 deliveries", "up to 3 turns saved", "total"}},
	} {
		text, failure := test.write([]byte(test.data), plain)
		if failure != nil {
			t.Fatalf("%s: %+v", test.name, failure)
		}
		for _, want := range test.want {
			if !strings.Contains(text, want) {
				t.Errorf("%s: missing %q in %q", test.name, want, text)
			}
		}
	}
}
