package workspace

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// captureMeterScript is capture-meter.ts's meter, verbatim except that it
// calls with the fixture's own environment (private homes, the runtime's home
// key and the wrapper PATH, which this fixture's panes do not inherit) and
// counts topology reads from this fixture's trace lines (traceCommands), not
// tmux-trace.ts's tab format.
func captureMeterScript(directory, result, trace string, environment, command []string) string {
	quote := func(value any) string {
		data, _ := json.Marshal(value)
		return string(data)
	}
	return `
import json, os, pathlib, subprocess, sys, time
mode=sys.argv[1]
started=time.monotonic()
deadline=started+float(sys.argv[2])
root=pathlib.Path(` + quote(directory) + `)
result=pathlib.Path(` + quote(result) + `)
positive=pathlib.Path(str(result)+'.positive')
trace=pathlib.Path(` + quote(trace) + `)
env=dict(entry.split('=',1) for entry in ` + quote(environment) + `)
command=` + quote(command) + `
request=json.dumps({'version':1,'operation':'workspace.capture','input':{}})
def publish(path,text):
    stage=pathlib.Path(str(path)+'.tmp');stage.write_text(text);stage.replace(path)
def note(**fields):
    publish(pathlib.Path(str(result)+'.progress'),json.dumps(dict(fields,mode=mode,elapsedMs=round(1000*(time.monotonic()-started)))))
def call():
    left=deadline-time.monotonic()
    assert left>0,'the stage allowance was spent before the next capture call'
    return subprocess.run(command,input=request,text=True,capture_output=True,env=env,timeout=min(3,left))
def command_name(line):
    words=line.split();i=0
    while i<len(words):
        if words[i] in ('-S','-L','-f','-c','-T'): i+=2; continue
        if words[i].startswith('-'): i+=1; continue
        return words[i]
    return ''
def topology_reads():
    return sum(1 for line in trace.read_text().splitlines() if command_name(line)=='list-panes')
def changed():
    note(step='changed-layout capture call')
    completed=call()
    assert completed.returncode==0,(completed.returncode,completed.stdout,completed.stderr)
    assert completed.stderr=='',completed.stderr
    assert json.loads(completed.stdout)=={'attempted':1,'published':1,'skipped':0},completed.stdout
    publish(positive,completed.stdout)
def unchanged_capture():
    note(step='unchanged capture')
    stamp=root/'capture-attempt.json'
    if stamp.exists():
        value=json.loads(stamp.read_text());value['attemptedAtMs']=0
        stamp.write_text(json.dumps(value))
    reads=topology_reads()
    completed=call()
    assert completed.returncode==0,(completed.returncode,completed.stdout,completed.stderr)
    assert completed.stderr=='',completed.stderr
    report=json.loads(completed.stdout)
    assert report=={'attempted':1,'published':0,'skipped':0,'reasons':{'unchanged':1}},'unchanged capture must succeed without publication: %s'%completed.stdout
    taken=topology_reads()-reads
    assert taken==1,'unchanged capture took %d topology reads, expected exactly 1'%taken
    publish(result,json.dumps(report))
try:
    changed() if mode=='changed' else unchanged_capture()
except BaseException as error:
    text='%s: %s'%(type(error).__name__,error)
    publish(pathlib.Path(str(result)+'.failure'),text)
    if mode=='changed': publish(positive,json.dumps({'error':text}))
    raise SystemExit(1)
`
}

// recoveryFile is one recovery file's name, bytes, mtime and file identity
// (os.SameFile compares the inode, so a rename-over rewrite is caught).
type recoveryFile struct {
	Name    string
	Bytes   string
	MtimeNs int64
	Info    os.FileInfo
}

func sameRecovery(before, after []recoveryFile) bool {
	return slices.EqualFunc(before, after, func(a, b recoveryFile) bool {
		return a.Name == b.Name && a.Bytes == b.Bytes && a.MtimeNs == b.MtimeNs && os.SameFile(a.Info, b.Info)
	})
}

