package ops

import "testing"

// Ports of launch/tests.rs.

func TestPublishedLiteralsAndEachLaunchSlotStayOneWord(t *testing.T) {
	argv := []string{"sh", "-c", "printf '%s' '#{pane_id}' ${value}", "launch", "{session}", "{command}"}
	command := ShellLine([]string{"tmt", "run", "a'b", "codex", "--model=a $b; c"})
	if command != `tmt run 'a'\''b' codex '--model=a $b; c'` {
		t.Fatal(command)
	}
	filled, problem := FillLaunch(tmuxHost, argv, "my session", command)
	if problem != "" || len(filled) != 6 || filled[2] != argv[2] || filled[4] != "my session" || filled[5] != command {
		t.Fatal(filled, problem)
	}
	for _, session := range []string{"", "a.b", "a:b", "a\n"} {
		if _, problem := FillLaunch(tmuxHost, argv, session, "tmt run n codex"); problem == "" {
			t.Fatalf("%q", session)
		}
	}
}

func TestUnavailableLaunchStatesNeverDefaultAndPublishedOrderIsPreserved(t *testing.T) {
	template := `{"argv":["host","{session}","{command}"],"placeholders":["session","command"]}`
	hosts, problem := LaunchHosts(decodeText(t, `{"version":1,"hosts":[{"host":"changed","state":"changed","launch":null},{"host":"herdr","state":"ok","launch":null},{"host":"first","state":"ok","launch":`+template+`},{"host":"tmux","state":"builtin","launch":`+template+`}]}`))
	if problem != "" {
		t.Fatal(problem)
	}
	for _, host := range hosts {
		if host.Eligible() {
			if host.Name != "first" {
				t.Fatal(host)
			}
			return
		}
	}
	t.Fatal("none eligible")
}

func TestLaunchArgvRefusesAmbiguousSlots(t *testing.T) {
	for _, argv := range [][]string{
		{"host", "{command}"}, {"{x}", "{session}", "{command}"}, {"-host", "{session}", "{command}"},
		{"host", "{session}", "{command}", "{command}"}, {"host", "s={session}", "{command}"}, {"host", "{session}", "{command}", "{other}"},
	} {
		if ValidateLaunch(argv) == "" {
			t.Fatal(argv)
		}
	}
	if problem := ValidateLaunch([]string{"host", "{session}", "{command}", "#{pane_id}", "{a-b}"}); problem != "" {
		t.Fatal(problem)
	}
}
