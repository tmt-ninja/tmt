package ops

import (
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

// Running field providers (provider.rs refresh). Native runs up to four at
// once on threads; ops owns no goroutines, so due jobs run one at a time,
// each bounded by its own timeout.

const (
	providerOutputLimit = 4 * 1024
	providerValueLimit  = 200
)

type providerJob struct {
	field, member string
	argv          []string
	timeout       time.Duration
	output        providerOutput
}

type providerOutcome struct {
	failed, empty bool
	value         string
	color         *string
	prState       *string
}

func dueProviderJobs(providers []*Provider, members []*Member, cache *ProviderCache, now uint64) []providerJob {
	var jobs []providerJob
	for _, provider := range providers {
		every := uint64(provider.Every / time.Millisecond)
		for _, member := range members {
			argv, ok := provider.argv(MemberRow(member))
			if !ok {
				continue
			}
			fresh := false
			if entry, ok := cache.current(provider, member, argv); ok {
				if at, ok := U64(Path(entry, "atMs")); ok {
					age := uint64(0)
					if now > at {
						age = now - at
					}
					fresh = age < every
				}
			}
			if !fresh {
				jobs = append(jobs, providerJob{provider.Name, member.ID, argv, provider.Timeout, provider.output})
			}
		}
	}
	return jobs
}

func (c *ProviderCache) record(job providerJob, outcome providerOutcome, now uint64) {
	var value, color, prState any
	switch {
	case outcome.failed, outcome.empty:
	default:
		value = outcome.value
		if outcome.color != nil {
			color = *outcome.color
		}
		if job.output == outputGithubPR && outcome.prState != nil {
			prState = *outcome.prState
		}
	}
	argv := make([]any, len(job.argv))
	for i, arg := range job.argv {
		argv[i] = arg
	}
	field, ok := c.document.Get(job.field).(*Object)
	if !ok {
		field = Obj()
		c.document.Set(job.field, field)
	}
	field.Set(job.member, Obj("argv", argv, "value", value, "color", color, "atMs", Num(int64(now)), "failed", outcome.failed, "prState", prState))
}

func (c *ProviderCache) save() error {
	if c.path == "" {
		return nil
	}
	return cacheReplace(c.path, []byte(Encode(c.document)))
}

// cleanProviderValue keeps the first line's printable characters, at most 200, trimmed.
func cleanProviderValue(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	line = strings.TrimSuffix(line, "\r")
	var b strings.Builder
	count := 0
	for _, c := range line {
		if isControl(c) {
			continue
		}
		if count == providerValueLimit {
			break
		}
		b.WriteRune(c)
		count++
	}
	return strings.TrimSpace(b.String())
}

// lossyUTF8 is String::from_utf8_lossy.
func lossyUTF8(data []byte) string {
	if utf8.Valid(data) {
		return string(data)
	}
	return strings.ToValidUTF8(string(data), "�")
}

func lineOutcome(stdout []byte) providerOutcome {
	text := strings.TrimSpace(lossyUTF8(stdout))
	value, color := text, (*string)(nil)
	if document, err := Decode([]byte(text)); err == nil {
		if object, ok := document.(*Object); ok {
			value = ""
			switch typed := object.Get("value").(type) {
			case string:
				value = typed
			case Number:
				value = string(typed)
			}
			if token, ok := object.Get("color").(string); ok && configFieldName(token) {
				color = &token
			}
		}
	}
	if cleaned := cleanProviderValue(value); cleaned != "" {
		return providerOutcome{value: cleaned, color: color}
	}
	return providerOutcome{empty: true}
}

func githubPROutcome(stdout []byte) providerOutcome {
	failed := providerOutcome{failed: true}
	pr, err := Decode(stdout)
	if err != nil {
		return failed
	}
	number, numberOK := U64(Path(pr, "number"))
	state, stateOK := Str(Path(pr, "state"))
	if !numberOK || !stateOK {
		return failed
	}
	draft, _ := Path(pr, "isDraft").(bool)
	switch {
	case state == "OPEN" && draft:
		state = "draft"
	case state == "OPEN":
		state = "open"
	case state == "MERGED":
		state = "merged"
	case state == "CLOSED":
		state = "closed"
	default:
		return failed
	}
	review := ""
	switch decision, _ := Str(Path(pr, "reviewDecision")); decision {
	case "APPROVED":
		review = "approved"
	case "CHANGES_REQUESTED":
		review = "changes requested"
	case "REVIEW_REQUIRED":
		review = "review required"
	}
	value := "#" + formatUint(number) + " " + state
	if review != "" && state == "open" {
		value += " · " + review
	}
	return providerOutcome{value: value, prState: &state}
}

func executeProvider(job providerJob) providerOutcome {
	output, err := invoke.Run(invoke.Request{Program: job.argv[0], Args: job.argv[1:], Input: []byte{},
		Deadline: time.Now().Add(job.timeout), MaxStreamBytes: providerOutputLimit}, nil)
	if err != nil || !output.Status.Success() {
		return providerOutcome{failed: true}
	}
	if job.output == outputGithubPR {
		return githubPROutcome(output.Stdout)
	}
	return lineOutcome(output.Stdout)
}

// RefreshProviders runs due providers and saves their outcomes; an
// unwritable cache only means they run again.
func RefreshProviders(squad string, providers []*Provider, members []*Member, now uint64) int {
	cache := LoadProviderCache(squad)
	jobs := dueProviderJobs(providers, members, cache, now)
	if len(jobs) == 0 {
		return 0
	}
	for _, job := range jobs {
		cache.record(job, executeProvider(job), now)
	}
	_ = cache.save()
	return len(jobs)
}
