package ops

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

// `tmt ops hotkeys` (hotkeys.rs): generated tmux bindings for the Ops keys.

const (
	hotkeyNote       = "tmt ops"
	hotkeyFormerNote = "tmt squad"
	hotkeyFormerMark = "# tmt squad hotkeys"
	hotkeyMark       = "# tmt ops hotkeys"
	hotkeyFile       = "ops.tmux.conf"
	hotkeyFormerFile = "squad.tmux.conf"
	hotkeyGenerated  = "# tmt ops hotkeys: generated; `tmt ops hotkeys install` replaces this file."
)

func ownedNote(note string) bool {
	for _, prefix := range []string{hotkeyNote, hotkeyFormerNote} {
		if suffix, ok := strings.CutPrefix(note, prefix); ok && strings.HasPrefix(suffix, " ") {
			return true
		}
	}
	return false
}

func hotkeyFailed(message string) *SquadError  { return newError("SQUAD_ACTION_FAILED", message) }
func hotkeyRefused(message string) *SquadError { return newError("SQUAD_ACTION_REFUSED", message) }

// hotkeyLauncher is the PATH's `tmt` when it resolves to executable, so the
// bindings survive an upgrade that moves the real file.
func hotkeyLauncher(executable, search string) string {
	target, err := filepath.EvalSymlinks(executable)
	if err != nil {
		return executable
	}
	if absolute, err := filepath.Abs(target); err == nil {
		target = absolute
	}
	for _, directory := range filepath.SplitList(search) {
		candidate := filepath.Join(directory, "tmt")
		resolved, err := filepath.EvalSymlinks(candidate)
		if err != nil {
			continue
		}
		if absolute, err := filepath.Abs(resolved); err == nil && absolute == target {
			return candidate
		}
	}
	return executable
}

func hotkeyQuoted(path string) (string, *SquadError) {
	if !filepath.IsAbs(path) || !utf8.ValidString(path) || strings.IndexFunc(path, func(c rune) bool { return isControl(c) || strings.ContainsRune("'\"#$\\", c) }) >= 0 {
		return "", hotkeyRefused(path + " cannot be written into tmux configuration safely; use a plain absolute path.")
	}
	return "'" + path + "'", nil
}

func invocationSlot(slot string) string {
	if slot == "back" {
		return "return"
	}
	return slot
}

// hotkeyBindings is the generated ops.tmux.conf.
func hotkeyBindings(keys DriverKeys, launcher string) (string, *SquadError) {
	tmt, err := hotkeyQuoted(launcher)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString(hotkeyGenerated + "\n# launcher " + tmt + "\n")
	for _, entry := range keys.Entries() {
		command := invocationSlot(entry.Slot)
		table := "-T root "
		if entry.Key.Prefix {
			table = ""
		}
		var action string
		switch entry.Key.Action.Kind {
		case KeyPopup:
			action = `display-popup -E -w 90% -h 85% "exec ` + tmt + ` ops ui --popup"`
		case KeySplit:
			action = `split-window -h "exec ` + tmt + ` ops ui"`
		case KeyBack:
			action = `run-shell "` + tmt + ` ops squad back"`
		case KeyLead:
			action = `run-shell "TMUX_PANE=#{pane_id} ` + tmt + ` ops squad jump --lead"`
		default:
			action = `run-shell -b "TMUX_PANE=#{pane_id} ` + tmt + ` ops hotkeys invoke ` + command + `"`
		}
		b.WriteString(`bind-key -N "` + hotkeyNote + " " + entry.Slot + `" ` + table + entry.Key.Key + " " + action + "\n")
	}
	return b.String(), nil
}

func hotkeyOwnedLine(file string) (string, *SquadError) {
	quoted, err := hotkeyQuoted(file)
	if err != nil {
		return "", err
	}
	return "source-file -q " + quoted + " " + hotkeyMark, nil
}

// hotkeyCandidates are the tmux configurations tmux itself reads, in order.
func hotkeyCandidates(home, xdg string) []string {
	paths := []string{filepath.Join(home, ".tmux.conf")}
	if filepath.IsAbs(xdg) {
		paths = append(paths, filepath.Join(xdg, "tmux/tmux.conf"))
	}
	if config := filepath.Join(home, ".config/tmux/tmux.conf"); !slices.Contains(paths, config) {
		paths = append(paths, config)
	}
	return paths
}

