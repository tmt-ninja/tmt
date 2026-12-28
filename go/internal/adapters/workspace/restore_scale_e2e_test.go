package workspace

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// restoreScaleClaudeSource is a Claude stand-in that lives until its pane does.
// It reports its conversation through the real SessionStart callback, as Claude
// does, and names the one given with --resume.
const restoreScaleClaudeSource = `package main

import (
	"bufio"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func main() {
	var id [16]byte
	rand.Read(id[:])
	id[6], id[8] = id[6]&0x0f|0x40, id[8]&0x3f|0x80
	session, source := fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:]), "startup"
	for i, arg := range os.Args {
		if arg == "--resume" && i+1 < len(os.Args) {
			session, source = os.Args[i+1], "resume"
		}
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGHUP, syscall.SIGTERM, syscall.SIGINT)
	body, _ := json.Marshal(map[string]string{"hook_event_name": "SessionStart", "source": source, "session_id": session})
	self, _ := os.Executable()
	// A conversation named in this file cannot be opened.
	if broken, err := os.ReadFile(self + ".broken"); err == nil && source == "resume" && string(broken) == session {
		fmt.Println("the provider is broken")
		os.Exit(1)
	}
	core, _ := os.ReadFile(self + ".json")
	hook := exec.Command(strings.Trim(string(core), "\""), "__hook", "claude")
	hook.Env = append(os.Environ(), "CLAUDE_PID="+strconv.Itoa(os.Getpid()))
	hook.Stdin = strings.NewReader(string(body))
	out, err := hook.CombinedOutput()
	fmt.Printf("fake claude %s %s hook=%v %s\n", source, session, err, out)
	// Like the real program, it ends when a stop types /exit.
	go func() {
		for lines := bufio.NewScanner(os.Stdin); lines.Scan(); {
			if strings.HasSuffix(lines.Text(), "/exit") {
				stop <- syscall.SIGTERM
			}
		}
	}()
	// The first one to claim the file outlives its terminal, until it is killed.
	if <-stop == syscall.SIGHUP && os.Rename(self+".deaf", self+".deaf-"+strconv.Itoa(os.Getpid())) == nil {
		for range stop {
		}
	}
	if _, err := os.Stat(self + ".slow"); err == nil {
		time.Sleep(1500 * time.Millisecond)
	}
}
`

// restoreScaleBoardSource is a foreground extension that lives until its pane does.
const restoreScaleBoardSource = `package main

import (
	"os"
	"os/signal"
	"syscall"
)

func main() {
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGHUP, syscall.SIGTERM, syscall.SIGINT)
	<-stop
}
`

// scaleTeam is a workspace of the size and shape a real team runs.
type scaleTeam struct {
	w       *restoreWorld
	members []string
	board   string // its pane
}

// scaleSessions names each saved session with its window count. Names carry
// the emoji and spaces people use.
var scaleSessions = []struct {
	name    string
	windows int
}{{"🐦 managers", 8}, {"core", 7}, {"gui", 6}, {"tui", 5}, {"infra", 4}, {"web ops", 3}, {"misc", 2}}

const scaleMembers, scalePanes = 22, 37

const scaleOpsPackage = "github.com/tmt-ninja/tmt/go/cmd/tmt-ops"

