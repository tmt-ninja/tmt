package ops

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

// The terminal keys' reads and save (hotkeys.rs observe_driver, save_key
// and the Herdr helpers). A tmux observation reads only the server this
// board runs in ($TMUX); without one it reports what ops.toml says.

func nameAction(action KeyAction) string {
	return [...]string{"Go to the Ops board", "Back to where I was before z", "Open the board as a popup",
		"Open the board beside this pane", "Go to the squad lead", "Run my command"}[action.Kind]
}

// herdrKeysFile is Herdr's configuration and the commands Ops manages in it.
type herdrKeysFile struct {
	document *TOMLTable
	managed  [][2]string
}

func herdrKeys() *herdrKeysFile {
	path, ok := invoke.LookupEnv("HERDR_CONFIG_PATH")
	if !ok {
		directory, ok := invoke.LookupEnv("XDG_CONFIG_HOME")
		if !ok {
			home, homeOK := invoke.LookupEnv("HOME")
			if !homeOK {
				return nil
			}
			directory = filepath.Join(home, ".config")
		}
		path = filepath.Join(directory, "herdr", "config.toml")
	}
	if !filepath.IsAbs(path) {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	text := string(raw)
	document, err := ParseTOML(text)
	if err != nil {
		return nil
	}
	file := &herdrKeysFile{document: document}
	for _, marks := range [][2]string{
		{"# BEGIN tmt ops herdr keys", "# END tmt ops herdr keys"},
		{"# BEGIN tmt herdr keys (managed by tmt install herdr)", "# END tmt herdr keys"},
	} {
		_, block, ok := strings.Cut(text, marks[0])
		if !ok {
			continue
		}
		if block, _, ok = strings.Cut(block, marks[1]); !ok {
			continue
		}
		if parsed, err := ParseTOML(block); err == nil {
			file.managed = append(file.managed, herdrCommands(parsed)...)
		}
	}
	return file
}

// herdrCommands are [[keys.command]] entries' key and command.
func herdrCommands(document *TOMLTable) [][2]string {
	keys, ok := TableLike(document.Get("keys"))
	if !ok {
		return nil
	}
	entries, ok := keys.Get("command").(TOMLArrayOfTables)
	if !ok {
		return nil
	}
	var out [][2]string
	for _, entry := range entries {
		key, keyOK := entry.Get("key").(string)
		command, commandOK := entry.Get("command").(string)
		if keyOK && commandOK {
			out = append(out, [2]string{key, command})
		}
	}
	return out
}

func herdrChord(binding *DriverKey) string {
	chord := binding.Key
	if key, ok := strings.CutPrefix(chord, "C-"); ok {
		chord = "ctrl+" + key
	} else if key, ok := strings.CutPrefix(chord, "M-"); ok {
		chord = "alt+" + key
	}
	if binding.Prefix {
		return "prefix+" + chord
	}
	return chord
}

// herdrBinding is whether Ops' command holds the chord, whether something
// else does, and what that is.
func herdrBinding(file *herdrKeysFile, binding *DriverKey) (active, taken bool, command *string) {
	chord := herdrChord(binding)
	keys, ok := TableLike(file.document.Get("keys"))
	if !ok {
		return false, false, nil
	}
	for _, name := range keys.Keys() {
		if value, ok := keys.Get(name).(string); ok && value == chord {
			text := strings.ReplaceAll(name, "_", " ")
			return false, true, &text
		}
	}
	var matching []string
	for _, pair := range herdrCommands(file.document) {
		if pair[0] == chord {
			matching = append(matching, pair[1])
		}
	}
	if len(matching) == 0 {
		return false, false, nil
	}
	found := matching[0]
	if len(matching) == 1 {
		for _, managed := range file.managed {
			if managed[0] == chord && managed[1] == found {
				active = true
			}
		}
	}
	return active, !active, &found
}

// observeDriver is what the driver's keys are now (observe_driver).
func observeDriver(core *Core, driver KeyDriver) (*KeyObservation, *SquadError) {
	config, err := LoadConfig(core)
	if err != nil {
		return nil, err
	}
	keys, err := config.DriverKeys(driver)
	if err != nil {
		return nil, err
	}
	var live []liveKey
	tmuxPrefix, haveTmux := "", false
	if driver == KeyTmux {
		if socket := tmuxSocket(); socket != "" {
			if found, err := serverKeys(socket); err == nil {
				if prefix, err := hotkeyTmux(socket, "show-options", "-gv", "prefix"); err == nil {
					live, tmuxPrefix, haveTmux = found, strings.TrimSpace(prefix), true
				}
			}
		}
	}
	var herdr *herdrKeysFile
	if driver == KeyHerdr {
		herdr = herdrKeys()
	}
	status := &KeyObservation{Driver: driver, Settings: keys, Configured: config.HasDriverKeySettings(driver)}
	switch driver {
	case KeyTmux:
		if pane, ok := invoke.LookupEnv("TMUX_PANE"); ok {
			status.Pane = &pane
		}
	case KeyHerdr:
		if pane, ok := invoke.LookupEnv("HERDR_PANE_ID"); ok {
			status.Pane = &pane
		}
	}
	for _, entry := range keys.Entries() {
		binding := entry.Key
		prefix := "C-b"
		if haveTmux {
			prefix = tmuxPrefix
		} else if herdr != nil {
			if table, ok := TableLike(herdr.document.Get("keys")); ok {
				if text, ok := table.Get("prefix").(string); ok {
					prefix = text
				}
			}
		}
		label := binding.Key
		if binding.Prefix {
			label = prefix + " " + binding.Key
		}
		var active, taken bool
		var command *string
		switch driver {
		case KeyTmux:
			for _, key := range live {
				if key.matches(binding) {
					ours := ownedNote(key.note)
					text := key.command
					active, taken, command = ours, !ours, &text
					break
				}
			}
		case KeyHerdr:
			if herdr != nil {
				active, taken, command = herdrBinding(herdr, binding)
			}
		case KeyHosted:
			active = true
		}
		kind := binding.Action.Kind
		if active && (kind == KeyGoToBoard || kind == KeyBack || driver == KeyHosted && kind == KeyPopup) && status.ReturnKey == nil {
			text := label
			status.ReturnKey = &text
		}
		var description string
		switch {
		case taken && command != nil:
			description = "Taken: " + *command
		case active && command != nil:
			description = nameAction(binding.Action) + " · " + *command
		case active:
			description = nameAction(binding.Action)
		default:
			description = nameAction(binding.Action) + " · set up"
		}
		status.Rows = append(status.Rows, KeyRow{Slot: entry.Slot, Label: label, Description: description, Taken: taken})
	}
	status.ShowGuide = !status.Configured && (driver == KeyHosted || status.ReturnKey == nil)
	return status, nil
}

// driverKeySave is one reviewed key change (hotkeys.rs SaveKey).
type driverKeySave struct {
	driver  KeyDriver
	slot    string
	binding *DriverKey
	before  DriverKeys
	jump    *string
}

// saveDriverKey writes the key and returns the instructions that finish
// it outside Ops, if any (save_key).
func saveDriverKey(core *Core, save driverKeySave) (*string, *SquadError) {
	config, err := LoadConfig(core)
	if err != nil {
		return nil, err
	}
	current, err := config.DriverKeys(save.driver)
	if err != nil {
		return nil, err
	}
	if !reflect.DeepEqual(current, save.before) {
		return nil, newError("SQUAD_CONFIG_CHANGED", "Terminal keys changed. Reopen the editor to review them.")
	}
	if binding := save.binding; binding != nil {
		var takenKeys []string
		switch save.driver {
		case KeyTmux:
			plan, err := planHotkeys(core, config, nil)
			if err != nil {
				return nil, err
			}
			takenKeys = boundElsewhere(binding, plan.files(), plan.server)
		case KeyHerdr:
			if file := herdrKeys(); file != nil {
				if _, taken, command := herdrBinding(file, binding); taken {
					if command != nil {
						takenKeys = append(takenKeys, *command)
					} else {
						takenKeys = append(takenKeys, herdrChord(binding))
					}
				}
			}
		}
		if len(takenKeys) > 0 {
			return nil, hotkeysTaken(takenKeys)
		}
	}
	if err := config.SetDriverKey(save.driver, save.slot, save.binding, save.jump); err != nil {
		return nil, err
	}
	switch save.driver {
	case KeyTmux:
		plan, err := planHotkeys(core, config, nil)
		if err != nil {
			return nil, err
		}
		if taken := hotkeyCollisions(plan.keys, plan.files(), plan.server); len(taken) > 0 {
			return nil, newError("SQUAD_HOTKEY_TAKEN", "Saved the choice in Ops. Pick a free key before generating bindings: "+strings.Join(taken, ", ")+".")
		}
		previous, err := readGenerated(plan.squadFile)
		if err != nil {
			return nil, err
		}
		if previous == nil || string(previous) != plan.bindings {
			if err := publishHotkeys(plan.squadFile, previous, plan.bindings); err != nil {
				return nil, err
			}
		}
		target := ""
		if home, ok := invoke.LookupEnv("HOME"); ok && filepath.Join(home, ".tmux.conf") == plan.target {
			target = "~/.tmux.conf"
		} else if target, err = hotkeyQuoted(plan.target); err != nil {
			return nil, err
		}
		check := "tmux list-keys"
		if back := plan.keys.Back; back != nil {
			table := "root"
			if back.Prefix {
				table = "prefix"
			}
			check = "tmux list-keys -T " + table + " " + back.Key
		}
		text := "Add this line to " + target + " if it is missing:\n" + plan.line + "\nReload: tmux source-file " + target + "\nCheck: " + check
		return &text, nil
	case KeyHerdr:
		tmt, err := hotkeyQuoted(hotkeyLauncher(core.Executable(), invoke.Getenv("PATH")))
		if err != nil {
			return nil, err
		}
		keys, err := config.DriverKeys(KeyHerdr)
		if err != nil {
			return nil, err
		}
		var block strings.Builder
		block.WriteString("# BEGIN tmt ops herdr keys\n")
		for _, entry := range keys.Entries() {
			// A temporary Herdr command pane gives Core verifiable shell
			// ancestry. Keep its shell alive until Ops has focused.
			command := tomlString(tmt + " ops hotkeys invoke " + invocationSlot(entry.Slot) + "; exit $?")
			block.WriteString("[[keys.command]]\nkey = \"" + herdrChord(entry.Key) + "\"\ntype = \"pane\"\ncommand = " + command + "\n")
		}
		block.WriteString("# END tmt ops herdr keys")
		text := "Review this block for Herdr's configuration. If it replaces a previous Ops return key, remove the old binding first. Run herdr config check and reload Herdr.\n" + block.String()
		return &text, nil
	}
	return nil, nil
}