func rustLines(text string) []string {
	if text == "" {
		return nil
	}
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	for i, line := range lines {
		lines[i] = strings.TrimSuffix(line, "\r")
	}
	return lines
}

func containsLine(text, line string) bool { return slices.Contains(rustLines(text), line) }

type fileKey struct {
	prefix    bool
	key, line string
}

// fileKeys are the prefix- and root-table keys a tmux file binds.
func fileKeys(text string) []fileKey {
	var found []fileKey
	for _, line := range rustLines(text) {
		words := strings.Fields(line)
		if len(words) == 0 || words[0] != "bind" && words[0] != "bind-key" {
			continue
		}
		table := "prefix"
		next := func(i *int) string {
			*i++
			if *i < len(words) {
				return words[*i]
			}
			return ""
		}
		for i := 1; i < len(words); i++ {
			word := words[i]
			switch {
			case word == "-T":
				table = next(&i)
			case word == "-N":
				// A quoted note may span words.
				note := next(&i)
				if strings.HasPrefix(note, `"`) && !(len(note) > 1 && strings.HasSuffix(note, `"`)) {
					for i+1 < len(words) {
						i++
						if strings.HasSuffix(words[i], `"`) {
							break
						}
					}
				}
			case word == "-n":
				table = "root"
			case strings.HasPrefix(word, "-") && len(word) > 1:
			default:
				if table == "prefix" || table == "root" {
					found = append(found, fileKey{table == "prefix", strings.Trim(word, `"`), strings.TrimSpace(line)})
				}
				i = len(words)
			}
		}
	}
	return found
}

type liveKey struct {
	prefix             bool
	key, note, command string
}

func (l liveKey) matches(binding *DriverKey) bool {
	return l.prefix == binding.Prefix && l.key == binding.Key
}

func splitWhitespace(text string) (string, string, bool) {
	index := strings.IndexFunc(text, unicode.IsSpace)
	if index < 0 {
		return "", "", false
	}
	_, size := utf8.DecodeRuneInString(text[index:])
	return text[:index], text[index+size:], true
}

func parseLiveKeys(prefix bool, notes, commands string) []liveKey {
	table := "-T root"
	if prefix {
		table = "-T prefix"
	}
	noted := map[string]string{}
	for _, line := range rustLines(notes) {
		if key, note, ok := splitWhitespace(strings.TrimLeftFunc(line, unicode.IsSpace)); ok {
			noted[key] = strings.TrimSpace(note)
		}
	}
	var live []liveKey
	for _, line := range rustLines(commands) {
		_, bound, ok := strings.Cut(line, table)
		if !ok {
			continue
		}
		key, command, ok := splitWhitespace(strings.TrimLeftFunc(bound, unicode.IsSpace))
		if !ok {
			continue
		}
		live = append(live, liveKey{prefix, key, noted[key], strings.TrimSpace(command)})
	}
	return live
}

func hotkeyTmux(socket string, args ...string) (string, *SquadError) {
	program, ok := invoke.FindExecutable("tmux", invoke.Getenv("PATH"))
	if !ok {
		program = "tmux"
	}
	run, err := runBounded(program, append([]string{"-S", socket}, args...), nil, 5*time.Second, 1024*1024)
	if err != nil {
		return "", hotkeyFailed("tmux did not respond.")
	}
	if !run.success {
		return "", hotkeyFailed("tmux " + strings.Join(args, " ") + " failed.")
	}
	return strings.ToValidUTF8(run.stdout, "�"), nil
}

func serverKeys(socket string) ([]liveKey, *SquadError) {
	var live []liveKey
	for _, table := range []string{"prefix", "root"} {
		notes, err := hotkeyTmux(socket, "list-keys", "-N", "-P", "", "-T", table)
		if err != nil {
			return nil, err
		}
		commands, err := hotkeyTmux(socket, "list-keys", "-T", table)
		if err != nil {
			return nil, err
		}
		live = append(live, parseLiveKeys(table == "prefix", notes, commands)...)
	}
	return live, nil
}

