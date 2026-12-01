package invoke

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestTmuxGuardRefusesHostSelectorsAndAliasesBeforeSpawn(t *testing.T) {
	root := t.TempDir()
	hostBase := filepath.Join(root, "host")
	host := filepath.Join(hostBase, "tmux-"+strconv.Itoa(os.Getuid()))
	private := filepath.Join(root, "private")
	for _, dir := range []string{host, private} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	socket := filepath.Join(host, "default")
	alias := filepath.Join(private, "link")
	if err := os.Symlink(socket, alias); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		args  []string
		env   []string
		block bool
	}{
		{"explicit", []string{"-u", "-S", socket, "list-panes"}, nil, true},
		{"attached flag", []string{"-uS" + socket, "list-panes"}, nil, true},
		{"default", []string{"list-panes"}, []string{"TMUX_TMPDIR=" + hostBase}, true},
		{"label", []string{"-L", "named", "list-panes"}, []string{"TMUX_TMPDIR=" + hostBase}, true},
		{"passed through claim", []string{"list-panes"}, []string{"TMUX=" + socket + ",42,0"}, true},
		{"symlink", []string{"-S", alias, "list-panes"}, nil, true},
		{"explicit private", []string{"-S", filepath.Join(private, "s"), "list-panes"}, []string{"TMUX=" + socket + ",42,0"}, false},
		{"host text in command", []string{"display-message", "-p", "-S", socket}, []string{"TMUX_TMPDIR=" + private}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			marker := filepath.Join(t.TempDir(), "marker")
			if err := InitTmuxGuard(marker, []string{host}); err != nil {
				t.Fatal(err)
			}
			env := append(append([]string(nil), tc.env...), TmuxGuardEnv+"="+marker)
			refusal := CheckTmuxTestSocket(tc.args, env)
			if errors.Is(refusal, ErrTestHostTmux) != tc.block || (refusal != nil) != tc.block {
				t.Fatalf("preflight = %v, want refusal %t", refusal, tc.block)
			}
			if err := CheckTmuxGuardMarker(marker); (err != nil) != tc.block {
				t.Fatalf("suite check = %v, want refusal %t", err, tc.block)
			}
		})
	}
}

func TestTmuxGuardComparesPhysicalHostDirectories(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "marker")
	host := filepath.Join("/tmp", "tmux-"+strconv.Itoa(os.Getuid()))
	if err := InitTmuxGuard(marker, []string{host}); err != nil {
		t.Fatal(err)
	}
	physical, err := filepath.EvalSymlinks("/tmp")
	if err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(physical, filepath.Base(host), "default")
	if err := CheckTmuxTestObservedSocket(socket, []string{TmuxGuardEnv + "=" + marker}); !errors.Is(err, ErrTestHostTmux) {
		t.Fatalf("physical host directory = %v", err)
	}
}

// The host check behind the guard's conditional TMUX drop must treat every
// alias of a recorded host directory as host: the /tmp alias in either
// direction and a symlinked directory. A truly private socket is not host.
func TestTmuxTestHostSocketCanonicalizesAliases(t *testing.T) {
	physicalTmp, err := filepath.EvalSymlinks("/tmp")
	if err != nil {
		t.Fatal(err)
	}
	uidDir := "tmux-" + strconv.Itoa(os.Getuid())
	private := t.TempDir()
	linkedHost := filepath.Join(private, "real-host")
	if err := os.Mkdir(linkedHost, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(private, "link-to-host")
	if err := os.Symlink(linkedHost, link); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, root, socket string
		host               bool
	}{
		{"alias root, physical socket", filepath.Join("/tmp", uidDir), filepath.Join(physicalTmp, uidDir, "default"), true},
		{"physical root, alias socket", filepath.Join(physicalTmp, uidDir), filepath.Join("/tmp", uidDir, "default"), true},
		{"symlinked socket directory", linkedHost, filepath.Join(link, "default"), true},
		{"not yet created socket under host", filepath.Join("/tmp", uidDir), filepath.Join("/tmp", uidDir, "missing", "s"), true},
		{"private socket", filepath.Join("/tmp", uidDir), filepath.Join(private, "s"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			marker := filepath.Join(t.TempDir(), "marker")
			if err := InitTmuxGuard(marker, []string{tc.root}); err != nil {
				t.Fatal(err)
			}
			host, err := IsTmuxTestHostSocket(marker, tc.socket)
			if err != nil || host != tc.host {
				t.Fatalf("IsTmuxTestHostSocket(%q under %q) = %v, %v; want %v", tc.socket, tc.root, host, err, tc.host)
			}
		})
	}
}
