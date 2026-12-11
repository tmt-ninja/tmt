package ops

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Field providers (provider.rs): programs whose one-line output fills a
// member field, cached per squad. Running them (refresh) is not ported yet.

const maxProviders = 8

type providerOutput uint8

const (
	outputLine providerOutput = iota
	outputGithubPR
)

var githubPRArgv = []string{"gh", "pr", "view", "{pr_link}", "--json", "number,state,isDraft,reviewDecision"}

// Provider is one [squad.<name>.fields.<field>] program.
type Provider struct {
	Name    string
	run     []Template
	Every   time.Duration
	Timeout time.Duration
	output  providerOutput
}

// Settings is the provider's public settings.
func (p *Provider) Settings() *Object {
	run := make([]any, len(p.run))
	for i, t := range p.run {
		run[i] = t.Source()
	}
	return Obj("run", run, "every", strconv.FormatInt(int64(p.Every/time.Second), 10)+"s", "timeout", strconv.FormatInt(int64(p.Timeout/time.Second), 10)+"s")
}

func providerDuration(value any, place string, low, high time.Duration) (time.Duration, *SquadError) {
	wrong := invalidConfig("`" + place + "` must be " + strconv.Itoa(int(low/time.Second)) + "s-" + strconv.Itoa(int(high/time.Second)) + "s, such as \"30s\", \"5m\" or \"1h\".")
	text, ok := value.(string)
	if !ok {
		return 0, wrong
	}
	d, ok := configDuration(text, "smh")
	if !ok || d < low || d > high {
		return 0, wrong
	}
	return d, nil
}

func readProvider(name string, table *TOMLTable, place string) (*Provider, *SquadError) {
	provider := &Provider{Name: name, Every: time.Minute, Timeout: 5 * time.Second}
	var run []Template
	preset := false
	for _, key := range table.Keys() {
		value, here := table.Get(key), place+"."+key
		var err *SquadError
		switch key {
		case "run":
			malformed := invalidConfig("`" + here + "` must be a program and its arguments, such as [\"gh\", \"pr\", \"view\", \"{pr_link}\"].")
			argv, ok := value.([]any)
			if !ok || len(argv) < 1 || len(argv) > 32 {
				return nil, malformed
			}
			run = nil
			for _, arg := range argv {
				text, ok := arg.(string)
				if !ok {
					return nil, malformed
				}
				t, problem := ParseTemplate(text)
				if problem != "" {
					return nil, invalidConfig("`" + here + "`: " + problem + ".")
				}
				run = append(run, t)
			}
			program, literal := run[0].Literal()
			if !literal || !strings.HasPrefix(program, "/") && strings.Contains(program, "/") {
				return nil, invalidConfig("`" + here + "` must start with a literal program name on PATH or an absolute path.")
			}
		case "preset":
			if value != "github-pr" {
				return nil, invalidConfig("`" + here + "` must be \"github-pr\".")
			}
			preset = true
		case "every":
			provider.Every, err = providerDuration(value, here, 10*time.Second, 86_400*time.Second)
		case "timeout":
			provider.Timeout, err = providerDuration(value, here, time.Second, 30*time.Second)
		default:
			err = invalidConfig("`" + place + "." + key + "` is not a field provider setting; use run or preset, every and timeout.")
		}
		if err != nil {
			return nil, err
		}
	}
	switch {
	case run != nil && preset:
		return nil, invalidConfig("`" + place + "` sets both `run` and `preset`; keep one.")
	case run != nil:
		provider.run = run
	case preset:
		provider.output = outputGithubPR
		provider.run, _ = templates(githubPRArgv...)
	default:
		return nil, invalidConfig("`" + place + "` needs `run` or `preset = \"github-pr\"`.")
	}
	return provider, nil
}

func readProviders(squad *TOMLTable, name string) ([]*Provider, *SquadError) {
	place := "squad." + name + ".fields"
	item := squad.Get("fields")
	if item == nil {
		return nil, nil
	}
	table, ok := TableLike(item)
	if !ok {
		return nil, invalidConfig("`" + place + "` must be a table of fields.")
	}
	if table.Len() > maxProviders {
		return nil, invalidConfig("`" + place + "` may define at most " + strconv.Itoa(maxProviders) + " fields.")
	}
	var providers []*Provider
	for _, field := range table.Keys() {
		here := place + "." + field
		if !configFieldName(field) {
			return nil, invalidConfig("`" + here + "` must be named like a field.")
		}
		if containsString(ownFields, field) {
			return nil, invalidConfig("`" + here + "`: `" + field + "` is a field Squad reads itself; name the provider another way.")
		}
		settings, ok := TableLike(table.Get(field))
		if !ok {
			return nil, invalidConfig("`" + here + "` must be a table.")
		}
		provider, err := readProvider(field, settings, here)
		if err != nil {
			return nil, err
		}
		providers = append(providers, provider)
	}
	return providers, nil
}