type tmuxFile struct{ path, text string }

func boundElsewhere(binding *DriverKey, files []tmuxFile, server []liveKey) []string {
	table := "root"
	if binding.Prefix {
		table = "prefix"
	}
	var found []string
	for _, file := range files {
		for _, key := range fileKeys(file.text) {
			if key.prefix == binding.Prefix && key.key == binding.Key {
				found = append(found, table+" "+binding.Key+" in "+file.path+": "+key.line)
			}
		}
	}
	for _, live := range server {
		if live.matches(binding) && !ownedNote(live.note) {
			found = append(found, table+" "+binding.Key+" on the running server: "+live.command)
		}
	}
	return found
}

func staleKey(keys DriverKeys, live liveKey) bool {
	if !ownedNote(live.note) {
		return false
	}
	for _, entry := range keys.Entries() {
		if live.matches(entry.Key) {
			return false
		}
	}
	return true
}

func unbindKey(socket string, live liveKey) *SquadError {
	table := "root"
	if live.prefix {
		table = "prefix"
	}
	_, err := hotkeyTmux(socket, "unbind-key", "-T", table, live.key)
	return err
}

func hotkeyCollisions(keys DriverKeys, files []tmuxFile, server []liveKey) []string {
	var found []string
	for _, entry := range keys.Entries() {
		found = append(found, boundElsewhere(entry.Key, files, server)...)
	}
	return found
}

func readOptional(path string) ([]byte, *SquadError) {
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		return data, nil
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil
	}
	return nil, hotkeyFailed("Could not read " + path + ": " + rustIOError(err))
}

// readGenerated reads ops.tmux.conf, refusing anything Ops did not write.
func readGenerated(path string) ([]byte, *SquadError) {
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil
	case err != nil:
		return nil, hotkeyFailed("Could not inspect " + path + ": " + rustIOError(err))
	case !info.Mode().IsRegular():
		return nil, hotkeyRefused(path + " must be a regular file generated by Ops.")
	}
	data, serr := readOptional(path)
	if serr != nil || data == nil {
		return nil, serr
	}
	if len(data) == 0 || bytes.HasPrefix(data, []byte(hotkeyGenerated)) {
		return data, nil
	}
	return nil, hotkeyRefused(path + " must be a regular file generated by Ops.")
}

// publishHotkeys replaces path with text when it still holds expected.
func publishHotkeys(path string, expected []byte, text string) *SquadError {
	var refusal *SquadError
	err := cacheReplaceIf(path, []byte(text), func() error {
		current, err := readGenerated(path)
		switch {
		case err != nil:
			refusal = err
		case bytes.Equal(current, expected) && (current == nil) == (expected == nil):
			return nil
		default:
			refusal = newError("SQUAD_CONFIG_CHANGED", path+" changed after the plan was shown. Run the command again.")
		}
		return errors.New("hotkey file changed")
	})
	if err == nil {
		return nil
	}
	if refusal != nil {
		return refusal
	}
	return hotkeyFailed("Could not write " + path + ": " + rustIOError(err) + ". See hotkeys install --print for the setup instructions.")
}

type hotkeyCandidate struct {
	path string
	data []byte
}

type hotkeyPlan struct {
	keys                              DriverKeys
	squadFile, formerFile, formerLine string
	bindings, line                    string
	candidates                        []hotkeyCandidate
	target                            string
	socket                            string
	server                            []liveKey
	skipped                           []string
}

func (p *hotkeyPlan) files() []tmuxFile {
	var files []tmuxFile
	for _, candidate := range p.candidates {
		if candidate.data != nil {
			files = append(files, tmuxFile{candidate.path, strings.ToValidUTF8(string(candidate.data), "�")})
		}
	}
	return files
}

