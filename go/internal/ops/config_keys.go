package ops

import (
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

// Terminal key settings: [tmux], [herdr] and [hosted] (config.rs).

// defaultBack is the back key when [tmux] names none.
const defaultBack = "G"

type KeyDriver uint8

const (
	KeyHosted KeyDriver = iota
	KeyTmux
	KeyHerdr
)

// CurrentKeyDriver is the terminal this process runs in.
func CurrentKeyDriver() KeyDriver {
	if tmuxSocket() != "" {
		return KeyTmux
	}
	_, pane := invoke.LookupEnv("HERDR_PANE_ID")
	_, socket := invoke.LookupEnv("HERDR_SOCKET_PATH")
	if pane && socket {
		return KeyHerdr
	}
	return KeyHosted
}

func (d KeyDriver) Table() string {
	return [...]string{KeyHosted: "hosted", KeyTmux: "tmux", KeyHerdr: "herdr"}[d]
}

type KeyActionKind uint8

const (
	KeyGoToBoard KeyActionKind = iota
	KeyBack
	KeyPopup
	KeySplit
	KeyLead
	KeyCommand
)

type KeyAction struct {
	Kind    KeyActionKind
	Command []string
}

func (a KeyAction) Setting() string {
	return [...]string{"go-to-board", "back", "popup", "split", "lead", "command"}[a.Kind]
}

type DriverKey struct {
	Key    string
	Prefix bool
	Action KeyAction
}

// EventName is the key as a frame event names it.
func (k DriverKey) EventName() string {
	switch {
	case strings.HasPrefix(k.Key, "C-"):
		return "ctrl-" + strings.ToLower(k.Key[2:])
	case strings.HasPrefix(k.Key, "M-"):
		return "alt-" + strings.ToLower(k.Key[2:])
	case strings.HasPrefix(k.Key, "F") && len(k.Key) > 1:
		return strings.ToLower(k.Key)
	}
	return k.Key
}

type DriverKeys struct {
	Popup, Pane, Back, Lead *DriverKey
	BackChosen              bool
}

type namedKey struct {
	Slot string
	Key  *DriverKey
}

// Entries are the bound slots in their fixed order.
func (k DriverKeys) Entries() []namedKey {
	var entries []namedKey
	for _, entry := range []namedKey{{"popup", k.Popup}, {"pane", k.Pane}, {"back", k.Back}, {"lead", k.Lead}} {
		if entry.Key != nil {
			entries = append(entries, entry)
		}
	}
	return entries
}

func tmuxKey(key string) bool {
	if utf8Len := len([]rune(key)); utf8Len == 1 {
		c := []rune(key)[0]
		return c > ' ' && c < 0x7f && !strings.ContainsRune("\"';#\\{}~$", c)
	}
	for _, prefix := range []string{"C-", "M-"} {
		if rest, ok := strings.CutPrefix(key, prefix); ok && len(rest) == 1 {
			c := rest[0]
			return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
		}
	}
	number, ok := strings.CutPrefix(key, "F")
	// Rust's u8 parse takes one leading '+'.
	n, err := strconv.ParseUint(strings.TrimPrefix(number, "+"), 10, 8)
	return ok && err == nil && !strings.HasPrefix(number, "+-") && n >= 1 && n <= 12 && !strings.HasPrefix(key, "F0")
}

// DriverKeys reads the key table for one terminal driver.
func (c *Config) DriverKeys(driver KeyDriver) (DriverKeys, *SquadError) {
	slots := []string{"popup", "pane", "back", "lead"}
	section := driver.Table()
	var table *TOMLTable
	if item := c.document.Get(section); item != nil {
		var ok bool
		if table, ok = TableLike(item); !ok {
			return DriverKeys{}, invalidConfig("`" + section + "` must be a table.")
		}
	}
	item := func(name string) any {
		if table == nil {
			return nil
		}
		return table.Get(name)
	}
	if table != nil {
		for _, field := range table.Keys() {
			known := false
			for _, name := range slots {
				suffix, ok := strings.CutPrefix(field, name)
				known = known || ok && (suffix == "" || suffix == "_prefix" || suffix == "_action" || suffix == "_command")
			}
			if !known {
				return DriverKeys{}, invalidConfig("`" + section + "." + field + "` is not a key setting.")
			}
		}
	}
	binding := func(name string, fallback *string, action KeyAction) (*DriverKey, *SquadError) {
		place := section + "." + name
		flag, operation, command := name+"_prefix", name+"_action", name+"_command"
		key := fallback
		if value := item(name); value != nil {
			text, ok := value.(string)
			if !ok {
				return nil, invalidConfig("`" + place + "` must be a key string.")
			}
			key = &text
		}
		prefix := driver != KeyHosted
		if value := item(flag); value != nil {
			b, ok := value.(bool)
			if !ok {
				return nil, invalidConfig("`" + section + "." + flag + "` must be a boolean.")
			}
			prefix = b
		}
		if prefix && driver == KeyHosted {
			return nil, invalidConfig("`" + section + "." + flag + "` must be false for hosted keys.")
		}
		if value := item(operation); value != nil {
			text, _ := value.(string)
			switch text {
			case "go-to-board":
				action = KeyAction{Kind: KeyGoToBoard}
			case "back":
				action = KeyAction{Kind: KeyBack}
			case "popup":
				action = KeyAction{Kind: KeyPopup}
			case "split":
				action = KeyAction{Kind: KeySplit}
			case "lead":
				action = KeyAction{Kind: KeyLead}
			case "command":
				argvItem := item(command)
				if argvItem == nil {
					return nil, invalidConfig("`" + section + "." + command + "` is required for the command action.")
				}
				argv, err := programItem(argvItem, section+"."+command)
				if err != nil {
					return nil, err
				}
				action = KeyAction{KeyCommand, argv}
			default:
				return nil, invalidConfig("`" + section + "." + operation + "` must be go-to-board, back, popup, split, lead or command.")
			}
		}
		if item(command) != nil && action.Kind != KeyCommand {
			return nil, invalidConfig("`" + section + "." + command + "` requires the command action.")
		}
		if key == nil || *key == "" && !(driver == KeyTmux && (name == "popup" || name == "pane")) {
			return nil, nil
		}
		if !tmuxKey(*key) {
			return nil, invalidConfig("`" + place + "` must be a key such as \"G\", \"C-g\", \"M-g\" or \"F5\".")
		}
		return &DriverKey{*key, prefix, action}, nil
	}
	str := func(s string) *string { return &s }
	var popupDefault, paneDefault *string
	if driver == KeyTmux {
		popupDefault, paneDefault = str("S"), str("B")
	}
	backDefault := defaultBack
	if driver == KeyHosted {
		backDefault = "C-g"
	}
	var keys DriverKeys
	for _, name := range []string{"back", "back_prefix", "back_action", "back_command"} {
		keys.BackChosen = keys.BackChosen || item(name) != nil
	}
	var err *SquadError
	if keys.Popup, err = binding("popup", popupDefault, KeyAction{Kind: KeyPopup}); err != nil {
		return DriverKeys{}, err
	}
	if keys.Pane, err = binding("pane", paneDefault, KeyAction{Kind: KeySplit}); err != nil {
		return DriverKeys{}, err
	}
	if keys.Back, err = binding("back", &backDefault, KeyAction{Kind: KeyGoToBoard}); err != nil {
		return DriverKeys{}, err
	}
	if keys.Lead, err = binding("lead", nil, KeyAction{Kind: KeyLead}); err != nil {
		return DriverKeys{}, err
	}
	sameChord := func(a, b *DriverKey) bool { return a.Prefix == b.Prefix && a.Key == b.Key }
	if !keys.BackChosen && keys.Back != nil {
		for _, entry := range keys.Entries() {
			if entry.Slot != "back" && sameChord(keys.Back, entry.Key) {
				keys.Back = nil
				break
			}
		}
	}
	chosen := keys.Entries()
	if driver == KeyHosted {
		returns := false
		for _, entry := range chosen {
			switch entry.Key.Action.Kind {
			case KeySplit, KeyLead:
				return DriverKeys{}, invalidConfig("Hosted terminal keys cannot open a split or jump to the squad lead.")
			case KeyGoToBoard, KeyBack, KeyPopup:
				returns = true
			}
		}
		if !returns {
			return DriverKeys{}, invalidConfig("Choose a return key for the hosted terminal.")
		}
	}
	for i := 1; i < len(chosen); i++ {
		for _, earlier := range chosen[:i] {
			if sameChord(earlier.Key, chosen[i].Key) {
				return DriverKeys{}, invalidConfig("`" + section + "` key chords must differ from each other.")
			}
		}
	}
	return keys, nil
}