// Providers reads a squad's field providers over its preset.
func (c *Config) Providers(squad string) ([]*Provider, *SquadError) {
	settings, err := c.presetSettings(squad)
	if err != nil {
		return nil, err
	}
	return readProviders(settings, squad)
}

func (p *Provider) argv(row any) ([]string, bool) {
	out := make([]string, 0, len(p.run))
	for _, arg := range p.run {
		value, problem := arg.Argument(TemplateParameters{Row: row})
		if problem != "" {
			return nil, false
		}
		out = append(out, value)
	}
	return out, true
}

// ProviderCache holds the last provider outcomes of one squad.
type ProviderCache struct {
	path     string
	document *Object
}

// LoadProviderCache reads <cache>/tmt-ops/fields/<squad>.json; any failure is empty.
func LoadProviderCache(squad string) *ProviderCache {
	cache := &ProviderCache{document: Obj()}
	directory := cacheDirectory("fields")
	if directory == "" {
		return cache
	}
	cache.path = filepath.Join(directory, squad+".json")
	if data, err := os.ReadFile(cache.path); err == nil {
		if document, err := Decode(data); err == nil {
			if object, ok := document.(*Object); ok {
				cache.document = object
			}
		}
	}
	return cache
}

func (c *ProviderCache) current(provider *Provider, member *Member, argv []string) (any, bool) {
	entry := Path(c.document, provider.Name, member.ID)
	if _, ok := entry.(*Object); !ok {
		return nil, false
	}
	want := make([]any, len(argv))
	for i, arg := range argv {
		want[i] = arg
	}
	return entry, Equal(Path(entry, "argv"), want)
}

// ApplyProviders puts cached provider values into member fields.
func ApplyProviders(providers []*Provider, members []*Member, cache *ProviderCache) {
	for _, provider := range providers {
		for _, member := range members {
			var entry any
			if argv, ok := provider.argv(MemberRow(member)); ok {
				if current, ok := cache.current(provider, member, argv); ok {
					entry = current
				}
			}
			delete(member.Fields, provider.Name)
			delete(member.Failed, provider.Name)
			delete(member.Colors, provider.Name)
			if entry == nil {
				continue
			}
			if failed, _ := Path(entry, "failed").(bool); failed {
				member.Fields[provider.Name] = "?"
				member.Failed[provider.Name] = true
			} else if value, ok := Str(Path(entry, "value")); ok {
				member.Fields[provider.Name] = value
				// Program output is untrusted: only a theme token's name suggests a color.
				if token, ok := Str(Path(entry, "color")); ok {
					if _, known := lookRole(token); known {
						member.Colors[provider.Name] = token
					}
				}
			}
		}
	}
}

// GithubPRStates are fresh, successful github-pr states by provider.
func (c *ProviderCache) GithubPRStates(providers []*Provider, member *Member, nowMS uint64) map[string]string {
	states := map[string]string{}
	for _, provider := range providers {
		if provider.output != outputGithubPR {
			continue
		}
		argv, ok := provider.argv(MemberRow(member))
		if !ok {
			continue
		}
		entry, ok := c.current(provider, member, argv)
		if !ok {
			continue
		}
		at, ok := U64(Path(entry, "atMs"))
		if !ok || nowMS < at || nowMS-at > uint64(provider.Every/time.Millisecond) {
			continue
		}
		if failed, isBool := Path(entry, "failed").(bool); !isBool || failed {
			continue
		}
		state, _ := Str(Path(entry, "prState"))
		switch state {
		case "draft", "open", "closed", "merged":
			states[provider.Name] = state
		}
	}
	return states
}

func unavailableStaleness(state string) *Object {
	return Obj("state", state, "unchangedSinceMs", nil, "ageMs", nil, "activityAfterUpdate", false, "reasons", []any{})
}

func stringMap(items map[string]string) *Object {
	object := Obj()
	for _, key := range sortedKeys(items) {
		object.Set(key, items[key])
	}
	return object
}

// MemberRow is status.rs row: a member's public row before observation.
func MemberRow(member *Member) *Object {
	field := func(name string) any {
		if value, ok := member.Fields[name]; ok {
			return value
		}
		return nil
	}
	failed := []any{}
	for _, name := range sortedKeys(member.Failed) {
		failed = append(failed, name)
	}
	row := Obj("id", member.ID, "name", member.Name, "lifetime", member.Lifetime,
		"presence", member.Presence, "pane", member.Pane, "activity", member.Activity,
		"state", field("state"), "pending", field("pending"),
		"fields", stringMap(member.Fields), "failed", failed, "staleness", unavailableStaleness("disabled"))
	if len(member.Colors) > 0 {
		row.Set("colors", stringMap(member.Colors))
	}
	return row
}
