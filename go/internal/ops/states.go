package ops

import (
	"math"
	"strconv"
	"unicode"
)

// State vocabulary and bounded glob resolution (config/states.rs).

const (
	maxStatePatterns = 64
	maxMatchBytes    = 256
	globWords        = (maxMatchBytes + 1 + 63) / 64
)

type globBits [globWords]uint64

// Rank orders states: an explicit sort, whether it is a default, the preset index.
type Rank struct {
	Sort    uint16
	Default bool
	Index   int
}

// Less is Rust's tuple ordering.
func (r Rank) Less(o Rank) bool {
	if r.Sort != o.Sort {
		return r.Sort < o.Sort
	}
	if r.Default != o.Default {
		return !r.Default
	}
	return r.Index < o.Index
}

var defaultRank = Rank{1000, true, math.MaxInt}

type stateSetting struct {
	color *string
	rank  Rank
}

type statePattern struct {
	glob  *glob
	entry stateSetting
}

// States resolves exact entries (presets included), then ordered patterns, then the default.
type States struct {
	exact    map[string]*stateSetting
	patterns []statePattern
}

func presetStates(layout Layout) *States {
	states := &States{exact: map[string]*stateSetting{}}
	colors := layout.stateColors()
	for index, state := range layout.States() {
		entry := &stateSetting{rank: Rank{uint16(index), true, index}}
		for _, pair := range colors {
			if pair[0] == state {
				color := pair[1]
				entry.color = &color
			}
		}
		states.exact[state] = entry
	}
	return states
}

func (s *States) resolve(state *string) *stateSetting {
	if state == nil {
		return nil
	}
	if entry, ok := s.exact[*state]; ok {
		return entry
	}
	for _, pattern := range s.patterns {
		if pattern.glob.matches(*state) {
			return &pattern.entry
		}
	}
	return nil
}

// Rank of a state; nil is no state.
func (s *States) Rank(state *string) Rank {
	if entry := s.resolve(state); entry != nil {
		return entry.rank
	}
	return defaultRank
}

// Color of a state, if one is configured.
func (s *States) Color(state *string) (string, bool) {
	if entry := s.resolve(state); entry != nil && entry.color != nil {
		return *entry.color, true
	}
	return "", false
}

func stateColor(value any, place string) (string, *SquadError) {
	if color, ok := value.(string); ok && lookKnown(color) {
		return color, nil
	}
	return "", invalidConfig("`" + place + "` must be " + lookNames() + ".")
}

func stateSort(value any, place string) (uint16, *SquadError) {
	if sort, ok := value.(int64); ok && sort >= 0 && sort <= 999 {
		return uint16(sort), nil
	}
	return 0, invalidConfig("`" + place + "` must be 0-999.")
}

// configFieldName is config.rs field_name.
func configFieldName(value string) bool {
	return value != "" && validSortField(value)
}

