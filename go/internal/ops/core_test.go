package ops

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// executableStub is the one program every test script runs through: it
// sources the test's body from path.sh.
const executableStub = "#!/bin/sh\n. \"$0.sh\"\n"

// The Cron and Checklist fakes use only the standard library. Skip site
// initialization on every call while retaining the interpreter's bytecode cache.
const pythonCoreCommand = `if [ "$1" = api ] && [ "$2" = --session ]; then
  exec python3 -S "${0%/*}/core_session.py"
fi
exec python3 -S "${0%/*}/core.py" "$@"
`

// Serial service tests can share the interpreter within one private fixture.
// Non-API commands still launch separately. Keep the one-shot path for tests
// of command dispatch, interruption and process lifetime.
func fixtureSession(t *testing.T, core *Core) *Core {
	t.Helper()
	script, err := os.ReadFile("testdata/core_session.py")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(core.executable), "core_session.py"), script, 0600); err != nil {
		t.Fatal(err)
	}
	session := core.BoardReader()
	t.Cleanup(func() {
		if err := session.CloseReader(); err != nil {
			t.Error(err)
		}
	})
	return session
}

// writeExecutable makes path run body. Parallel tests fork all the time,
// and a child forked while this process holds an executed file open for
// writing keeps that descriptor until its own exec, so running the file
// then fails with ETXTBSY (#7700). The executed file is therefore the shared
// stub, written once and hard-linked (clitest.LinkScript, #7731); the body
// beside it is only read.
func writeExecutable(t *testing.T, path, body string) {
	t.Helper()
	writeRawExecutable(t, path, boardReadsAsCommands+body)
}

// writeRawExecutable is a fake that sees every request as sent.
func writeRawExecutable(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path+".sh", []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := clitest.LinkScript(path, executableStub); err != nil {
		t.Fatal(err)
	}
}

// A private script stands in for tmt (core.rs tests use Core::at the same way).
func fakeTMT(t *testing.T, script string) *Core {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tmt")
	writeExecutable(t, path, script+"\n")
	return &Core{executable: path}
}

// boardReadsAsCommands lets a fake Core written for commands answer the
// board API reads Core serves from the same documents (contracts/
// extension-api.md): board.members is `ls --json`, board.rooms is
// `room list --json` and board.inbox is
// `inbox --identity <id> --limit <n> --json`. Any other request reaches the
// script unchanged. A fake that must see the request itself (to prove no
// process starts) uses writeRawExecutable.
const boardReadsAsCommands = `if [ "$1" = api ] && [ $# -eq 1 ] && [ -z "$TMT_FAKE_API" ]; then
  request=$(cat)
  case "$request" in
  *'"operation":"board.members"'*) TMT_FAKE_API=1 exec "$0" ls --json ;;
  *'"operation":"board.rooms"'*) TMT_FAKE_API=1 exec "$0" room list --json ;;
  *'"operation":"board.inbox"'*)
    id=$(printf '%s' "$request" | sed -E 's/.*"identityId":"([^"]*)".*/\1/')
    limit=$(printf '%s' "$request" | sed -E 's/.*"limit":([0-9]+).*/\1/')
    TMT_FAKE_API=1 exec "$0" inbox --identity "$id" --limit "$limit" --json ;;
  esac
  printf '%s\n' "$request" | TMT_FAKE_API=1 "$0" "$@"
  exit $?
fi
`

