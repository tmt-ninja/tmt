package install

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

const fixtureNativePRPull = ` {
	"number":234,"state":"open",
	"base":{"repo":{"id":1118285740}},
	"head":{"repo":{"id":1118285740,"full_name":"tmt-ninja/tmt"},"sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
	"labels":[{"name":"rc-build","id":19},{"name":"ordinary","id":20}]
} `

const fixtureNativePREnabled = `{"label":{"name":"rc-build"},"id":6202,"event":"labeled","created_at":"2026-10-06T15:00:00Z"}`
const fixtureNativePRDisabled = `{"label":{"name":"rc-build"},"id":6201,"event":"unlabeled","created_at":"2026-10-06T14:00:00Z"}`

func TestNativePRInitialObservationUsesExactRoutesAndOriginalBytes(t *testing.T) {
	deadline := time.Now().Add(time.Minute)
	pull := []byte(fixtureNativePRPull)
	timeline := []byte("[" + fixtureNativePREnabled + "," + fixtureNativePRDisabled + "]")
	routes := []string{"/pulls/234", "/issues/234/timeline?per_page=100&page=1"}
	expectedLimit := nativePRMetadataLimit
	calls := 0
	api := newNativePRMetadataReader(func(ctx context.Context, url, accept string, limit int) ([]byte, string, error) {
		requestDeadline, hasDeadline := ctx.Deadline()
		if calls >= len(routes) || url != nativePRAPIRoot+routes[calls] ||
			accept != "application/vnd.github+json" || !hasDeadline || !requestDeadline.Equal(deadline) ||
			limit != expectedLimit {
			t.Fatalf("unexpected metadata observation %d: %q %q limit=%d deadline=%v", calls, url, accept, limit, requestDeadline)
		}
		body := [][]byte{pull, timeline}[calls]
		calls++
		expectedLimit -= len(body)
		return body, "", nil
	}, deadline)
	got, err := readNativePRInitialObservation(t.Context(), api, 234)
	wantEpoch := nativePREligibility{
		Label: "rc-build", LabelID: 19, EnabledEventID: 6202,
		EnabledAtMS: uint64(time.Date(2026, 10, 6, 15, 0, 0, 0, time.UTC).UnixMilli()),
	}
	if err != nil || calls != 2 || got.head != strings.Repeat("a", 40) || got.epoch != wantEpoch ||
		!bytes.Equal(got.pull, pull) || !bytes.Equal(got.timeline, timeline) {
		t.Fatalf("initial observation = %+v, %v, %d calls", got, err, calls)
	}
	pull[0], timeline[0] = 'x', 'x'
	if string(got.pull) != fixtureNativePRPull || string(got.timeline) != "["+fixtureNativePREnabled+","+fixtureNativePRDisabled+"]" {
		t.Fatal("recorded evidence aliases response buffers")
	}
}

func TestNativePRInitialObservationRefusalOrder(t *testing.T) {
	const ineligible = "PR is closed, disabled, ineligible or outside the official repository."
	const ambiguous = "PR eligibility timeline is missing, ambiguous or inconsistent."
	const timestamp = "Eligibility timestamp must be canonical UTC seconds."
	for _, test := range []struct {
		name, pull, timeline, want string
		calls                      int
	}{
		{"closed before timeline", strings.Replace(fixtureNativePRPull, `"open"`, `"closed"`, 1), "", ineligible, 1},
		{"wrong PR", strings.Replace(fixtureNativePRPull, "234", "235", 1), "", ineligible, 1},
		{"fork", strings.Replace(fixtureNativePRPull, `"full_name":"tmt-ninja/tmt"`, `"full_name":"fork/tmt"`, 1), "", ineligible, 1},
		{"foreign base", strings.Replace(fixtureNativePRPull, "1118285740", "100", 1), "", ineligible, 1},
		{"disabled", strings.Replace(fixtureNativePRPull, "rc-build", "other", 1), "", ineligible, 1},
		{"duplicate opt-in labels", strings.Replace(fixtureNativePRPull, "ordinary", "rc-build", 1), "", ineligible, 1},
		{"unknown head", strings.Replace(fixtureNativePRPull, strings.Repeat("a", 40), strings.Repeat("A", 40), 1), "", "PR head identity is unknown.", 1},
		{"head has wrong type", strings.Replace(fixtureNativePRPull, `"sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"`, `"sha":false`, 1), "", errInvalidNativePRAPIText.Error(), 1},
		{"label ID above safe maximum", strings.Replace(fixtureNativePRPull, `"id":19`, `"id":9007199254740992`, 1), "[]", errInvalidNativePRAPIIdentity.Error(), 2},
		{"missing transitions", fixtureNativePRPull, "[]", ambiguous, 2},
		{"duplicate event", fixtureNativePRPull, "[" + fixtureNativePREnabled + "," + fixtureNativePREnabled + "]", ambiguous, 2},
		{"tied latest transition", fixtureNativePRPull, "[" + fixtureNativePREnabled + "," + strings.Replace(fixtureNativePRDisabled, "14:00:00", "15:00:00", 1) + "]", ambiguous, 2},
		{"removed eligibility", fixtureNativePRPull, "[" + fixtureNativePRDisabled + "]", ambiguous, 2},
		{"UTC offset", fixtureNativePRPull, "[" + strings.Replace(fixtureNativePREnabled, "00Z", "00+00:00", 1) + "]", ambiguous, 2},
		{"invalid calendar date", fixtureNativePRPull, "[" + strings.Replace(fixtureNativePREnabled, "10-06", "02-30", 1) + "]", timestamp, 2},
		{"too many events", fixtureNativePRPull, "[" + strings.Repeat("{},", 100) + "{}]", ambiguous, 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			api := newNativePRMetadataReader(func(_ context.Context, _, _ string, _ int) ([]byte, string, error) {
				calls++
				switch calls {
				case 1:
					return []byte(test.pull), "", nil
				case 2:
					return []byte(test.timeline), "", nil
				default:
					t.Fatal("unexpected additional request")
					return nil, "", nil
				}
			}, time.Now().Add(time.Minute))
			got, err := readNativePRInitialObservation(t.Context(), api, 234)
			if err == nil || err.Error() != test.want || calls != test.calls || got.head != "" || got.pull != nil || got.timeline != nil {
				t.Fatalf("refusal = %+v, %v, %d calls, want nil evidence, %q, %d", got, err, calls, test.want, test.calls)
			}
		})
	}
}