func planHotkeys(core *Core, config *Config, given *string) (*hotkeyPlan, *SquadError) {
	explicit := ""
	if given != nil {
		explicit = *given
	}
	keys, err := config.DriverKeys(KeyTmux)
	if err != nil {
		return nil, err
	}
	squadFile := filepath.Join(filepath.Dir(config.Path()), hotkeyFile)
	formerFile := filepath.Join(filepath.Dir(squadFile), hotkeyFormerFile)
	formerQuoted, err := hotkeyQuoted(formerFile)
	if err != nil {
		return nil, err
	}
	tmt := hotkeyLauncher(core.Executable(), invoke.Getenv("PATH"))
	home, ok := invoke.LookupEnv("HOME")
	if !ok || !filepath.IsAbs(home) {
		return nil, hotkeyRefused("HOME must be an absolute path.")
	}
	paths := hotkeyCandidates(home, invoke.Getenv("XDG_CONFIG_HOME"))
	if given != nil {
		if !filepath.IsAbs(explicit) {
			return nil, hotkeyRefused("--config must be an absolute path.")
		}
		paths = slices.DeleteFunc(paths, func(path string) bool { return path == explicit })
		paths = append([]string{explicit}, paths...)
	}
	plan := &hotkeyPlan{squadFile: squadFile, formerFile: formerFile, formerLine: "source-file -q " + formerQuoted + " " + hotkeyFormerMark}
	for _, path := range paths {
		data, err := readOptional(path)
		if err != nil {
			return nil, err
		}
		plan.candidates = append(plan.candidates, hotkeyCandidate{path, data})
	}
	plan.target = explicit
	if given == nil {
		plan.target = filepath.Join(home, ".tmux.conf")
		for _, candidate := range plan.candidates {
			if candidate.data != nil {
				plan.target = candidate.path
				break
			}
		}
	}
	if plan.socket = tmuxSocket(); plan.socket != "" {
		if plan.server, err = serverKeys(plan.socket); err != nil {
			return nil, err
		}
	}
	if plan.line, err = hotkeyOwnedLine(squadFile); err != nil {
		return nil, err
	}
	// The default back key gives way to a key the user already binds.
	if keys.Back != nil && !keys.BackChosen {
		if plan.skipped = boundElsewhere(keys.Back, plan.files(), plan.server); len(plan.skipped) > 0 {
			keys.Back = nil
		}
	}
	if plan.bindings, err = hotkeyBindings(keys, tmt); err != nil {
		return nil, err
	}
	plan.keys = keys
	return plan, nil
}

func keysDocument(keys DriverKeys) *Object {
	key := func(binding *DriverKey) any {
		if binding == nil {
			return nil
		}
		return binding.Key
	}
	document := Obj("popup", key(keys.Popup), "pane", key(keys.Pane), "back", key(keys.Back))
	if keys.Lead != nil {
		document.Set("lead", keys.Lead.Key)
	}
	return document
}

func stringsDocument(values []string) []any {
	items := make([]any, len(values))
	for i, value := range values {
		items[i] = value
	}
	return items
}

func hotkeysTaken(collisions []string) *SquadError {
	return hintedError("SQUAD_HOTKEY_TAKEN", "Nothing was changed: "+strings.Join(collisions, "; ")+".", " ", "Choose other keys under [tmux] in ops.toml.")
}

func skippedText(skipped []string) string {
	if len(skipped) == 0 {
		return ""
	}
	return "\n  leave out the back key, which you already bind (" + strings.Join(skipped, "; ") + "); choose one with [tmux] back in ops.toml"
}