// workspace-snapshot.e2e.test.ts:340. An unchanged 32-pane workspace is
// captured through the real api with one topology read, no ps and no
// recovery rewrite; a changed layout is the positive control that publishes.
// Each stage is a bounded wait named in its failure.
func TestWorkspaceCapturesAnUnchanged32PaneWorkspaceWithOneTopologyReadAndNoRecoveryRewrite(t *testing.T) {
	withRestoreWorld(t, func(t *testing.T, w *restoreWorld) {
		bound := []string{w.pane}
		for index := 1; index < 8; index++ {
			bound = append(bound, w.createMockPane(fmt.Sprintf("meter-agent-%d", index)))
		}
		for index := 8; index < 31; index++ {
			w.createShellPane(fmt.Sprintf("meter-shell-%d", index))
		}
		meter := w.createShellPane("capture-meter")
		for index, pane := range bound {
			w.requireOK(w.runJSON(restoreRun{pane: pane}, nil, "name", fmt.Sprintf("Meter %d", index), "-s"), "name")
		}
		if panes := asMaps(w.readSnapshot()["panes"]); len(panes) != 32 {
			t.Fatalf("snapshot panes = %d, want 32", len(panes))
		}
		directory := filepath.Dir(w.snapshotPath())
		recovery := func() []recoveryFile {
			entries, err := os.ReadDir(directory)
			if err != nil {
				t.Fatal(err)
			}
			var files []recoveryFile
			for _, entry := range entries {
				if entry.Name() == "capture-attempt.json" {
					continue
				}
				path := filepath.Join(directory, entry.Name())
				info, err := os.Stat(path)
				if err != nil {
					t.Fatal(err)
				}
				files = append(files, recoveryFile{entry.Name(), string(w.readFile(path)),
					info.ModTime().UnixNano(), info})
			}
			return files
		}
		before := recovery()

		trace := filepath.Join(w.root, "tmux-capture-trace.log")
		if err := os.WriteFile(trace, nil, 0600); err != nil {
			t.Fatal(err)
		}
		w.tmuxWrapper(restoreTmuxConfig{Trace: trace})
		psCalls, _ := w.countingPS()
		result := filepath.Join(w.root, "capture-cost.json")
		script := filepath.Join(w.root, "capture-cost.py")
		if err := os.WriteFile(script, []byte(captureMeterScript(directory, result, trace, w.env(restoreRun{outside: true}),
			[]string{w.rt.executable, "api"})), 0600); err != nil {
			t.Fatal(err)
		}
		status := filepath.Join(w.root, "capture-cost.status")
		send := func(args []string, tail string) {
			words := make([]string, len(args))
			for i, arg := range args {
				words[i] = shellWord(arg)
			}
			w.tmux("send-keys", "-t", meter, "-l", strings.Join(words, " ")+tail)
			w.tmux("send-keys", "-t", meter, "Enter")
		}
		stage := func(name, file string) string {
			t.Helper()
			var data []byte
			deadline := time.Now().Add(20 * time.Second)
			for time.Now().Before(deadline) {
				if got, err := os.ReadFile(file); err == nil && len(got) != 0 {
					data = got
					break
				}
				time.Sleep(25 * time.Millisecond)
			}
			if data == nil {
				progress, _ := os.ReadFile(result + ".progress")
				failure, _ := os.ReadFile(result + ".failure")
				t.Fatalf("stage %q did not finish; meter progress: %s; failure: %s; pane tail: %s", name, progress, failure,
					w.tmux("capture-pane", "-p", "-t", meter))
			}
			return string(data)
		}

		send([]string{"python3", script, "unchanged", "15"}, "; printf '%s' \"$?\" > "+shellWord(status))
		if got := stage("unchanged acquisition", status); got != "0" {
			failure, _ := os.ReadFile(result + ".failure")
			t.Fatalf("unchanged capture failed in the meter: %s; tmux trace: %q", failure, w.readFile(trace))
		}
		var measured map[string]any
		if err := json.Unmarshal([]byte(stage("unchanged acquisition", result)), &measured); err != nil {
			t.Fatal(err)
		}
		jsonEqual(t, "unchanged report", measured, map[string]any{"attempted": 1, "published": 0, "skipped": 0,
			"reasons": map[string]any{"unchanged": 1}})
		commands := traceCommands(w.readFile(trace))
		if reads := len(slices.DeleteFunc(slices.Clone(commands), func(c string) bool { return c != "list-panes" })); reads != 1 {
			t.Fatalf("unchanged capture list-panes = %d, want 1 (%v)", reads, commands)
		}
		if calls := w.readFile(psCalls); len(calls) != 0 {
			t.Fatalf("the capture ran ps: %q", calls)
		}
		if after := recovery(); !sameRecovery(before, after) {
			t.Fatalf("an unchanged capture rewrote recovery files")
		}

		// The positive control: the same api path acquires and publishes.
		stamp := filepath.Join(directory, "capture-attempt.json")
		var attempt map[string]any
		if err := json.Unmarshal(w.readFile(stamp), &attempt); err != nil {
			t.Fatal(err)
		}
		attempt["attemptedAtMs"] = 0
		reset, _ := json.Marshal(attempt)
		if err := os.WriteFile(stamp, reset, 0600); err != nil {
			t.Fatal(err)
		}
		w.tmux("rename-window", "-t", meter, "capture-publish-control")
		send([]string{"python3", script, "changed", "15"}, "")
		var published map[string]any
		if err := json.Unmarshal([]byte(stage("changed-layout publication", result+".positive")), &published); err != nil {
			t.Fatal(err)
		}
		jsonEqual(t, "changed report", published, map[string]any{"attempted": 1, "published": 1, "skipped": 0})
		changed := w.readFile(w.snapshotPath())
		for _, file := range before {
			if file.Name == "latest.json" && file.Bytes == string(changed) {
				t.Fatal("latest.json did not change")
			}
		}
		windows := asMaps(w.readSnapshot()["windows"])
		if !slices.ContainsFunc(windows, func(window map[string]any) bool { return window["name"] == "capture-publish-control" }) {
			t.Fatal("the published snapshot lacks the renamed window")
		}
		sum := sha256.Sum256(changed)
		digest := hex.EncodeToString(sum[:])
		if got := w.readFile(filepath.Join(directory, "auto-"+digest+".json")); string(got) != string(changed) {
			t.Fatal("auto-<digest>.json differs from latest.json")
		}
		var catalogue struct{ Entries []struct{ ID string } }
		if err := json.Unmarshal(w.readFile(filepath.Join(directory, "generations.json")), &catalogue); err != nil ||
			len(catalogue.Entries) == 0 || catalogue.Entries[len(catalogue.Entries)-1].ID != "g:"+digest {
			t.Fatalf("generations.json last entry = %+v, want g:%s", catalogue.Entries, digest)
		}
		commands = traceCommands(w.readFile(trace))
		if reads := len(slices.DeleteFunc(slices.Clone(commands), func(c string) bool { return c != "list-panes" })); reads != 2 {
			t.Fatalf("list-panes after publication = %d, want 2 (%v)", reads, commands)
		}
	})
}
