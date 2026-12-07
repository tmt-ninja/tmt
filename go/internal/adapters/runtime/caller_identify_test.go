//go:build darwin || linux

package runtime

import (
	"errors"
	"strconv"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Native Registry::identify_with over the codex, pi and cursor-agent
// classifiers on one snapshot: each reads only its own executables' argv,
// two recognitions conflict, and a Failed observation is the error.
func TestIdentifyCallerMatchesNativeClassifiers(t *testing.T) {
	chain := func(nearer, farther string) string {
		return "40 35 tmt\n35 30 sh\n30 20 " + nearer + "\n20 10 " + farther + "\n10 1 sh"
	}
	unreadable := errors.New("private probe failure")
	for _, tc := range []struct {
		name       string
		rows       string
		readErr    error
		argv       map[int]string
		argvErr    map[int]error
		markers    CallerMarkers
		want       RecognizedCaller
		recognized bool
		wantErr    bool
	}{
		{name: "no runtime", rows: chain("sh", "zsh")},
		{name: "codex app-server", rows: chain("sh", "codex"), argv: map[int]string{20: "codex app-server"},
			want: RecognizedCaller{Driver: core.DriverCodex, Host: core.HostAmbiguous}, recognized: true},
		{name: "codex independent", rows: chain("codex", "sh"), argv: map[int]string{30: "/opt/bin/codex --profile x"},
			want: RecognizedCaller{Driver: core.DriverCodex, Host: core.HostIndependent}, recognized: true},
		{name: "codex argv error without thread", rows: chain("codex", "sh"), argvErr: map[int]error{30: unreadable}},
		{name: "codex argv error with thread", rows: chain("codex", "sh"), argvErr: map[int]error{30: unreadable},
			markers: CallerMarkers{CodexThread: true}, wantErr: true},
		{name: "pi-rpc executable", rows: chain("pi-rpc", "sh"),
			want: RecognizedCaller{Driver: "pi", Host: core.HostAmbiguous}, recognized: true},
		{name: "pi rpc mode", rows: chain("pi", "sh"), argv: map[int]string{30: "pi --mode rpc"},
			want: RecognizedCaller{Driver: "pi", Host: core.HostAmbiguous}, recognized: true},
		{name: "pi rpc after separator is a prompt", rows: chain("pi", "sh"), argv: map[int]string{30: "pi -- --mode=rpc"},
			want: RecognizedCaller{Driver: "pi", Host: core.HostIndependent}, recognized: true},
		{name: "pi marker without pi", rows: chain("sh", "zsh"), markers: CallerMarkers{PiMarker: true}, wantErr: true},
		{name: "cursor interactive", rows: chain("cursor-agent", "sh"),
			argv: map[int]string{30: "cursor-agent agent --model gpt-5 --sandbox enabled fix it"},
			want: RecognizedCaller{Driver: "cursor-agent", Host: core.HostIndependent}, recognized: true},
		{name: "cursor server mode", rows: chain("cursor-agent", "sh"), argv: map[int]string{30: "cursor-agent acp"},
			want: RecognizedCaller{Driver: "cursor-agent", Host: core.HostAmbiguous}, recognized: true},
		{name: "cursor positional without explicit mode", rows: chain("cursor-agent", "sh"), argv: map[int]string{30: "cursor-agent fix it"},
			want: RecognizedCaller{Driver: "cursor-agent", Host: core.HostAmbiguous}, recognized: true},
		{name: "two cursor ancestors read no argv", rows: chain("cursor-agent", "cursor-agent"),
			want: RecognizedCaller{Driver: "cursor-agent", Host: core.HostAmbiguous}, recognized: true},
		{name: "cursor argv error is failed", rows: chain("cursor-agent", "sh"), argvErr: map[int]error{30: unreadable}, wantErr: true},
		{name: "codex and pi conflict", rows: chain("codex", "pi"), argv: map[int]string{30: "codex", 20: "pi"},
			want: RecognizedCaller{Conflict: true}, recognized: true},
		{name: "snapshot failure", readErr: unreadable, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			runner := codexHookProbeRunner(func(spec ports.ProcessSpec) (ports.Bounded, error) {
				calls++
				if calls == 1 {
					return ports.Bounded{Stdout: []byte(tc.rows)}, tc.readErr
				}
				pid, err := strconv.Atoi(spec.Args[len(spec.Args)-1])
				if err != nil {
					t.Fatalf("unexpected probe %v", spec.Args)
				}
				if failure, failed := tc.argvErr[pid]; failed {
					return ports.Bounded{}, failure
				}
				args, expected := tc.argv[pid]
				if !expected {
					t.Fatalf("unexpected argv read for %d: %v", pid, spec.Args)
				}
				return ports.Bounded{Stdout: []byte(args)}, nil
			})
			got, recognized, err := (Observer{Process: runner}).IdentifyCaller(t.Context(), 40, tc.markers)
			if got != tc.want || recognized != tc.recognized || (err != nil) != tc.wantErr {
				t.Fatalf("caller = %+v recognized %t error %v, want %+v %t error %t", got, recognized, err, tc.want, tc.recognized, tc.wantErr)
			}
			if err != nil && err.Error() != ErrCallerAncestryUnavailable.Error() && err.Error() != errCallerAncestryTimeout.Error() {
				t.Fatalf("error %q is not a native ancestry display", err)
			}
		})
	}
}