func TestNativePRMetadataLimits(t *testing.T) {
	const limit = "PR candidate metadata discovery exceeds its bound."
	t.Run("request count", func(t *testing.T) {
		calls := 0
		api := newNativePRMetadataReader(func(_ context.Context, _, _ string, _ int) ([]byte, string, error) {
			calls++
			return []byte("{}"), "", nil
		}, time.Now().Add(time.Minute))
		for range 32 {
			if _, err := api.metadata(t.Context(), "pulls/234"); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := api.metadata(t.Context(), "pulls/234"); err == nil || err.Error() != limit || calls != 32 {
			t.Fatalf("request cap: %v after %d calls", err, calls)
		}
	})
	t.Run("cumulative byte bound", func(t *testing.T) {
		calls := 0
		body := append([]byte("{}"), bytes.Repeat([]byte(" "), nativePRMetadataLimit/2-2)...)
		api := newNativePRMetadataReader(func(_ context.Context, _, _ string, maximum int) ([]byte, string, error) {
			if maximum != nativePRMetadataLimit-calls*len(body) {
				t.Fatalf("GET limit = %d", maximum)
			}
			calls++
			return body, "", nil
		}, time.Now().Add(time.Minute))
		for range 2 {
			if _, err := api.metadata(t.Context(), "pulls/234"); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := api.metadata(t.Context(), "pulls/234"); err == nil || err.Error() != limit || calls != 2 {
			t.Fatalf("byte cap: %v after %d calls", err, calls)
		}
	})
	t.Run("deadline before GET", func(t *testing.T) {
		api := newNativePRMetadataReader(func(_ context.Context, _, _ string, _ int) ([]byte, string, error) {
			t.Fatal("expired observation reached the transport")
			return nil, "", nil
		}, time.Now().Add(-time.Second))
		if _, err := api.metadata(t.Context(), "pulls/234"); err == nil || err.Error() != limit {
			t.Fatalf("deadline refusal: %v", err)
		}
	})
	for _, test := range []struct {
		name, body, link, want string
		getErr                 error
	}{
		{name: "no pagination", body: "not JSON", link: "next page", want: "PR candidate metadata inventory is incomplete."},
		{name: "oversized response", body: strings.Repeat(" ", nativePRMetadataLimit+1), want: "PR candidate metadata exceeds its byte bound."},
		{name: "duplicate nested key", body: `{"item":{"id":1,"id":2}}`, want: errInvalidNativePRJSON.Error()},
		{name: "trailing document", body: "{} []", want: errInvalidNativePRJSON.Error()},
		{name: "transport error without retry", getErr: errors.New("fixture transport refusal"), want: "fixture transport refusal"},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			api := newNativePRMetadataReader(func(_ context.Context, _, _ string, _ int) ([]byte, string, error) {
				calls++
				return []byte(test.body), test.link, test.getErr
			}, time.Now().Add(time.Minute))
			if got, err := api.metadata(t.Context(), "pulls/234"); got != nil || err == nil || err.Error() != test.want || calls != 1 {
				t.Fatalf("metadata refusal = %v, %v, %d calls, want nil, %q, 1", got, err, calls, test.want)
			}
		})
	}
}