func TestDiscoveryUsesAnAbsoluteSuppliedPathOrPath(t *testing.T) {
	if _, err := discoverCoreWith("relative/tmt", true, ""); err == nil || err.Message != "TMT_EXECUTABLE must be an absolute path." {
		t.Fatalf("relative = %v", err)
	}
	if _, err := discoverCoreWith("", false, t.TempDir()); err == nil || err.Code != "SQUAD_CORE_UNAVAILABLE" || err.Message != "Could not find the tmt executable; run through `tmt ops squad`." {
		t.Fatalf("missing = %v", err)
	}
	core := fakeTMT(t, "exit 0")
	found, err := discoverCoreWith("", false, "/nonexistent"+string(os.PathListSeparator)+filepath.Dir(core.executable))
	if err != nil || found.executable != core.executable {
		t.Fatalf("PATH = %+v, %v", found, err)
	}
	self, _ := os.Executable()
	if _, err := discoverCoreWith(self, true, ""); err == nil || err.Message != "TMT_EXECUTABLE (or tmt on PATH) selects Squad itself; select the Core tmt executable." {
		t.Fatalf("self = %v", err)
	}
}

func TestCoreCallsReturnDocumentsAndCoreErrors(t *testing.T) {
	core := fakeTMT(t, `if [ "$1" = api ]; then read -r request; printf '{"echo":%s}\n' "$request"; exit 0; fi
case "$*" in
  "ok --json") printf '{"b":1,"a":[2.50,"x"]}\n';;
  "fail --json") printf '{"error":{"code":"ROOM_NOT_FOUND","message":"No room.","signalled":true},"requestId":"req_1"}\n'; exit 1;;
  "text") printf 'hello\n';;
  "bad") printf 'error: it broke\n' >&2; exit 2;;
  *) printf 'not json'; exit 0;;
esac`)
	document, err := core.JSON("ok")
	if err != nil || Encode(document) != `{"b":1,"a":[2.50,"x"]}` {
		t.Fatalf("json = %s, %v", Encode(document), err)
	}
	_, err = core.JSON("fail")
	if err == nil || err.Code != "ROOM_NOT_FOUND" || err.Message != "No room." || err.Request != "req_1" || err.Signalled == nil || !*err.Signalled {
		t.Fatalf("core error = %+v", err)
	}
	if _, err = core.JSON("other"); err == nil || err.Message != "tmt returned no JSON document." {
		t.Fatalf("no document = %v", err)
	}
	if text, err := core.Text("text"); err != nil || text != "hello\n" {
		t.Fatalf("text = %q, %v", text, err)
	}
	if _, err := core.Text("bad"); err == nil || err.Code != "COMMAND_FAILED" || err.Message != "it broke" {
		t.Fatalf("text failure = %v", err)
	}
	document, err = core.API("rooms.roster", Obj("room", "r"))
	if err != nil || Encode(document) != `{"echo":{"version":1,"operation":"rooms.roster","input":{"room":"r"}}}` {
		t.Fatalf("api = %s, %v", Encode(document), err)
	}
	document, err = core.APIWrite("x", Obj(), "")
	if err != nil || Encode(Path(document, "echo", "originator")) != `"anonymous"` {
		t.Fatalf("anonymous write = %s, %v", Encode(document), err)
	}
}

func TestBoardReaderSharesOneSessionAndClosesItAfterLaneExit(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SESSION_LOG", filepath.Join(dir, "log"))
	owner := fakeTMT(t, `[ "$*" = "api --session" ] || exit 1
echo opened >> "$SESSION_LOG"
while read -r request; do
 case "$request" in
 *changes.cursor*) echo '{"cursor":7}' ;;
 *) echo '{"error":{"code":"BAD_READ","message":"refused"}}' ;;
 esac
done
echo closed >> "$SESSION_LOG"`).BoardReader()
	reader := owner.Cancellable(func() bool { return false })
	cursor := changeCursor(reader)
	_, failure := reader.API("unknown", Obj())
	if err := owner.CloseReader(); err != nil {
		t.Fatal(err)
	}
	if cursor == nil || *cursor != 7 || failure == nil || failure.Code != "BAD_READ" {
		t.Fatalf("cursor %v, failure %v", cursor, failure)
	}
	log, err := os.ReadFile(filepath.Join(dir, "log"))
	if err != nil || string(log) != "opened\nclosed\n" {
		t.Fatalf("session lifecycle %q %v", log, err)
	}
}
