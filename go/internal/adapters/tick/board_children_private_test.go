package tick

import (
	"bufio"
	"bytes"
	"context"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// privateProcessTable reads every process as pid -> "ppid args".
func privateProcessTable(t *testing.T, ctx context.Context, env []string) map[int][2]string {
	t.Helper()
	listed, err := clitest.RunSpec(ctx, ports.ProcessSpec{Path: "/bin/ps", Args: []string{"-axo", "pid=,ppid=,args="},
		Env: env, Timeout: 5 * time.Second, MaxOut: 8 << 20})
	if err != nil || listed.ExitCode != 0 || listed.Truncated {
		t.Fatalf("ps: %v, exit %d, %s", err, listed.ExitCode, listed.Stderr)
	}
	table := make(map[int][2]string)
	for _, line := range strings.Split(string(listed.Stdout), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil {
			continue
		}
		table[pid] = [2]string{fields[1], strings.Join(fields[2:], " ")}
	}
	return table
}

// privateDescendants names every process below root in table, by parent pid.
func privateDescendants(table map[int][2]string, root int) map[int]string {
	owned := map[int]string{}
	parents := map[string]bool{strconv.Itoa(root): true}
	for grown := true; grown; {
		grown = false
		for pid, row := range table {
			if _, seen := owned[pid]; !seen && pid != root && parents[row[0]] {
				owned[pid], parents[strconv.Itoa(pid)], grown = row[1], true, true
			}
		}
	}
	return owned
}

// The Ops board owns `tick run --json` and `api --session` as children in
// their own process groups (tmt-invoke ProcessGroup::New). At quit it sends
// the clock's group SIGTERM and waits CLEANUP = 15 s
// (extensions/tmt-ops cron_clock/core_clock.rs:7, :113-118), and closes the
// session's stdin and waits 1 s (tmt-invoke line_channel.rs:554-560,
// process.rs:17), before it kills the group. Two Go-arm sightings of
// ops.test.ts 'close and delete through Core' left a process of the board's
// tree alive 30 s after quit (#7400). This pair measures both children from
// the board's side on each arm: the child ends inside the board's bound, and
// no process it started is still alive a second later. A due job every
// second keeps `api` children in flight so the signal can meet one.
// Observations are logged on the passing path too.
func TestPrivateBoardChildrenEndWithTheirOwnChildrenMatchNative(t *testing.T) {
	launcher := filepath.Join(t.TempDir(), flavor.Binary)
	build := []string{"-o", launcher}
	if flavor.NativeCompatible {
		build = append(build, "-tags", "nativecompat")
	}
	if body, err := clitest.FixtureBuild(t.Context(), append(build, "../../../cmd/tmt-go")...).CombinedOutput(); err != nil {
		t.Fatalf("build private Core: %v\n%s", err, body)
	}
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	for _, bin := range []struct{ name, path string }{{"Go", launcher}, {"Rust", native}} {
		t.Run(bin.name, func(t *testing.T) {
			if bin.path == "" {
				t.Skip("set TMT_GO_PARITY_NATIVE to a rebuilt native tmt")
			}
			world := t.TempDir()
			root := storagetest.Seed(t, filepath.Join(world, "state"))
			rootEnv := flavor.EnvHome
			if bin.name == "Rust" {
				rootEnv = "TMT_HOME"
			}
			env := append(tmuxtest.GuardEnv(), "HOME="+world, "XDG_CONFIG_HOME="+filepath.Join(world, "config"),
				rootEnv+"="+root.Dir, "PATH="+world, "NO_COLOR=1")
			ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
			defer cancel()
			store, err := storage.Open(ctx, root)
			if err != nil {
				t.Fatal(err)
			}
			owner := core.Identity{ID: "22222222-2222-4222-8222-222222222222", Name: "Owner", CanonicalName: "owner", Lifetime: core.LifetimeSaved}
			err = store.Write(ctx, func(tx ports.StoreTx) error { return tx.Identities().Insert(owner, uint64(time.Now().UnixMilli())) })
			if err == nil {
				var fence core.OrchJobWriteFence
				if fence, err = store.ReadJobWriteFence(ctx, core.OrchJobWriteQuery{}); err == nil {
					_, err = store.ApplyJobWrite(ctx, core.OrchJobWrite{Expected: fence, Definition: &core.OrchJobDefinition{
						OwnerID: &owner.ID, Message: "board child fixture",
						Schedule: core.OrchJobSchedule{Kind: core.OrchJobEvery, Zone: "UTC", Seconds: 1},
					}})
				}
			}
			if closeErr := store.Close(); err != nil || closeErr != nil {
				t.Fatalf("fixture: %v, %v", err, closeErr)
			}
			if bin.name == "Rust" && home.DatabaseName != "tmt.db" {
				if err := os.Rename(root.Database, filepath.Join(root.Dir, "tmt.db")); err != nil {
					t.Fatal(err)
				}
			}
			start := func(stdin bool, args ...string) (*exec.Cmd, func() error, <-chan error, *bytes.Buffer) {
				t.Helper()
				var output bytes.Buffer
				cmd := exec.CommandContext(ctx, bin.path, args...)
				cmd.Env, cmd.Stdout, cmd.Stderr = env, &output, &output
				sys.OwnProcessGroup(cmd)
				closeInput := func() error { return nil }
				if stdin {
					input, err := cmd.StdinPipe()
					if err != nil {
						t.Fatal(err)
					}
					closeInput = input.Close
				}
				if err := clitest.Start(cmd); err != nil {
					t.Fatal(err)
				}
				exited := make(chan error, 1)
				go func() { exited <- cmd.Wait() }()
				t.Cleanup(func() { _ = sys.KillChildGroup(cmd.Process.Pid) })
				return cmd, closeInput, exited, &output
			}
			// remaining lists the recorded descendants still alive with the same
			// command line, so a recycled pid is not counted.
			remaining := func(recorded map[int]string) []string {
				table, left := privateProcessTable(t, ctx, env), []string{}
				for pid, args := range recorded {
					if row, ok := table[pid]; ok && row[1] == args {
						left = append(left, strconv.Itoa(pid)+" "+args)
					}
				}
				slices.Sort(left)
				return left
			}
			settle := func(what string, recorded map[int]string) {
				t.Helper()
				left := remaining(recorded)
				for deadline := time.Now().Add(time.Second); len(left) != 0 && time.Now().Before(deadline); left = remaining(recorded) {
					time.Sleep(20 * time.Millisecond)
				}
				if len(left) == 0 {
					return
				}
				for _, later := range []time.Duration{15 * time.Second, 30 * time.Second} {
					time.Sleep(later - time.Second)
					t.Logf("%s: alive about %s after it ended: %q", what, later, remaining(recorded))
				}
				t.Fatalf("%s left processes it started alive 1 s after it ended: %q", what, left)
			}

			clock, _, clockExited, clockOutput := start(false, "tick", "run", "--json")
			// Signal as soon as a descendant is in flight, or after 5 s without one.
			recorded := map[int]string{}
			for deadline := time.Now().Add(5 * time.Second); len(recorded) == 0 && time.Now().Before(deadline); {
				recorded = privateDescendants(privateProcessTable(t, ctx, env), clock.Process.Pid)
			}
			signalled := time.Now()
			sent, err := clitest.RunSpec(ctx, ports.ProcessSpec{Path: "/bin/kill", Args: []string{"-TERM", "--", "-" + strconv.Itoa(clock.Process.Pid)},
				Env: env, Timeout: 5 * time.Second, MaxOut: 4096})
			if err != nil || sent.ExitCode != 0 {
				t.Fatalf("SIGTERM to the clock's group: %v, %s", err, sent.Stderr)
			}
			select {
			case err := <-clockExited:
				t.Logf("tick run: ended %s after SIGTERM to its group (%v); %d descendants recorded at the signal: %q",
					time.Since(signalled).Round(time.Millisecond), err, len(recorded), slices.Sorted(maps.Values(recorded)))
			case <-time.After(15 * time.Second):
				t.Fatalf("tick run is alive 15 s after SIGTERM to its group, the board's whole cleanup bound; descendants %q; output %s",
					remaining(recorded), clockOutput)
			}
			settle("tick run", recorded)

			session, closeInput, sessionExited, sessionOutput := start(true, "api", "--session")
			recorded = privateDescendants(privateProcessTable(t, ctx, env), session.Process.Pid)
			closed := time.Now()
			if err := closeInput(); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-sessionExited:
				t.Logf("api --session: ended %s after its input closed (%v)", time.Since(closed).Round(time.Millisecond), err)
			case <-time.After(time.Second):
				t.Fatalf("api --session is alive 1 s after its input closed, the board's bound before it kills the group; output %s", sessionOutput)
			}
			settle("api --session", recorded)

			// The board's command session (terminal.command.run) is closed at quit
			// with a 15 s wait (extensions/tmt-ops core.rs:909-915). A command in
			// flight then must not outlive the session: several rounds, since the
			// sightings are intermittent on unchanged code.
			request := `{"version":1,"operation":"terminal.command.run","input":{"command":"/bin/sleep 20","stream":true,"target":{"kind":"local","cwd":` +
				strconv.Quote(world) + `}}}` + "\n"
			for round := 1; round <= 3; round++ {
				var output bytes.Buffer
				running := exec.CommandContext(ctx, bin.path, "api", "--session")
				running.Env, running.Stdout, running.Stderr = env, &output, &output
				sys.OwnProcessGroup(running)
				input, err := running.StdinPipe()
				if err != nil {
					t.Fatal(err)
				}
				if err := clitest.Start(running); err != nil {
					t.Fatal(err)
				}
				done := make(chan error, 1)
				go func() { done <- running.Wait() }()
				t.Cleanup(func() { _ = sys.KillChildGroup(running.Process.Pid) })
				if _, err := input.Write([]byte(request)); err != nil {
					t.Fatal(err)
				}
				inFlight := func(table map[int]string) bool {
					for _, args := range table {
						if strings.Contains(args, "/bin/sleep 20") {
							return true
						}
					}
					return false
				}
				recorded = map[int]string{}
				for deadline := time.Now().Add(5 * time.Second); !inFlight(recorded); {
					if time.Now().After(deadline) {
						t.Fatalf("round %d: the command never started; session output %s; descendants %q", round, &output, slices.Sorted(maps.Values(recorded)))
					}
					recorded = privateDescendants(privateProcessTable(t, ctx, env), running.Process.Pid)
				}
				closed := time.Now()
				if err := input.Close(); err != nil {
					t.Fatal(err)
				}
				select {
				case err := <-done:
					t.Logf("round %d: api --session with a command in flight ended %s after its input closed (%v); descendants at the close: %q",
						round, time.Since(closed).Round(time.Millisecond), err, slices.Sorted(maps.Values(recorded)))
				case <-time.After(15 * time.Second):
					t.Fatalf("round %d: api --session is alive 15 s after its input closed with a command in flight, the board's whole wait; alive: %q; output %s",
						round, remaining(recorded), &output)
				}
				settle("api --session with a command in flight", recorded)
			}

			// The failing Ops case closes and deletes an offline member through
			// the board's session and then quits. The same two operations here,
			// on the identity the clock has been sending to: each answers inside
			// the board's 15 s call limit (core.rs:18), and whatever the session
			// started for them is listed with its arguments and must not outlive
			// the session by more than a second.
			var output bytes.Buffer
			acting := exec.CommandContext(ctx, bin.path, "api", "--session")
			acting.Env, acting.Stderr = env, &output
			sys.OwnProcessGroup(acting)
			input, err := acting.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			answers, err := acting.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := clitest.Start(acting); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = sys.KillChildGroup(acting.Process.Pid) })
			lines := make(chan string, 4)
			go func() {
				defer close(lines)
				reader := bufio.NewReader(answers)
				for {
					line, err := reader.ReadString('\n')
					if line != "" {
						lines <- line
					}
					if err != nil {
						return
					}
				}
			}()
			seen := map[int]string{}
			for _, operation := range []string{
				`{"version":1,"operation":"identity.stop","input":{"identityId":"` + string(owner.ID) + `","expectedName":"Owner","close":true}}`,
				`{"version":1,"operation":"identity.remove","input":{"identityId":"` + string(owner.ID) + `","expectedName":"Owner"}}`,
			} {
				asked := time.Now()
				if _, err := input.Write([]byte(operation + "\n")); err != nil {
					t.Fatal(err)
				}
				select {
				case answer, ok := <-lines:
					if !ok {
						t.Fatalf("the session ended before answering %s; stderr %s", operation, &output)
					}
					t.Logf("%s answered in %s: %s", operation, time.Since(asked).Round(time.Millisecond), strings.TrimSpace(answer))
				case <-time.After(15 * time.Second):
					t.Fatalf("no answer to %s within the board's 15 s call limit; descendants %q; stderr %s", operation,
						slices.Sorted(maps.Values(privateDescendants(privateProcessTable(t, ctx, env), acting.Process.Pid))), &output)
				}
				maps.Copy(seen, privateDescendants(privateProcessTable(t, ctx, env), acting.Process.Pid))
			}
			closed = time.Now()
			if err := input.Close(); err != nil {
				t.Fatal(err)
			}
			for range lines {
			}
			ended := make(chan error, 1)
			go func() { ended <- acting.Wait() }()
			select {
			case err := <-ended:
				t.Logf("api --session after stop and remove: ended %s after its input closed (%v); descendants seen after the operations: %q",
					time.Since(closed).Round(time.Millisecond), err, slices.Sorted(maps.Values(seen)))
			case <-time.After(time.Second):
				t.Fatalf("api --session is alive 1 s after its input closed following stop and remove; descendants %q; stderr %s",
					remaining(seen), &output)
			}
			settle("api --session after stop and remove", seen)
		})
	}
}