// InstallHotkeys writes ops.tmux.conf and loads it into the running server.
func InstallHotkeys(core *Core, config *Config, explicit *string, print bool, consent Consent, asker asker) (Outcome, *SquadError) {
	plan, err := planHotkeys(core, config, explicit)
	if err != nil {
		return Outcome{}, err
	}
	exists := false
	for _, candidate := range plan.candidates {
		exists = exists || candidate.path == plan.target && candidate.data != nil
	}
	initial := hotkeyCollisions(plan.keys, plan.files(), plan.server)
	document := Obj("target", plan.target, "targetExists", exists, "line", plan.line, "squadFile", plan.squadFile,
		"bindings", plan.bindings, "keys", keysDocument(plan.keys), "loadsRunningServer", plan.socket != "",
		"collisions", stringsDocument(initial), "skipped", stringsDocument(plan.skipped))
	if print {
		return done(document), nil
	}
	if len(initial) > 0 {
		return Outcome{}, hotkeysTaken(initial)
	}
	previous, err := readGenerated(plan.squadFile)
	if err != nil {
		return Outcome{}, err
	}
	current := previous != nil && string(previous) == plan.bindings
	onServer := true
	if plan.socket != "" {
		for _, entry := range plan.keys.Entries() {
			found := false
			for _, live := range plan.server {
				found = found || live.matches(entry.Key) && ownedNote(live.note)
			}
			onServer = onServer && found
		}
		for _, live := range plan.server {
			onServer = onServer && !staleKey(plan.keys, live)
		}
	}
	document.Set("installed", true)
	document.Set("changed", !current || !onServer)
	if current && onServer {
		return done(document), nil
	}
	summary := "tmt ops hotkeys will write " + plan.squadFile + ".\n  For future tmux sessions, add this line to " + plan.target + ":\n    " + plan.line
	if plan.socket != "" {
		summary += "\n  Ops will load its generated bindings into the running server."
	}
	if err := asker.ask(consent, summary+skippedText(plan.skipped), "Install these tmux hotkeys?"); err != nil {
		return Outcome{}, err
	}
	var files []tmuxFile
	for _, candidate := range plan.candidates {
		data, err := readOptional(candidate.path)
		if err != nil {
			return Outcome{}, err
		}
		if data != nil {
			files = append(files, tmuxFile{candidate.path, strings.ToValidUTF8(string(data), "�")})
		}
	}
	var live []liveKey
	if plan.socket != "" {
		if live, err = serverKeys(plan.socket); err != nil {
			return Outcome{}, err
		}
	}
	if collisions := hotkeyCollisions(plan.keys, files, live); len(collisions) > 0 {
		return Outcome{}, hotkeysTaken(collisions)
	}
	if !current {
		if err := publishHotkeys(plan.squadFile, previous, plan.bindings); err != nil {
			return Outcome{}, err
		}
	}
	if plan.socket != "" {
		if _, err := hotkeyTmux(plan.socket, "source-file", plan.squadFile); err != nil {
			return Outcome{}, err
		}
		loaded, err := serverKeys(plan.socket)
		if err != nil {
			return Outcome{}, err
		}
		for _, key := range loaded {
			if staleKey(plan.keys, key) {
				if err := unbindKey(plan.socket, key); err != nil {
					return Outcome{}, err
				}
			}
		}
	}
	return done(document), nil
}

// RemoveHotkeys empties ops.tmux.conf and unbinds Ops keys on the server.
func RemoveHotkeys(core *Core, config *Config, consent Consent, asker asker) (Outcome, *SquadError) {
	plan, err := planHotkeys(core, config, nil)
	if err != nil {
		return Outcome{}, err
	}
	previous, err := readGenerated(plan.squadFile)
	if err != nil {
		return Outcome{}, err
	}
	current := len(previous) > 0
	ours := slices.ContainsFunc(plan.server, func(live liveKey) bool { return ownedNote(live.note) })
	if !current && !ours {
		return done(Obj("removed", []any{}, "unbound", []any{}, "changed", false)), nil
	}
	summary := "tmt ops hotkeys will disable " + plan.squadFile + " and unbind its keys on this server.\n  You can remove this line from your tmux configuration:\n    " + plan.line
	if err := asker.ask(consent, summary, "Remove these tmux hotkeys?"); err != nil {
		return Outcome{}, err
	}
	if current {
		if err := publishHotkeys(plan.squadFile, previous, ""); err != nil {
			return Outcome{}, err
		}
	}
	unbound := []any{}
	if plan.socket != "" {
		live, err := serverKeys(plan.socket)
		if err != nil {
			return Outcome{}, err
		}
		for _, key := range live {
			if ownedNote(key.note) {
				if err := unbindKey(plan.socket, key); err != nil {
					return Outcome{}, err
				}
				unbound = append(unbound, key.key)
			}
		}
	}
	removed := []any{}
	if current {
		removed = append(removed, plan.squadFile)
	}
	return done(Obj("removed", removed, "unbound", unbound, "changed", true)), nil
}

// recordedLauncher is the tmt path a generated file runs.
func recordedLauncher(bindings string) (string, bool) {
	start := strings.Index(bindings, "# launcher '")
	if start >= 0 {
		start += len("# launcher '")
	} else if start = strings.Index(bindings, "exec '"); start >= 0 {
		start += len("exec '")
	} else {
		return "", false
	}
	end := strings.IndexByte(bindings[start:], '\'')
	if end < 0 {
		return "", false
	}
	return bindings[start : start+end], true
}