func readStates(table *TOMLTable, squad string, layout Layout) (*States, *SquadError) {
	states := presetStates(layout)
	if table == nil {
		return states, nil
	}
	place := "squad." + squad + ".states"
	if item := table.Get("states"); item != nil {
		own, ok := TableLike(item)
		if !ok {
			return nil, invalidConfig("`" + place + "` must be a table of states.")
		}
		for _, state := range own.Keys() {
			settings, ok := TableLike(own.Get(state))
			if !ok || !configFieldName(state) {
				return nil, invalidConfig("`" + place + "." + state + "` must be a table.")
			}
			entry, ok := states.exact[state]
			if !ok {
				entry = &stateSetting{rank: defaultRank}
				states.exact[state] = entry
			}
			for _, key := range settings.Keys() {
				at := place + "." + state + "." + key
				switch key {
				case "color":
					color, err := stateColor(settings.Get(key), at)
					if err != nil {
						return nil, err
					}
					entry.color = &color
				case "sort":
					sort, err := stateSort(settings.Get(key), at)
					if err != nil {
						return nil, err
					}
					entry.rank = Rank{sort, false, entry.rank.Index}
				default:
					return nil, invalidConfig("`" + at + "` is not a state setting; use color or sort.")
				}
			}
		}
	}
	place = "squad." + squad + ".state_patterns"
	if item := table.Get("state_patterns"); item != nil {
		patterns, ok := item.(TOMLArrayOfTables)
		if !ok {
			return nil, invalidConfig("`" + place + "` must be an array of tables.")
		}
		if len(patterns) > maxStatePatterns {
			return nil, invalidConfig("`" + place + "` must contain at most " + strconv.Itoa(maxStatePatterns) + " patterns.")
		}
		for index, pattern := range patterns {
			at := place + "[" + strconv.Itoa(index) + "]"
			for _, key := range pattern.Keys() {
				if !containsString([]string{"match", "color", "sort", "ignore_case"}, key) {
					return nil, invalidConfig("`" + at + "." + key + "` is not a pattern setting; use match, color, sort or ignore_case.")
				}
			}
			text, ok := pattern.Get("match").(string)
			if !ok || text == "" || len(text) > maxMatchBytes {
				return nil, invalidConfig("`" + at + ".match` must be a nonempty string of at most " + strconv.Itoa(maxMatchBytes) + " UTF-8 bytes.")
			}
			color, err := stateColor(pattern.Get("color"), at+".color")
			if err != nil {
				return nil, err
			}
			rank := defaultRank
			if value := pattern.Get("sort"); value != nil {
				sort, err := stateSort(value, at+".sort")
				if err != nil {
					return nil, err
				}
				rank = Rank{sort, false, math.MaxInt}
			}
			ignoreCase := false
			if value := pattern.Get("ignore_case"); value != nil {
				if ignoreCase, ok = value.(bool); !ok {
					return nil, invalidConfig("`" + at + ".ignore_case` must be a boolean.")
				}
			}
			states.patterns = append(states.patterns, statePattern{newGlob(text, ignoreCase), stateSetting{&color, rank}})
		}
	}
	return states, nil
}

// States reads a squad's state vocabulary over its layout preset.
func (c *Config) States(squad string) (*States, *SquadError) {
	table, err := c.squadTable(squad)
	if err != nil {
		return nil, err
	}
	layout, err := c.Layout(squad)
	if err != nil {
		return nil, err
	}
	return readStates(table, squad, layout)
}

func (b *globBits) set(index int) { b[index/64] |= 1 << (index % 64) }

func (b globBits) shifted() globBits {
	var out globBits
	for i := range b {
		out[i] = b[i] << 1
		if i > 0 {
			out[i] |= b[i-1] >> 63
		}
	}
	return out
}

// glob is a bitset NFA: each scalar is consumed once, adjacent stars
// collapse, so the work per character is bounded and nothing backtracks.
type glob struct {
	literals   map[string]*globBits
	stars, any globBits
	end        int
	ignoreCase bool
}

// globKey is Rust char::to_lowercase, whose only multi-scalar mapping is İ.
func globKey(c rune, ignoreCase bool) string {
	if !ignoreCase {
		return string(c)
	}
	if c == 'İ' {
		return "i̇"
	}
	return string(unicode.ToLower(c))
}

func newGlob(text string, ignoreCase bool) *glob {
	g := &glob{literals: map[string]*globBits{}, ignoreCase: ignoreCase}
	previousStar := false
	for _, c := range text {
		if c == '*' && previousStar {
			continue
		}
		switch c {
		case '*':
			g.stars.set(g.end)
		case '?':
			g.any.set(g.end)
		default:
			key := globKey(c, ignoreCase)
			if g.literals[key] == nil {
				g.literals[key] = &globBits{}
			}
			g.literals[key].set(g.end)
		}
		previousStar = c == '*'
		g.end++
	}
	return g
}

func (g *glob) closure(active globBits) globBits {
	var starred globBits
	for i := range active {
		starred[i] = active[i] & g.stars[i]
	}
	advance := starred.shifted()
	for i := range active {
		active[i] |= advance[i]
	}
	return active
}

func (g *glob) matches(text string) bool {
	var active globBits
	active.set(0)
	active = g.closure(active)
	for _, c := range text {
		var literal globBits
		if bits := g.literals[globKey(c, g.ignoreCase)]; bits != nil {
			literal = *bits
		}
		var step globBits
		for i := range active {
			step[i] = active[i] & (literal[i] | g.any[i])
		}
		advance := step.shifted()
		var next globBits
		for i := range active {
			next[i] = advance[i] | active[i]&g.stars[i]
		}
		active = g.closure(next)
	}
	return active[g.end/64]&(1<<(g.end%64)) != 0
}
