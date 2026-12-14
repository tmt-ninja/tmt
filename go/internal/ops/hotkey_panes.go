package ops

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

// Finding and opening the Ops board from a key (hotkeys/panes.rs).

// boardPane is one registered board: the pane a running board draws in.
type boardPane struct {
	server, pane string
	pid          uint32
	room         *string
	lastUse      uint64
}

type boardRegistration struct {
	path  string
	board boardPane
	used  time.Time
}

// RegisterPane advertises only a verified foreground board, never a popup.
// The first launch room stays fixed as the selection moves.
func (b *BoardSession) RegisterPane(core *Core) {
	dir := cacheDirectory("board-panes")
	if b.app.popup || dir == "" {
		return
	}
	host := currentBoardHost(core)
	if host == nil {
		return
	}
	pane, ok := host.invokingPane()
	if !ok || pane == "" {
		return
	}
	if host.herdr != "" {
		pane, _ = Str(Path(herdrPane(pane), "terminal_id"))
	}
	board := boardPane{server: host.server(), pane: pane, pid: uint32(os.Getpid())}
	if scope := b.app.workspace.Visibility.Scope; len(scope) > 0 {
		board.room = ptr(scope[0])
	}
	if !host.live(board) {
		return
	}
	b.registration = &boardRegistration{path: filepath.Join(dir, strconv.Itoa(os.Getpid())+".json"), board: board}
	b.registration.touch()
}

func (r *boardRegistration) touch() {
	r.used = time.Now()
	var room any
	if r.board.room != nil {
		room = *r.board.room
	}
	doc := Obj("server", r.board.server, "pane", r.board.pane, "pid", uint64(r.board.pid), "room", room, "last_use", nowMS())
	_ = cacheReplace(r.path, []byte(Encode(doc)))
}

func decodeBoardPane(value any) (boardPane, bool) {
	server, ok1 := Str(Path(value, "server"))
	pane, ok2 := Str(Path(value, "pane"))
	pid, ok3 := U64(Path(value, "pid"))
	lastUse, ok4 := U64(Path(value, "last_use"))
	if !ok1 || !ok2 || !ok3 || !ok4 || pid > 1<<32-1 {
		return boardPane{}, false
	}
	board := boardPane{server: server, pane: pane, pid: uint32(pid), lastUse: lastUse}
	if room, ok := Str(Path(value, "room")); ok {
		board.room = &room
	}
	return board, true
}

// boardHost is the terminal server the key ran in: tmux or Herdr.
type boardHost struct {
	tmuxSocket string
	ownerPID   uint32
	herdr      string
}

func currentBoardHost(core *Core) *boardHost {
	if socket := tmuxSocket(); socket != "" {
		text, err := hotkeyTmux(socket, "display-message", "-p", "#{pid}")
		if err != nil {
			return nil
		}
		pid, perr := strconv.ParseUint(strings.TrimSpace(text), 10, 32)
		if perr != nil {
			return nil
		}
		return &boardHost{tmuxSocket: socket, ownerPID: uint32(pid)}
	}
	if _, ok := invoke.LookupEnv("HERDR_SOCKET_PATH"); !ok {
		return nil
	}
	client, err := core.JSON("focus", "--client")
	if err != nil {
		return nil
	}
	name, _ := Str(Path(client, "client"))
	server, ok := strings.CutPrefix(name, "herdr:")
	if !ok {
		return nil
	}
	return &boardHost{herdr: "herdr:" + server}
}

func (h *boardHost) server() string {
	if h.herdr != "" {
		return h.herdr
	}
	return "tmux:" + strconv.FormatUint(uint64(h.ownerPID), 10) + "@" + h.tmuxSocket
}

func (h *boardHost) invokingPane() (string, bool) {
	if h.herdr != "" {
		return invoke.LookupEnv("HERDR_PANE_ID")
	}
	return invoke.LookupEnv("TMUX_PANE")
}

// keyOrigin is the Herdr pane the key was pressed in.
func (h *boardHost) keyOrigin() any {
	if h.herdr == "" {
		return nil
	}
	source, ok := invoke.LookupEnv("HERDR_ACTIVE_PANE_ID")
	if !ok {
		return nil
	}
	pane := herdrPane(source)
	if id, _ := Str(Path(pane, "pane_id")); id != source {
		return nil
	}
	return pane
}