// HotkeysReport is `hotkeys show`: what is installed and whether it is current.
func HotkeysReport(core *Core, config *Config) (Outcome, *SquadError) {
	plan, err := planHotkeys(core, config, nil)
	if err != nil {
		return Outcome{}, err
	}
	generated, err := readGenerated(plan.squadFile)
	if err != nil {
		return Outcome{}, err
	}
	former, err := readOptional(plan.formerFile)
	if err != nil {
		return Outcome{}, err
	}
	sourced := []any{}
	for _, candidate := range plan.candidates {
		text := strings.ToValidUTF8(string(candidate.data), "�")
		if len(generated) > 0 && containsLine(text, plan.line) || len(former) > 0 && containsLine(text, plan.formerLine) {
			sourced = append(sourced, candidate.path)
		}
	}
	var written *string
	if generated != nil {
		text := strings.ToValidUTF8(string(generated), "�")
		written = &text
	} else if former != nil {
		text := strings.ToValidUTF8(string(former), "�")
		written = &text
	}
	var executable, executableExists any
	if written != nil {
		if path, ok := recordedLauncher(*written); ok {
			_, statErr := os.Stat(path)
			executable, executableExists = path, statErr == nil
		}
	}
	keys := []any{}
	for _, live := range plan.server {
		if ownedNote(live.note) {
			keys = append(keys, live.key)
		}
	}
	return done(Obj("installed", len(sourced) > 0 || len(keys) > 0, "sourcedFrom", sourced, "squadFile", plan.squadFile,
		"keys", keysDocument(plan.keys), "current", written != nil && *written == plan.bindings, "executable", executable,
		"executableExists", executableExists, "serverKeys", keys, "skipped", stringsDocument(plan.skipped))), nil
}

// InvokeHotkey runs one configured key from a tmux or Herdr pane.
func InvokeHotkey(core *Core, config *Config, slot string) (Outcome, *SquadError) {
	driver := CurrentKeyDriver()
	if driver == KeyHosted {
		return Outcome{}, hotkeyRefused("Run this key from a tmux or Herdr pane.")
	}
	keys, err := config.DriverKeys(driver)
	if err != nil {
		return Outcome{}, err
	}
	var action *KeyAction
	for _, entry := range keys.Entries() {
		if invocationSlot(entry.Slot) == slot {
			action = &entry.Key.Action
			break
		}
	}
	if action == nil {
		return Outcome{}, hotkeyRefused("This Ops key is disabled.")
	}
	switch action.Kind {
	case KeyGoToBoard:
		return goToBoard(core)
	case KeyPopup:
		return openBoardFromKey(core, true)
	case KeySplit:
		return openBoardFromKey(core, false)
	case KeyLead:
		squad, err := CallerSquad(core, nil)
		if err != nil {
			return Outcome{}, err
		}
		outcome, err := JumpLead(core, squad, config)
		if err != nil {
			return Outcome{}, err
		}
		return done(Obj("hotkeyAction", "lead", "jump", outcome.Document)), nil
	case KeyBack:
		focus, err := backFocus(core)
		if err != nil {
			return Outcome{}, err
		}
		var pane any
		if focus != nil {
			pane = focus.pane
		}
		return done(Obj("hotkeyAction", "back", "pane", pane)), nil
	}
	if err := spawnDetached(action.Command); err != nil {
		return Outcome{}, hotkeyFailed(err.Error())
	}
	return done(Obj("hotkeyAction", "command")), nil
}