func newScaleTeam(t *testing.T, w *restoreWorld) *scaleTeam {
	t.Helper()
	if err := os.WriteFile(filepath.Join(w.root, "home", ".bashrc"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	w.install(w.restoreProgram("claude", restoreScaleClaudeSource), "claude", w.rt.executable)
	if err := clitest.CopyBuild(w.ctx, filepath.Join(w.wrapperDir, "tmt-ops"), scaleOpsPackage); err != nil {
		t.Fatal(err)
	}
	w.install(w.restoreProgram("tmt-workspace-board", restoreScaleBoardSource), "tmt-workspace-board", nil)
	for name, value := range map[string]string{"HOME": filepath.Join(w.root, "home"), w.rt.homeKey: w.globalDir,
		"CLAUDE_CONFIG_DIR": filepath.Join(w.root, "home", ".claude"), "TMT_DIGEST_PRICING_URL": "off",
		// A provider callback that ran out of time says so in the pane.
		"TMT_HOOK_DEBUG": "1"} {
		w.tmux("set-environment", "-g", name, value)
	}
	team := &scaleTeam{w: w}
	var panes []string
	for _, session := range scaleSessions {
		for index := range session.windows {
			dir := filepath.Join(w.workspace, strings.ReplaceAll(session.name, " ", "-"), fmt.Sprint(index))
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			args := []string{"new-window", "-d", "-t", "=" + session.name + ":", "-c", dir, "-n", fmt.Sprintf("w%d", index)}
			if index == 0 {
				args = []string{"new-session", "-d", "-s", session.name, "-x", "210", "-y", "59", "-c", dir, "-n", "w0"}
			}
			panes = append(panes, w.tmuxTrim(append(args, "-P", "-F", "#{pane_id}", "-e", "PATH="+w.paneEnv)...))
		}
	}
	for _, target := range []string{panes[0], panes[8]} {
		panes = append(panes, w.tmuxTrim("split-window", "-d", "-h", "-t", target, "-c", w.workspace, "-P", "-F", "#{pane_id}", "-e", "PATH="+w.paneEnv))
	}
	w.tmux("kill-session", "-t", "=e2e")
	if len(panes) != scalePanes {
		t.Fatalf("built %d panes, want %d", len(panes), scalePanes)
	}
	w.pane = panes[scalePanes-1]
	started := false
	defer func() {
		if !started {
			remembered := team.remembered()
			for index, name := range team.members {
				if !remembered[name] {
					t.Logf("%s's pane:\n%s", name, w.tmux("-u", "capture-pane", "-p", "-t", panes[index]))
				}
			}
		}
	}()
	// People start members a few at a time, and so does this. A session-start
	// callback has 2 s; a member whose callback misses that is remembered at its
	// first prompt, which these never get. The restore starts them all at once.
	for index := range scaleMembers {
		name := fmt.Sprintf("member-%02d", index)
		team.members = append(team.members, name)
		w.tmux("send-keys", "-t", panes[index], shellWord(w.rt.executable)+" run --save "+name+" claude", "Enter")
		if (index+1)%4 == 0 || index == scaleMembers-1 {
			w.waitFor(20*time.Second, "the started members to run with a remembered conversation", func() bool {
				return len(team.live()) == index+1 && len(team.remembered()) == index+1
			})
		}
	}
	started = true
	team.board = panes[scaleMembers]
	w.tmux("send-keys", "-t", team.board, shellWord(w.rt.executable)+" workspace-board ui", "Enter")
	w.waitFor(5*time.Second, "the board to run", func() bool {
		return w.tmuxTrim("show-option", "-p", "-qv", "-t", team.board, w.option("workspace-command")) != ""
	})
	for index, member := range team.members {
		squad := scaleSquads[index%len(scaleSquads)]
		if index < len(scaleSquads) {
			w.requireOK(w.run(restoreRun{outside: true}, "ops", "squad", "init", squad), "squad init")
		}
		w.requireOK(w.run(restoreRun{outside: true}, "ops", "squad", "add", member, "--squad", squad), "squad add")
	}
	return team
}

var scaleSquads = []string{"core", "gui", "infra"}

// live maps each member that runs now to its session, window name and folder.
func (s *scaleTeam) live() map[string]string {
	s.w.t.Helper()
	db, err := sql.Open("sqlite", readOnlyOracleDSN(s.w.database()))
	if err != nil {
		s.w.t.Fatal(err)
	}
	defer db.Close()
	places := make(map[string]string)
	for _, line := range strings.Split(s.w.tmuxTrim("-u", "list-panes", "-a", "-F",
		"#{pane_id}|#{session_name}|#{window_index}|#{window_name}|#{pane_index}|#{pane_current_path}"), "\n") {
		id, place, _ := strings.Cut(line, "|")
		places[id] = place
	}
	rows, err := db.QueryContext(s.w.ctx, `SELECT i.name, b.pane_id FROM bindings b JOIN identities i ON i.id = b.identity_id
		WHERE b.runtime_state = 'running' AND b.server_pid = ?`, s.w.serverPID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	result := make(map[string]string)
	for rows.Next() {
		var name, pane string
		if err := rows.Scan(&name, &pane); err != nil {
			return nil
		}
		if place, found := places[pane]; found {
			result[name] = place
		}
	}
	return result
}

func (s *scaleTeam) remembered() map[string]bool {
	result := make(map[string]bool)
	db, err := sql.Open("sqlite", readOnlyOracleDSN(s.w.database()))
	if err != nil {
		return result
	}
	defer db.Close()
	rows, err := db.QueryContext(s.w.ctx, `SELECT i.name FROM identity_session_preferences p JOIN identities i ON i.id = p.identity_id
		WHERE p.provider_session_id IS NOT NULL`)
	if err != nil {
		return result
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if rows.Scan(&name) == nil {
			result[name] = true
		}
	}
	return result
}

func (s *scaleTeam) layout() []string {
	lines := strings.Split(s.w.tmuxTrim("-u", "list-panes", "-a", "-F",
		"#{session_name}|#{window_index}|#{window_name}|#{pane_index}|#{pane_width}x#{pane_height}|#{pane_current_path}"), "\n")
	slices.Sort(lines)
	return lines
}

// restoredTeam is the part of a restore's report these scenarios read.
type restoredTeam struct {
	Status   string
	Sessions []struct{ Name, Action string }
	Revival  []restoredMember
}

type restoredMember struct{ Name, Native, Status, Message string }

func (r restoredTeam) statuses() map[string]int {
	counts := make(map[string]int)
	for _, row := range r.Revival {
		counts[row.Status]++
	}
	return counts
}

// closeSession closes one session and waits until every member in it has ended.
// live is not enough for that: it loses a member with its pane, while the agent
// may still run and its owner has still to write the end.
// conversations is what the store would resume for each member.
func (s *scaleTeam) conversations() map[string]string {
	s.w.t.Helper()
	db, err := sql.Open("sqlite", readOnlyOracleDSN(s.w.database()))
	if err != nil {
		s.w.t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.QueryContext(s.w.ctx, `SELECT i.name, p.provider_session_id || CASE WHEN p.stale_at_ms IS NULL THEN '' ELSE ' stale' END
		FROM identity_session_preferences p JOIN identities i ON i.id = p.identity_id WHERE p.provider_session_id IS NOT NULL`)
	if err != nil {
		s.w.t.Fatal(err)
	}
	defer rows.Close()
	result := make(map[string]string)
	for rows.Next() {
		var name, conversation string
		if err := rows.Scan(&name, &conversation); err != nil {
			s.w.t.Fatal(err)
		}
		result[name] = conversation
	}
	return result
}

func (s *scaleTeam) pendingResumes() (pending int) {
	s.w.t.Helper()
	db, err := sql.Open("sqlite", readOnlyOracleDSN(s.w.database()))
	if err != nil {
		s.w.t.Fatal(err)
	}
	defer db.Close()
	if err := db.QueryRowContext(s.w.ctx, "SELECT count(*) FROM identity_session_preferences WHERE resume_pending_at_ms IS NOT NULL").Scan(&pending); err != nil {
		s.w.t.Fatal(err)
	}
	return pending
}

func (s *scaleTeam) closeSession(name string) {
	s.w.t.Helper()
	db, err := sql.Open("sqlite", readOnlyOracleDSN(s.w.database()))
	if err != nil {
		s.w.t.Fatal(err)
	}
	defer db.Close()
	var pids []string
	for member, place := range s.live() {
		if !strings.HasPrefix(place, name+"|") {
			continue
		}
		var agent, owner int
		if err := db.QueryRowContext(s.w.ctx, `SELECT b.runtime_pid, b.launch_owner_pid FROM bindings b
			JOIN identities i ON i.id = b.identity_id WHERE i.name = ?`, member).Scan(&agent, &owner); err != nil {
			s.w.t.Fatalf("processes of %s: %v", member, err)
		}
		pids = append(pids, strconv.Itoa(agent), strconv.Itoa(owner))
	}
	if len(pids) == 0 {
		s.w.t.Fatalf("no member runs in %q", name)
	}
	s.w.tmux("kill-session", "-t", "="+name)
	s.w.waitFor(30*time.Second, "every member of the closed session to end", func() bool {
		// ps exits 1 when it finds none of them, and is asked again when a busy computer keeps it waiting.
		res, err := clitest.RunSpec(s.w.ctx, ports.ProcessSpec{Path: "/bin/ps", Args: []string{"-o", "pid=", "-p", strings.Join(pids, ",")},
			Env: s.w.env(restoreRun{outside: true}), Timeout: 5 * time.Second, MaxOut: 1 << 20})
		if errors.Is(err, context.DeadlineExceeded) && s.w.ctx.Err() == nil {
			return false
		}
		if err != nil || res.ExitCode > 1 || len(res.Stderr) != 0 {
			s.w.t.Fatalf("list processes: exit %d, %v: %s", res.ExitCode, err, res.Stderr)
		}
		return len(strings.TrimSpace(string(res.Stdout))) == 0
	})
}

func (s *scaleTeam) crash() {
	s.w.crashServer()
	s.w.waitFor(3*time.Second, "the server to be gone", func() bool { return !s.w.alive() })
	s.quiet()
}

// quiet waits until no program of this world runs: a member's own exit is
// still written after its pane has gone.
func (s *scaleTeam) quiet() {
	s.w.t.Helper()
	s.w.waitFor(20*time.Second, "every program of the ended server to finish", func() bool {
		res, err := clitest.RunSpec(s.w.ctx, ports.ProcessSpec{Path: "/bin/ps", Args: []string{"-A", "-o", "args="},
			Env: s.w.env(restoreRun{outside: true}), Timeout: 5 * time.Second, MaxOut: 4 << 20})
		if err != nil || res.ExitCode != 0 {
			s.w.t.Fatalf("list processes: exit %d, %v", res.ExitCode, err)
		}
		// The CLI itself lives outside the world's root.
		return !strings.Contains(string(res.Stdout), s.w.root+"/") && !strings.Contains(string(res.Stdout), s.w.rt.executable)
	})
}

func (s *scaleTeam) restore(wantExit int, generation ...string) (result restoredTeam) {
	s.w.t.Helper()
	// Longer than a restore waits for a member that is never seen, so that the
	// failure names the member.
	res := s.w.runJSON(restoreRun{outside: true, limit: time.Minute}, &result, append([]string{"workspace", "restore", "--socket", s.w.socket}, generation...)...)
	var out []string
	for _, row := range result.Revival {
		if row.Status == "needs_you" || row.Status == "failed" || row.Status == "unconfirmed" {
			out = append(out, row.Name)
		}
	}
	if wantExit == 0 && slices.Equal(out, []string{"anchor"}) {
		wantExit = 1 // It never had an agent: a save that holds it cannot bring it back.
	}
	if res.ExitCode != wantExit {
		s.logUnstarted(result.Revival)
		s.w.t.Fatalf("restore exit %d, want %d: %s%s", res.ExitCode, wantExit, res.Stdout, res.Stderr)
	}
	s.w.adoptServer()
	return result
}

// logUnstarted shows the panes of the members whose start was not seen.
func (s *scaleTeam) logUnstarted(rows []restoredMember) {
	s.w.t.Helper()
	some := false
	for _, row := range rows {
		if row.Status == "failed" || row.Status == "unconfirmed" {
			some = true
			s.w.t.Logf("%s (%s) in pane %s:\n%s", row.Name, row.Status, row.Native, s.w.tmux("-u", "capture-pane", "-p", "-t", row.Native))
		}
	}
	if some {
		s.w.t.Logf("the members:\n%s", s.w.run(restoreRun{outside: true}, "ls", "--json").Stdout)
	}
}

// fullest is the saved workspace a person picks from the list: most agents, then
// most panes, the same rule that keeps one snapshot of each hour.
func (s *scaleTeam) fullest() string {
	s.w.t.Helper()
	var list struct {
		Snapshots []struct {
			Generation    string
			Agents, Panes int
		}
	}
	s.w.requireOK(s.w.runJSON(restoreRun{outside: true}, &list, "workspace", "ls", "--socket", s.w.socket), "list the snapshots")
	best, agents, panes := "", 0, 0
	for _, saved := range list.Snapshots {
		if saved.Agents > agents || saved.Agents == agents && saved.Panes > panes {
			best, agents, panes = saved.Generation, saved.Agents, saved.Panes
		}
	}
	// The event that saved a workspace may have named the unused pane.
	if agents < scaleMembers || panes != scalePanes {
		s.w.t.Fatalf("the fullest saved workspace is not the whole team in its %d panes: %+v", scalePanes, list.Snapshots)
	}
	return best
}

// place is where every pane and every running member is, as a person sees it.
type scalePlace struct {
	Layout  []string
	Members map[string]string
	Squads  string
}

func (s *scaleTeam) place() scalePlace {
	s.w.t.Helper()
	return scalePlace{Layout: s.layout(), Members: s.live(), Squads: s.squads()}
}

func (s *scaleTeam) requirePlace(label string, want scalePlace) {
	s.w.t.Helper()
	if got := s.place(); !reflect.DeepEqual(got, want) {
		s.w.t.Fatalf("%s:\npanes   %q\nwant    %q\nmembers %v\nwant    %v\nsquads %s\nwant   %s",
			label, got.Layout, want.Layout, got.Members, want.Members, got.Squads, want.Squads)
	}
}

// squads lists each member under its squad through the real Ops extension.
func (s *scaleTeam) squads() string {
	s.w.t.Helper()
	var listed any
	s.w.requireOK(s.w.runJSON(restoreRun{outside: true}, &listed, "ops", "squad", "ls"), "squad ls")
	var rows []string
	var walk func(squad string, value any)
	walk = func(squad string, value any) {
		switch value := value.(type) {
		case []any:
			for _, item := range value {
				walk(squad, item)
			}
		case map[string]any:
			if name, _ := value["name"].(string); strings.HasPrefix(name, "member-") {
				rows = append(rows, squad+"/"+name)
				return
			} else if name != "" {
				squad = name
			}
			for _, key := range slices.Sorted(maps.Keys(value)) {
				walk(squad, value[key])
			}
		}
	}
	walk("", listed)
	slices.Sort(rows)
	return strings.Join(rows, " ")
}

func withScaleTeam(t *testing.T, test func(t *testing.T, w *restoreWorld, team *scaleTeam)) {
	t.Helper()
	withScaleTeamIn(t, func(t *testing.T) string { return t.TempDir() }, test)
}

func withScaleTeamIn(t *testing.T, directory func(*testing.T) string, test func(t *testing.T, w *restoreWorld, team *scaleTeam)) {
	t.Helper()
	// Built before the world's deadline starts: on a busy runner a first build
	// can take much of it (#9700).
	if _, err := clitest.CachedBuild(t.Context(), scaleOpsPackage); err != nil {
		t.Fatal(err)
	}
	withRestoreWorldIn(t, directory, func(t *testing.T, w *restoreWorld) {
		team := newScaleTeam(t, w)
		team.settleSnapshot()
		defer func() {
			if w.alive() {
				w.stop()
				team.quiet()
			}
		}()
		test(t, w, team)
	})
}

// #8732 at the size a real team has: 7 sessions, 37 panes, 22 members and a
// board. Every restore has to end in the workspace the person had, whatever
// the last one left behind, and never in a second copy of it.
func TestWorkspaceRestoreBringsAWholeTeamBackHoweverOftenItIsAsked(t *testing.T) {
	withScaleTeam(t, func(t *testing.T, w *restoreWorld, team *scaleTeam) {
		before := team.place()
		team.crash()
		// A member renamed after the last save comes back under its new name.
		last := scaleMembers - 1
		old, renamed := team.members[last], team.members[last]+"-renamed"
		w.requireOK(w.run(restoreRun{outside: true}, "mv", old, renamed), "rename a saved member")
		team.members[last] = renamed
		before.Members[renamed] = before.Members[old]
		delete(before.Members, old)
		before.Squads = strings.ReplaceAll(before.Squads, old, renamed)
		first := team.restore(0)
		team.requirePlace("after the crash", before)
		if got := first.statuses(); got["started"] != scaleMembers || got["relaunched"] != 1 {
			t.Fatalf("first restore = %v", got)
		}
		var order []string
		for _, row := range first.Revival {
			if strings.HasPrefix(row.Name, "member-") {
				order = append(order, row.Name)
			}
		}
		if !slices.Equal(order, team.members) {
			t.Fatalf("members are listed as %q", order)
		}
		again := team.restore(0)
		team.requirePlace("after a second restore", before)
		if got := again.statuses(); got["started"] != 0 || got["skipped"] != scalePanes {
			t.Fatalf("second restore = %v", got)
		}
		// A workspace saved after the second restore must not win its hour
		// over the good one with panes that are only copies.
		saved := time.Now()
		w.waitFor(10*time.Second, "the workspace to be saved after a second restore", func() bool {
			team.event()
			return w.publishedSince(saved)
		})
		team.fullest()
	})
}

// One session is lost, or a member runs somewhere else, in a team that was
// brought back before.
func TestWorkspaceRestoreBringsBackOneLostSessionOfARestoredTeam(t *testing.T) {
	withScaleTeam(t, func(t *testing.T, w *restoreWorld, team *scaleTeam) {
		before := team.place()
		team.crash()
		team.restore(0)
		team.closeSession("core")
		lost := team.restore(0)
		team.requirePlace("after one lost session", before)
		for _, session := range lost.Sessions {
			if want := map[bool]string{true: "created", false: "skip_existing"}[session.Name == "core"]; session.Action != want {
				t.Fatalf("%q was %s, want %s", session.Name, session.Action, want)
			}
		}

		// A member that a person started somewhere else meanwhile stays there.
		// Its start saves a workspace without the closed session, so the
		// fullest one is chosen from the list. An agent needs a moment to end
		// after its pane is gone, and nobody waits for it (#8875).
		slow := filepath.Join(w.wrapperDir, "claude.slow")
		if err := os.WriteFile(slow, nil, 0600); err != nil {
			t.Fatal(err)
		}
		w.tmux("kill-session", "-t", "=core")
		// Asked twice at once, only one of the two starts; the window of the
		// other closes with its refusal.
		for range 2 {
			w.tmux("new-window", "-d", "-t", "=misc:", "-n", "elsewhere", "-e", "PATH="+w.paneEnv, shellWord(w.rt.executable)+" resume member-08")
		}
		w.waitFor(10*time.Second, "the member to run elsewhere", func() bool { return strings.Contains(team.live()["member-08"], "|elsewhere|") })
		w.waitFor(10*time.Second, "the second resume to refuse", func() bool {
			return strings.Count(w.tmuxTrim("list-windows", "-t", "=misc:", "-F", "#{window_name}"), "elsewhere") == 1
		})
		moved := team.restore(0, team.fullest())
		index := slices.IndexFunc(moved.Revival, func(row restoredMember) bool { return row.Name == "member-08" })
		if index < 0 || moved.Revival[index].Message != "skipped (already running)" ||
			!strings.Contains(team.live()["member-08"], "|elsewhere|") || len(team.live()) != scaleMembers {
			t.Fatalf("restore beside a moved member = %+v, members %v", moved.Revival, team.live())
		}
		if err := os.Remove(slow); err != nil {
			t.Fatal(err)
		}
	})
}

func TestWorkspaceRestoreReportsMembersThatDidNotStartAndStartsThemNextTime(t *testing.T) {
	withScaleTeam(t, func(t *testing.T, w *restoreWorld, team *scaleTeam) {
		before := team.place()
		team.crash()
		claude := filepath.Join(w.wrapperDir, "claude")
		if err := os.Rename(claude, claude+".off"); err != nil {
			t.Fatal(err)
		}
		result := team.restore(1)
		if got := result.statuses(); got["failed"] != scaleMembers || result.Status != "partial" {
			t.Fatalf("restore without the provider = %s %v", result.Status, got)
		}
		for _, row := range result.Revival {
			// The person of the restore does not look into 22 panes.
			if row.Status == "failed" && !strings.Contains(row.Message, "Could not start the requested command") {
				t.Fatalf("the restore does not say why %s failed: %s", row.Name, row.Message)
			}
		}
		if err := os.Rename(claude+".off", claude); err != nil {
			t.Fatal(err)
		}
		// One pane is in use by now: it is not taken, and the command is named.
		used := team.paneOf("member-03")
		w.tmux("send-keys", "-t", used, "sleep 600", "Enter")
		w.waitFor(5*time.Second, "the used pane to run", func() bool {
			return w.tmuxTrim("display-message", "-p", "-t", used, "#{pane_current_command}") == "sleep"
		})
		// The failed restore saved the empty team; the full one is still chosen.
		result = team.restore(1) // that member does not run
		if got := result.statuses(); got["started"] != scaleMembers-1 || got["needs_you"] != 1 {
			absent := slices.Clone(team.members)
			for _, row := range result.Revival {
				if row.Status == "started" {
					absent = slices.DeleteFunc(absent, func(name string) bool { return name == row.Name })
				}
			}
			t.Fatalf("restore with the provider back = %v; not started: %v; saved workspaces: %s\n%+v", got, absent,
				w.run(restoreRun{outside: true}, "workspace", "ls", "--socket", w.socket, "--json").Stdout, result.Revival)
		}
		delete(before.Members, "member-03")
		team.requirePlace("after the provider came back", before)
	})
}

// A person who closes a session while its members still start loses no
// conversation, whichever saved workspace is opened next: a save names the
// member, and its conversation comes from the member's own record.
func TestWorkspaceRestoreKeepsTheConversationsOfASessionClosedWhileItStarts(t *testing.T) {
	withScaleTeam(t, func(t *testing.T, w *restoreWorld, team *scaleTeam) {
		before, conversations := team.place(), team.conversations()
		if len(conversations) != scaleMembers {
			t.Fatalf("%d members have a conversation, want %d", len(conversations), scaleMembers)
		}
		team.crash()
		// The agents take a moment before they report their conversation.
		claude, started := filepath.Join(w.wrapperDir, "claude"), filepath.Join(w.root, "starting-")
		program, err := os.ReadFile(claude)
		if err != nil {
			t.Fatal(err)
		}
		w.install(claude, "claude.quick", w.rt.executable)
		slow := "#!/bin/sh\n: > '" + started + "'$$\nsleep 3\nexec '" + claude + ".quick' \"$@\"\n"
		if err := os.WriteFile(claude, []byte(slow), 0o700); err != nil {
			t.Fatal(err)
		}
		type outcome struct {
			res ports.Bounded
			err error
		}
		restored := make(chan outcome, 1)
		restore := ports.ProcessSpec{Path: w.rt.executable, Args: []string{"workspace", "restore", "--socket", w.socket, "--json"},
			Dir: w.workspace, Env: w.env(restoreRun{outside: true}), Timeout: 60 * time.Second, MaxOut: 4 << 20}
		go func() {
			res, err := clitest.RunSpec(w.ctx, restore)
			restored <- outcome{res, err}
		}()
		w.waitFor(30*time.Second, "every agent to be started", func() bool {
			found, err := filepath.Glob(started + "*")
			return err == nil && len(found) == scaleMembers
		})
		w.adoptServer()
		// A resume stays pending until its agent reports the conversation.
		if pending := team.pendingResumes(); pending != scaleMembers {
			t.Fatalf("%d of %d resumes are pending, so this closes nothing early", pending, scaleMembers)
		}
		w.tmux("kill-session", "-t", "=core")
		if got := <-restored; got.err != nil || got.res.ExitCode != 1 {
			t.Fatalf("restore of a session that was closed meanwhile: %v, exit %d: %s%s", got.err, got.res.ExitCode, got.res.Stdout, got.res.Stderr)
		}
		if err := os.WriteFile(claude, program, 0o700); err != nil {
			t.Fatal(err)
		}
		if got := team.conversations(); !maps.Equal(got, conversations) {
			t.Fatalf("conversations after the early close = %v, want %v", got, conversations)
		}
		// The latest save was taken while the session was closing or gone.
		saved := time.Now()
		w.waitFor(10*time.Second, "a workspace to be saved after the close", func() bool {
			team.event()
			return w.publishedSince(saved)
		})
		team.restore(0, team.fullest())
		team.requirePlace("after a session closed while it started", before)
		if got := team.conversations(); !maps.Equal(got, conversations) {
			t.Fatalf("conversations after the second restore = %v, want %v", got, conversations)
		}
	})
}

// An older release saved the panes of running members as empty shells (#8844).
// Their bindings still name those panes, so a restore starts them there. A
// member that a person took out of its pane has no binding, and one that moved
// to another pane after the save has another; both stay away and are named.
func TestWorkspaceRestoreBringsBackMembersThatAnOlderReleaseSavedWithoutAName(t *testing.T) {
	restoreOlderSnapshot(t, func(*restoreWorld, string) {})
}

// A person looks first (#8927). The board and `ls` find the server gone, and `ls`
// takes the lost records away; whom the next restore brings back stays the same.
func TestWorkspaceRestoreBringsTheSameMembersBackAfterAList(t *testing.T) {
	restoreOlderSnapshot(t, func(w *restoreWorld, _ string) {
		// The index as the older release wrote it, with one protected generation.
		body := w.readFile(w.snapshotPath())
		store, id := filepath.Dir(w.snapshotPath()), digestHex(body)
		snapshot, err := DecodeSnapshot(body)
		if err != nil {
			w.t.Fatal(err)
		}
		index := catalogueBytes(w.t, "g:"+id, map[string]any{"id": "g:" + id, "capturedAtMs": snapshot.CapturedAtMs,
			"panes": len(snapshot.Panes), "agents": snapshot.agentCount(), "shrink": false})
		original := filepath.Join(store, "auto-"+id+".json")
		for path, data := range map[string][]byte{original: body, filepath.Join(store, "generations.json"): index} {
			if err := os.WriteFile(path, data, 0600); err != nil {
				w.t.Fatal(err)
			}
		}
		recorded := func() int { return len(w.tableRows("SELECT id FROM bindings")) }
		list := func(label string) {
			w.t.Helper()
			w.requireOK(w.run(restoreRun{outside: true}, "ls"), label)
		}
		before := recorded()
		w.requireOK(w.apiBoard(), "the board's read")
		if err := os.Chmod(store, 0500); err != nil {
			w.t.Fatal(err)
		}
		list("ls while the names cannot be written")
		if err := os.Chmod(store, 0700); err != nil {
			w.t.Fatal(err)
		}
		if now := recorded(); now != before {
			w.t.Fatalf("%d of %d records are left after the board and a list that could not write the names", now, before)
		}
		list("ls")
		list("ls again")
		if now := recorded(); now != 0 {
			w.t.Fatalf("%d records of the gone server are left, so this proves nothing", now)
		}
		if kept := w.readFile(original); !bytes.Equal(kept, body) {
			w.t.Fatal("the older generation changed")
		}
		if catalogue, err := ReadCatalogue(home.Root{Dir: w.globalDir}, w.socket); err != nil || len(catalogue.Entries) != 2 ||
			catalogue.Entries[1].Agents != catalogue.Entries[0].Agents+3 {
			w.t.Fatalf("index after two lists = %+v, %v; want the older generation and one with three more members", catalogue, err)
		}
	})
}

// After a reboot another tmux server that TMT knows can already use the socket. A
// command for one member then takes that member's lost record away, and no other.
func TestWorkspaceRestoreBringsTheSameMembersBackAfterACheck(t *testing.T) {
	restoreOlderSnapshot(t, func(w *restoreWorld, unnamed string) {
		w.tmux("new-session", "-d", "-s", "0", "-c", w.workspace, "-n", "own", "-e", "PATH="+w.paneEnv)
		w.adoptServer()
		w.tmux("set-option", "-s", w.option("server-id"), "55555555-5555-4555-8555-555555555555")
		recorded := func() (member, all int) {
			return len(w.tableRows("SELECT id FROM bindings WHERE identity_id = (SELECT id FROM identities WHERE name = ?)", unnamed)),
				len(w.tableRows("SELECT id FROM bindings"))
		}
		check := func(label string) {
			w.t.Helper()
			res := w.run(restoreRun{outside: true}, "check", unnamed)
			if res.ExitCode == 0 {
				w.t.Fatalf("%s found the lost member: %s", label, res.Stdout)
			}
			w.t.Logf("%s: %s%s", label, res.Stdout, res.Stderr)
		}
		_, before := recorded()
		store := filepath.Dir(w.snapshotPath())
		if err := os.Chmod(store, 0500); err != nil {
			w.t.Fatal(err)
		}
		check("a check while the names cannot be written")
		if err := os.Chmod(store, 0700); err != nil {
			w.t.Fatal(err)
		}
		if member, all := recorded(); member != 1 || all != before {
			w.t.Fatalf("after a check that could not write the names: %d record of the member, %d of %d in all", member, all, before)
		}
		check("a check")
		if member, all := recorded(); member != 0 || all != before-1 {
			w.t.Fatalf("after a check: %d record of the member, %d of %d in all", member, all, before)
		}
		w.tmux("kill-session", "-t", "=0")
	})
}

// apiBoard reads the members as the board does.
func (w *restoreWorld) apiBoard() ports.Bounded {
	w.t.Helper()
	res, err := clitest.RunSpec(w.ctx, ports.ProcessSpec{Path: w.rt.executable, Args: []string{"api"}, Dir: w.workspace,
		Env: w.env(restoreRun{outside: true}), Stdin: []byte(`{"version":1,"operation":"board.members","input":{}}`), Timeout: 10 * time.Second, MaxOut: 4 << 20})
	if err != nil || !strings.Contains(string(res.Stdout), `"member-0`) {
		w.t.Fatalf("board.members: %v, exit %d %s%s", err, res.ExitCode, res.Stdout, res.Stderr)
	}
	return res
}

// restoreOlderSnapshot restores a workspace whose panes lost five names, after
// the person did something else first.
func restoreOlderSnapshot(t *testing.T, first func(w *restoreWorld, unnamed string)) {
	t.Helper()
	withScaleTeam(t, func(t *testing.T, w *restoreWorld, team *scaleTeam) {
		before := team.place()
		unnamed := team.members[1:4]
		away, moved := team.members[4], team.members[5]
		snapshot := w.readSnapshot()
		cleared := 0
		for _, pane := range asMaps(snapshot["panes"]) {
			identity, _ := pane["identity"].(map[string]any)
			if name, _ := identity["name"].(string); name == away || name == moved || slices.Contains(unnamed, name) {
				pane["identity"] = nil
				cleared++
			}
		}
		if cleared != len(unnamed)+2 {
			t.Fatalf("the snapshot holds %d of the %d members, so this proves nothing", cleared, len(unnamed)+2)
		}
		team.crash()
		w.recoveryInput(snapshot)
		w.exec("DELETE FROM bindings WHERE identity_id = (SELECT id FROM identities WHERE name = ?)", away)
		w.exec("UPDATE bindings SET pane_id = '%999' WHERE identity_id = (SELECT id FROM identities WHERE name = ?)", moved)
		first(w, unnamed[0])

		var restored struct {
			Revival []struct{ Name, Status string }
			Missing []struct{ Name, Reason string }
		}
		res := w.runJSON(restoreRun{outside: true, limit: 60 * time.Second}, &restored, "workspace", "restore")
		w.requireOK(res, "a plain restore of the older snapshot")
		w.adoptServer()
		var missing []string
		for _, member := range restored.Missing {
			missing = append(missing, member.Name+" "+member.Reason)
		}
		slices.Sort(missing)
		if want := []string{away + " no_pane", moved + " no_pane"}; !slices.Equal(missing, want) {
			t.Fatalf("missing = %q, want %q", missing, want)
		}
		delete(before.Members, away)
		delete(before.Members, moved)
		if members := team.live(); !maps.Equal(members, before.Members) {
			t.Fatalf("members after the restore = %v, want each in its own pane: %v", members, before.Members)
		}
	})
}

// A computer that starts tmux by itself has a session named 0 before anyone
// asks for the old workspace.
func TestWorkspaceRestoreBringsAWholeTeamBackBesideAFreshDefaultSession(t *testing.T) {
	withScaleTeam(t, func(t *testing.T, w *restoreWorld, team *scaleTeam) {
		before := team.place()
		team.crash()
		w.tmux("new-session", "-d", "-s", "0", "-c", w.workspace, "-n", "own", "-e", "PATH="+w.paneEnv)
		team.restore(0)
		w.tmux("kill-session", "-t", "=0")
		team.requirePlace("after the reboot", before)
	})
}

// paneOf finds a member's restored pane by the folder it was saved with.
func (s *scaleTeam) paneOf(name string) string {
	s.w.t.Helper()
	pane := s.w.tmuxTrim("-u", "list-panes", "-t", "="+scaleSessions[0].name+":"+strings.TrimPrefix(name, "member-0"), "-F", "#{pane_id}")
	if strings.Contains(pane, "\n") {
		s.w.t.Fatalf("%s has more than one pane: %q", name, pane)
	}
	return pane
}

// event is an ordinary binding event in the pane nobody uses: it saves the
// workspace. That pane has another ID after each restore.
func (s *scaleTeam) event() {
	s.w.t.Helper()
	for _, line := range strings.Split(s.w.tmuxTrim("-u", "list-panes", "-a", "-F", "#{pane_id}|#{pane_current_path}"), "\n") {
		if id, path, _ := strings.Cut(line, "|"); path == s.w.workspace {
			s.w.pane = id
		}
	}
	s.w.requireOK(s.w.run(restoreRun{}, "name", "anchor", "-s"), "name")
	s.w.requireOK(s.w.run(restoreRun{}, "unbind"), "unbind")
}

// settleSnapshot repeats an ordinary binding event until the saved workspace
// holds the whole team: one event's capture is advisory and may be skipped.
func (s *scaleTeam) settleSnapshot() {
	s.w.t.Helper()
	boards := 0 // Closing its session ends the board too.
	if slices.Contains(strings.Fields(s.w.tmux("list-panes", "-a", "-F", "#{pane_id}")), s.board) {
		boards = 1
	}
	for attempt := 0; ; attempt++ {
		if _, err := os.Stat(s.w.snapshotPath()); err == nil {
			agents, commands := 0, 0
			for _, pane := range asMaps(s.w.readSnapshot()["panes"]) {
				if pane["identity"] != nil {
					agents++
				}
				if pane["command"] != nil {
					commands++
				}
			}
			if agents == len(s.live()) && commands == boards {
				return
			}
			s.w.t.Logf("snapshot after event %d holds %d agents and %d commands", attempt, agents, commands)
		}
		if attempt == 20 {
			s.w.t.Fatal("no capture held the whole team")
		}
		s.event()
	}
}