func (h *boardHost) live(board boardPane) bool {
	if board.pid <= 1 || board.pane == "" {
		return false
	}
	if h.herdr != "" {
		target, ok := Str(Path(herdrPane(board.pane), "pane_id"))
		if !ok {
			return false
		}
		info := Path(herdrCommand("pane", "process-info", "--pane", target), "process_info")
		processes, _ := Arr(Path(info, "foreground_processes"))
		if Path(info, "pane_id") != target {
			return false
		}
		for _, process := range processes {
			pid, _ := U64(Path(process, "pid"))
			name, ok := Str(Path(process, "name"))
			if pid == uint64(board.pid) && ok && isBoardCommand(name) {
				return true
			}
		}
		return false
	}
	id, ok := strings.CutPrefix(board.pane, "%")
	if !ok || id == "" || strings.IndexFunc(id, func(c rune) bool { return c < '0' || c > '9' }) >= 0 {
		return false
	}
	text, err := hotkeyTmux(h.tmuxSocket, "display-message", "-p", "-t", board.pane, "#{pane_id}|#{pid}|#{pane_pid}|#{pane_dead}")
	if err != nil {
		return false
	}
	fields := strings.Split(strings.TrimSpace(text), "|")
	if len(fields) != 4 || fields[3] != "0" || fields[0] != board.pane {
		return false
	}
	server, serr := strconv.ParseUint(fields[1], 10, 32)
	shell, perr := strconv.ParseUint(fields[2], 10, 32)
	return serr == nil && uint32(server) == h.ownerPID && perr == nil && liveTmuxProcess(board.pid, uint32(shell))
}

func isBoardCommand(command string) bool { return filepath.Base(command) == "tmt-ops" && command != "" }

// liveTmuxProcess: the board runs in the foreground of the pane shell's tty.
func liveTmuxProcess(board, shell uint32) bool {
	process := func(pid uint32) (string, bool) {
		return readCommand("ps", "-p", strconv.FormatUint(uint64(pid), 10), "-o", "tty=,stat=,comm=")
	}
	line, ok := process(board)
	if !ok {
		return false
	}
	tty, rest, ok := splitWhitespace(strings.TrimLeftFunc(line, unicode.IsSpace))
	if !ok {
		return false
	}
	state, command, ok := splitWhitespace(strings.TrimLeftFunc(rest, unicode.IsSpace))
	if !ok || tty == "?" || tty == "??" || !strings.Contains(state, "+") || !isBoardCommand(strings.TrimSpace(command)) {
		return false
	}
	shellLine, ok := process(shell)
	fields := strings.Fields(shellLine)
	return ok && len(fields) > 0 && fields[0] == tty
}

func readCommand(program string, args ...string) (string, bool) {
	if found, ok := invoke.FindExecutable(program, invoke.Getenv("PATH")); ok {
		program = found
	}
	run, err := runBounded(program, args, nil, 2*time.Second, 128*1024)
	if err != nil || !run.success || !utf8Valid(run.stdout) {
		return "", false
	}
	return run.stdout, true
}

func herdrCommand(args ...string) any {
	output, ok := readCommand("herdr", args...)
	if !ok {
		return nil
	}
	value, err := Decode([]byte(output))
	if err != nil {
		return nil
	}
	object, _ := value.(*Object)
	if object == nil {
		return nil
	}
	return object.Get("result")
}

// herdrPane resolves a pane name or a terminal ID on this Herdr server.
func herdrPane(selector string) any {
	panes, _ := Arr(Path(herdrCommand("pane", "list"), "panes"))
	for _, pane := range panes {
		if Path(pane, "pane_id") == selector || Path(pane, "terminal_id") == selector {
			return pane
		}
	}
	return nil
}

// callerRooms are the rooms of the identity that pressed the key.
func callerRooms(core *Core, host *boardHost) []string {
	identity := ""
	if origin := host.keyOrigin(); origin != nil {
		pane, ok := Str(Path(origin, "terminal_id"))
		if listed, err := core.JSON("ls"); ok && err == nil {
			identities, _ := Arr(Path(listed, "identities"))
			var matches []any
			for _, member := range identities {
				if Path(member, "pane") == pane && Path(member, "presence") == "active" {
					matches = append(matches, member)
				}
			}
			if len(matches) == 1 {
				identity, _ = Str(Path(matches[0], "id"))
			}
		}
	} else if caller, err := CallerIdentity(core); err == nil && caller != nil {
		identity = caller.Me.ID
	}
	if identity == "" {
		return nil
	}
	squads, _ := ListSquads(core)
	var rooms []string
	for _, squad := range squads {
		roster, _, err := squad.RosterSnapshot(core, false)
		if err != nil {
			continue
		}
		if slices.ContainsFunc(roster, func(member *Member) bool { return member.ID == identity }) {
			rooms = append(rooms, squad.RoomID)
		}
	}
	return rooms
}

// rankBoards: the caller's own room first, then the most recently used.
func rankBoards(boards []boardPane, rooms []string) {
	key := func(b boardPane) (bool, uint64, uint32) {
		return b.room != nil && slices.Contains(rooms, *b.room), b.lastUse, b.pid
	}
	slices.SortStableFunc(boards, func(a, b boardPane) int {
		ar, al, ap := key(a)
		br, bl, bp := key(b)
		switch {
		case ar != br:
			if ar {
				return -1
			}
			return 1
		case al != bl:
			if al > bl {
				return -1
			}
			return 1
		case ap != bp:
			if ap > bp {
				return -1
			}
			return 1
		}
		return 0
	})
}

// readRegular is cache::read_regular: a bounded regular file, never a link.
func readRegular(path string, limit int64) ([]byte, bool) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, false
	}
	data, err := os.ReadFile(path)
	if err != nil || int64(len(data)) > limit {
		return nil, false
	}
	return data, true
}