// hotkeysText is main.rs hotkeys_text.
func hotkeysText(document any, term clistyle.Terminal) string {
	text := func(value any) string { s, _ := Str(value); return s }
	success := func(message string) string {
		var b strings.Builder
		clistyle.WriteSuccess(&b, term, message)
		return b.String()
	}
	skipped, _ := Arr(Path(document, "skipped"))
	if action, ok := Str(Path(document, "hotkeyAction")); ok {
		message := "Started the configured command."
		switch {
		case action == "go-to-board":
			message = "Focused the Ops board."
		case action == "popup" || action == "split":
			message = "Opened the Ops board."
		case action == "lead":
			message = "Focused the squad lead."
		case action == "back" && Path(document, "pane") == nil:
			message = "Nothing to go back to."
		case action == "back":
			message = "Returned to the previous pane."
		}
		return success(message)
	}
	object, _ := document.(*Object)
	if _, isText := Path(document, "bindings").(string); isText && Path(document, "installed") == nil {
		out := "# " + text(Path(document, "squadFile")) + "\n" + text(Path(document, "bindings")) + "\n# add to " + text(Path(document, "target")) + ":\n" + text(Path(document, "line")) + "\n"
		for _, item := range skipped {
			if s, ok := item.(string); ok {
				out += "# back key left out, already bound: " + s + "\n"
			}
		}
		return out
	}
	if Path(document, "installed") == true && object != nil && object.Has("changed") {
		if Path(document, "changed") == true {
			return success("Saved " + text(Path(document, "squadFile")) + ". For future sessions, add this line to " + text(Path(document, "target")) + ":\n" + text(Path(document, "line")))
		}
		return "Bindings are current. To load them at tmux startup, add this line to " + text(Path(document, "target")) + ":\n" + text(Path(document, "line")) + "\n"
	}
	if object != nil && object.Has("removed") {
		if Path(document, "changed") == true {
			return success("Removed Ops hotkeys (" + Encode(Path(document, "removed")) + ")")
		}
		return "No Ops hotkeys were installed; nothing changed.\n"
	}
	home := invoke.Getenv("HOME")
	shown := func(value any) string { return clistyle.HomePath(text(value), home) }
	table := clistyle.NewTable(clistyle.ColumnFixed, clistyle.ColumnDetail)
	row := func(label, value string) {
		table.AddRow(clistyle.Cell{Text: label, Token: clistyle.TokenDim}, clistyle.Cell{Text: value})
	}
	installed := "no"
	if Path(document, "installed") == true {
		installed = "yes"
	}
	row("installed", installed)
	back := ""
	if key, ok := Str(Path(document, "keys", "back")); ok {
		back = ", back " + key
	}
	row("keys", "popup "+text(Path(document, "keys", "popup"))+", pane "+text(Path(document, "keys", "pane"))+back)
	outOfDate := " (out of date)"
	if Path(document, "current") == true {
		outOfDate = ""
	}
	row("ops file", shown(Path(document, "squadFile"))+outOfDate)
	for _, item := range skipped {
		if s, ok := item.(string); ok {
			row("left out", "back, already bound: "+s)
		}
	}
	if Path(document, "executableExists") == false {
		row("tmt", shown(Path(document, "executable"))+" (no longer exists)")
	}
	hint := ""
	if Path(document, "current") != true || Path(document, "executableExists") == false {
		hint = "tmt ops hotkeys install"
	}
	var b strings.Builder
	clistyle.WriteList(&b, term, []clistyle.ListSection{{Title: "hotkeys", Rows: table, Hint: hint}})
	return b.String()
}

// runHotkeys dispatches install, rm, show and invoke after config loads.
func (a *app) runHotkeys(sub *Matches) int {
	action := sub.Command.Spec.Name
	outcome, err := func() (Outcome, *SquadError) {
		core, err := discoverCore()
		if err != nil {
			return Outcome{}, err
		}
		config, err := LoadConfig(core)
		if err != nil {
			return Outcome{}, err
		}
		if err := MigrateMe(core, config); err != nil {
			return Outcome{}, err
		}
		switch action {
		case "install":
			var explicit *string
			if value, ok := sub.Value("config"); ok {
				explicit = &value
			}
			return InstallHotkeys(core, config, explicit, sub.Flag("print"), a.consent(sub), a.asker())
		case "rm":
			return RemoveHotkeys(core, config, a.consent(sub), a.asker())
		case "invoke":
			slot, _ := sub.Value("slot")
			return InvokeHotkey(core, config, slot)
		}
		return HotkeysReport(core, config)
	}()
	return a.finishOutcome(outcome, err, func(term clistyle.Terminal) string {
		return hotkeysText(outcome.Document, term)
	}, nil)
}