// goToBoard focuses a live registered board on this server, else opens one.
func goToBoard(core *Core) (Outcome, *SquadError) {
	host := currentBoardHost(core)
	if host == nil {
		return Outcome{}, hotkeyRefused("Run Go to Ops from a tmux or Herdr pane.")
	}
	server := host.server()
	rooms := callerRooms(core, host)
	var candidates []boardPane
	if directory := cacheDirectory("board-panes"); directory != "" {
		entries, _ := os.ReadDir(directory)
		for _, entry := range entries[:min(len(entries), 256)] {
			path := filepath.Join(directory, entry.Name())
			if filepath.Ext(path) != ".json" {
				continue
			}
			data, ok := readRegular(path, 4096)
			if !ok {
				continue
			}
			value, err := Decode(data)
			if err != nil {
				continue
			}
			if board, ok := decodeBoardPane(value); ok && board.server == server {
				candidates = append(candidates, board)
			}
		}
	}
	rankBoards(candidates, rooms)
	for _, board := range candidates {
		if !host.live(board) {
			continue
		}
		focused, err := focusPane(core, board.pane)
		if err != nil {
			return Outcome{}, err
		}
		if focused.pane != board.pane {
			return Outcome{}, hotkeyFailed("The Ops board pane changed before focus.")
		}
		return done(Obj("hotkeyAction", "go-to-board", "pane", board.pane)), nil
	}
	return openBoard(core, host, true)
}

func openBoardFromKey(core *Core, popup bool) (Outcome, *SquadError) {
	host := currentBoardHost(core)
	if host == nil {
		return Outcome{}, hotkeyRefused("Run this key from a tmux or Herdr pane.")
	}
	return openBoard(core, host, popup)
}

func openBoard(core *Core, host *boardHost, popup bool) (Outcome, *SquadError) {
	launcher, err := hotkeyQuoted(hotkeyLauncher(core.Executable(), invoke.Getenv("PATH")))
	if err != nil {
		return Outcome{}, err
	}
	if host.herdr == "" {
		if !popup {
			pane, ok := host.invokingPane()
			if !ok {
				return Outcome{}, hotkeyRefused("No tmux pane is available.")
			}
			if _, err := hotkeyTmux(host.tmuxSocket, "split-window", "-h", "-t", pane, "exec "+launcher+" ops ui"); err != nil {
				return Outcome{}, err
			}
			return done(Obj("hotkeyAction", "split")), nil
		}
		shown, err := core.JSON("focus", "--client")
		if err != nil {
			return Outcome{}, err
		}
		client, _ := Str(Path(shown, "client"))
		if client == "" {
			return Outcome{}, hotkeyRefused("No tmux client is available.")
		}
		argv := []string{"tmux", "-S", host.tmuxSocket, "display-popup", "-c", client, "-E", "-w", "90%", "-h", "85%", "exec " + launcher + " ops ui --popup"}
		if err := spawnDetached(argv); err != nil {
			return Outcome{}, hotkeyFailed(err.Error())
		}
		return done(Obj("hotkeyAction", "popup")), nil
	}
	pane, ok := Str(Path(host.keyOrigin(), "pane_id"))
	if !ok {
		if pane, ok = host.invokingPane(); !ok {
			return Outcome{}, hotkeyRefused("No Herdr pane is available.")
		}
	}
	verified := herdrPane(pane)
	if verified == nil {
		return Outcome{}, hotkeyRefused("Could not verify the calling Herdr pane.")
	}
	name, ok := Str(Path(verified, "pane_id"))
	if !ok {
		return Outcome{}, hotkeyRefused("The calling Herdr pane has no name.")
	}
	split := herdrCommand("pane", "split", "--pane", name, "--direction", "right", "--focus")
	if split == nil {
		return Outcome{}, hotkeyFailed("Could not open a board split in Herdr.")
	}
	target, ok := Str(Path(split, "pane", "pane_id"))
	if !ok {
		if target, ok = Str(Path(split, "pane_id")); !ok {
			return Outcome{}, hotkeyFailed("Herdr returned no board pane.")
		}
	}
	// Keep the Herdr shell in Core's caller ancestry. The split may have a
	// different PATH, so launch the same Ops binary directly.
	self, serr := os.Executable()
	if serr != nil {
		return Outcome{}, hotkeyFailed("Could not locate the Ops executable.")
	}
	ops, err := hotkeyQuoted(self)
	if err != nil {
		return Outcome{}, err
	}
	if _, ok := readCommand("herdr", "pane", "run", target, "TMT_EXECUTABLE="+launcher+" "+ops+" ui"); !ok {
		return Outcome{}, hotkeyFailed("Could not start Ops in the Herdr split.")
	}
	if popup && herdrCommand("pane", "zoom", "--pane", target, "--on") == nil {
		return Outcome{}, hotkeyFailed("The board opened, but Herdr could not zoom it.")
	}
	action := "split"
	if popup {
		action = "popup"
	}
	return done(Obj("hotkeyAction", action)), nil
}

func utf8Valid(text string) bool { return strings.ToValidUTF8(text, "") == text }
