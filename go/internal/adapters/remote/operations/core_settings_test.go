package operations

import (
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/session"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

// fakeConfig is the part of `tmt config` that Remote calls, over a config.json
// beside the fixture. Values are the words a person types.
func fakeConfig(root string, args []string, fail func(code, message string, status int) int) int {
	path := filepath.Join(root, "config.json")
	defaults := map[string]any{"preambleEvery": 3, "ui.paneBadge": "on", "service.mode": "auto"}
	stored := map[string]any{}
	if data, err := os.ReadFile(path); err == nil {
		if json.Unmarshal(data, &stored) != nil {
			panic("bad config fixture")
		}
	}
	if slices.Equal(args[1:], []string{"ls", "--json"}) {
		settings := []any{}
		for _, key := range []string{"preambleEvery", "ui.paneBadge", "service.mode"} {
			value, changed := stored[key]
			if !changed {
				value = defaults[key]
			}
			settings = append(settings, map[string]any{"key": key, "title": key, "summary": "Text.", "applies": "Now.", "kind": "choice",
				"default": defaults[key], "defaultLabel": "Default", "value": value, "valueLabel": fmt.Sprint(value), "changed": changed, "editable": true})
		}
		fmt.Println(string(mustJSON(map[string]any{"version": 1, "paths": map[string]string{"global": path},
			"groups": []any{map[string]any{"id": "all", "title": "All", "advanced": false, "settings": settings}}})))
		return 0
	}
	if !slices.Equal(args[2:5], []string{"--json", "--global", "--"}) {
		panic(fmt.Sprintf("config write argv %q", args))
	}
	switch key := args[5]; args[1] {
	case "set":
		if len(args) != 7 {
			panic("config set takes one value")
		}
		if args[6] == "refuse-me" {
			return fail("ERROR", "Invalid value for "+key+": "+args[6], 1)
		}
		stored[key] = args[6]
		if key == "preambleEvery" {
			var number int
			if _, err := fmt.Sscan(args[6], &number); err != nil {
				return fail("ERROR", "Invalid value for "+key+": "+args[6], 1)
			}
			stored[key] = number
		}
	case "rm":
		delete(stored, key)
	}
	if err := os.WriteFile(path, mustJSON(stored), 0600); err != nil {
		panic(err)
	}
	if _, err := os.Stat(filepath.Join(root, "config-lost")); err == nil {
		fmt.Println("broken")
		return 0
	}
	fmt.Println(`{"ok":true}`)
	return 0
}

// settingsBrowser is a paired browser over a Core with one stored setting.
type settingsBrowser struct {
	*browser
	core *coreFixture
}

const storedConfig = `{"preambleEvery":5}`

func newSettingsBrowser(t *testing.T, chosen bool) settingsBrowser {
	t.Helper()
	core := newCoreFixture(t)
	core.write("config.json", storedConfig)
	door := newOwnerDoor(t, doorOptions{kind: "browser"})
	b := &browser{ownerDoor: door, app: core.operations(), sid: door.open()}
	if chosen {
		b.designate()
	}
	return settingsBrowser{b, core}
}

func (b settingsBrowser) ask(operation string, input any) map[string]any {
	b.t.Helper()
	b.seq++
	return b.append(b.app, b.wire(b.sid, b.seq, "core.settings."+operation, mustJSON(input)))
}

func (b settingsBrowser) config() string {
	b.t.Helper()
	data, err := os.ReadFile(filepath.Join(b.core.root, "config.json"))
	if err != nil {
		b.t.Fatal(err)
	}
	return string(data)
}

// untouched proves a refusal: the settings file keeps its bytes, Core was not
// asked to write, and nothing waits to be done later.
func (b settingsBrowser) untouched() {
	b.t.Helper()
	if got := b.config(); got != storedConfig {
		b.t.Fatalf("config.json = %s, want it unchanged", got)
	}
	for _, call := range b.core.calls() {
		if call["operation"] != "config ls" {
			b.t.Fatalf("Core was asked to write: %v", call)
		}
	}
	if held := b.count("SELECT (SELECT count(*) FROM operations)+(SELECT count(*) FROM management_receipts)"); held != 0 {
		b.t.Fatalf("%d intents are held", held)
	}
}

func settingValue(t *testing.T, reply map[string]any, key string) any {
	t.Helper()
	for _, group := range reply["groups"].([]any) {
		for _, setting := range group.(map[string]any)["settings"].([]any) {
			if row := setting.(map[string]any); row["key"] == key {
				return row["value"]
			}
		}
	}
	t.Fatalf("%s is not in %v", key, reply)
	return nil
}

func TestTheChosenBrowserChangesACoreSettingThroughCore(t *testing.T) {
	b := newSettingsBrowser(t, true)
	shown := b.ask("show", object_())
	if !equalJSON(t, shown["writable"], []any{"preambleEvery", "ui.paneBadge"}) || shown["readOnlyReason"] != nil || settingValue(t, shown, "preambleEvery") != float64(5) {
		t.Fatal(shown)
	}
	if text := string(mustJSON(shown)); strings.Contains(text, b.core.root) {
		t.Fatalf("a local path left the machine: %s", text)
	}
	saved := b.ask("set", object_("key", "preambleEvery", "seen", 5, "value", 10))
	if saved["state"] != "saved" || settingValue(t, saved, "preambleEvery") != float64(10) || b.config() != `{"preambleEvery":10}` {
		t.Fatal(saved, b.config())
	}
	back := b.ask("set", object_("key", "preambleEvery", "seen", 10, "value", nil))
	if back["state"] != "saved" || settingValue(t, back, "preambleEvery") != float64(3) || b.config() != `{}` {
		t.Fatal(back, b.config())
	}
	if audited := b.count(`SELECT count(*) FROM audit WHERE operation='core.settings.set' AND decision='dispatching'`); audited != 2 {
		t.Fatalf("audited = %d", audited)
	}
}

func TestACoreSettingIsRefusedWithoutAWrite(t *testing.T) {
	change := object_("key", "preambleEvery", "seen", 5, "value", 10)
	const notChosen, scope, invalid = "REMOTE_MANAGEMENT_READ_ONLY", "REMOTE_SCOPE_DENIED", "REMOTE_INPUT_INVALID"

	t.Run("a paired browser that was not chosen", func(t *testing.T) {
		b := newSettingsBrowser(t, false)
		if shown := b.ask("show", object_()); !equalJSON(t, shown["writable"], []any{}) || shown["readOnlyReason"] != "local_cli_required" {
			t.Fatal(shown)
		}
		if got := b.ask("set", change); path(got, "error", "code") != notChosen {
			t.Fatal(got)
		}
		b.untouched()
	})
	t.Run("the choice is withdrawn between read and write", func(t *testing.T) {
		b := newSettingsBrowser(t, true)
		if shown := b.ask("show", object_()); shown["readOnlyReason"] != nil {
			t.Fatal(shown)
		}
		other := b.pair()
		if _, err := b.store.Designate(t.Context(), other.ClientID, testDoor); err != nil {
			t.Fatal(err)
		}
		if got := b.ask("set", change); path(got, "error", "code") != notChosen {
			t.Fatal(got)
		}
		b.untouched()
	})
	t.Run("a replay", func(t *testing.T) {
		b := newSettingsBrowser(t, true)
		b.seq++
		wire := b.wire(b.sid, b.seq, "core.settings.set", mustJSON(change))
		if got := b.append(b.app, wire); got["state"] != "saved" {
			t.Fatal(got)
		}
		b.core.write("config.json", storedConfig)
		calls := len(b.core.calls())
		if got := b.append(b.app, wire); path(got, "error", "code") != "REMOTE_REPLAY" || len(b.core.calls()) != calls || b.config() != storedConfig {
			t.Fatal(got, b.config())
		}
	})
	t.Run("a value that the person did not see", func(t *testing.T) {
		b := newSettingsBrowser(t, true)
		for _, seen := range []any{3, "5", true} {
			got := b.ask("set", object_("key", "preambleEvery", "seen", seen, "value", 10))
			if got["state"] != "stale" || settingValue(t, got, "preambleEvery") != float64(5) {
				t.Fatal(seen, got)
			}
		}
		b.untouched()
	})
	t.Run("a setting outside the closed list", func(t *testing.T) {
		b := newSettingsBrowser(t, true)
		for _, key := range []string{"service.mode", "user.name", "workspace.snapshotEnabled", "workspace.snapshotIntervalMs", "experimental.channel",
			"theme.base", "timeout", "theme", "service", "preambleevery", "--help", ""} {
			for _, value := range []any{"manual", nil} {
				if got := b.ask("set", object_("key", key, "seen", "auto", "value", value)); path(got, "error", "code") != scope {
					t.Fatal(key, got)
				}
			}
		}
		b.untouched()
	})
	t.Run("another kind of device", func(t *testing.T) {
		for _, kind := range []string{"cli", "addon"} {
			core := newCoreFixture(t)
			core.write("config.json", storedConfig)
			door := newOwnerDoor(t, doorOptions{kind: kind})
			b := settingsBrowser{&browser{ownerDoor: door, app: core.operations(), sid: door.open()}, core}
			for _, got := range []map[string]any{b.ask("show", object_()), b.ask("set", change)} {
				if path(got, "error", "code") != scope || len(core.calls()) != 0 {
					t.Fatal(kind, got)
				}
			}
			b.untouched()
		}
	})
	t.Run("input of another shape", func(t *testing.T) {
		b := newSettingsBrowser(t, true)
		for _, input := range []any{
			object_("key", "preambleEvery", "value", 10),
			object_("key", "preambleEvery", "seen", 5),
			object_("key", "preambleEvery", "seen", nil, "value", 10),
			object_("key", "preambleEvery", "seen", 5, "value", 10, "global", false),
			object_("key", "preambleEvery", "seen", 5, "value", []any{10}),
			object_("key", "preambleEvery", "seen", 5, "value", 1.5),
			object_("key", "preambleEvery", "seen", 5, "value", -1),
			object_("key", "preambleEvery", "seen", 5, "value", ""),
			object_("key", "preambleEvery", "seen", 5, "value", "a\nb"),
			object_("key", "preambleEvery", "seen", 5, "value", strings.Repeat("a", coreSettingTextBytes+1)),
			object_("key", strings.Repeat("a", managementInputBytes), "seen", 5, "value", 1),
		} {
			if got := b.ask("set", input); path(got, "error", "code") != invalid {
				t.Fatal(input, got)
			}
		}
		if got := b.ask("show", object_("key", "preambleEvery")); path(got, "error", "code") != invalid {
			t.Fatal(got)
		}
		b.untouched()
	})
	t.Run("a value that Core refuses", func(t *testing.T) {
		b := newSettingsBrowser(t, true)
		got := b.ask("set", object_("key", "preambleEvery", "seen", 5, "value", "refuse-me"))
		if !equalJSON(t, got, object_("state", "refused", "reason", "invalid_value")) || b.config() != storedConfig {
			t.Fatal(got, b.config())
		}
	})
}

// The network entry has its own sessions, made for its own origin. The key of
// the chosen browser gets none there, and its loopback session is unknown there,
// whatever the request says about where it comes from.
func TestTheNetworkEntryNeverChangesACoreSetting(t *testing.T) {
	b := newSettingsBrowser(t, true)
	b.seq++
	wire := b.wire(b.sid, b.seq, "core.settings.set", mustJSON(object_("key", "preambleEvery", "seen", 5, "value", 10)))
	const address = "https://team.example.test"
	window := remoteprotocol.NewID()
	entry := session.New(session.Config{MachineID: b.id, WindowID: window, DoorOrigin: address, CookiePath: "/x/",
		Key: b.machine, Store: b.store, Idle: session.Idle, SessionLimit: func() *int { return nil }})
	service := session.NewMessageService(entry, 65536, b.app)
	for _, origin := range []string{address, testDoor} {
		for _, at := range []string{window, b.window} {
			wire["windowId"] = at
			b.resign(wire)
			if reply, err := service.Append(t.Context(), &origin, mustJSON(wire)); err == nil && !strings.Contains(string(reply), `"error"`) {
				t.Fatalf("%s: %s", origin, reply)
			}
			open := b.wire("new", 0, "session.open", mustJSON(object_("clientNonce", strings.Repeat("1", 32))))
			open["windowId"] = at
			b.resign(open)
			if proof, ok := entry.Open(t.Context(), &origin, mustJSON(open)); ok && proof.Cookie != "" {
				t.Fatalf("%s: the network entry opened a session for the loopback key", origin)
			}
		}
	}
	if len(b.core.calls()) != 0 {
		t.Fatal(b.core.calls())
	}
	b.untouched()
}

// A write whose answer is lost is unknown; the browser reads what holds now.
func TestALostCoreSettingAnswerIsReadNotRepeated(t *testing.T) {
	b := newSettingsBrowser(t, true)
	b.core.write("config-lost", "")
	if got := b.ask("set", object_("key", "preambleEvery", "seen", 5, "value", 10)); !equalJSON(t, got, object_("state", "unknown")) {
		t.Fatal(got)
	}
	if shown := b.ask("show", object_()); settingValue(t, shown, "preambleEvery") != float64(10) {
		t.Fatal(shown)
	}
	writes := 0
	for _, call := range b.core.calls() {
		if call["operation"] == "config set" {
			writes++
		}
	}
	if writes != 1 {
		t.Fatalf("Core was asked to write %d times", writes)
	}
}

// The page learns from the door's settings read what this browser may change;
// the signed operation says the same. Neither authorizes a change.
func TestBothSettingsReadsAgreeOnWhatABrowserMayChange(t *testing.T) {
	core := newCoreFixture(t)
	core.write("config.json", storedConfig)
	h := loopbackWithCore(t, "browser", 0, core)
	page := h.tab()
	sequence := 0
	ask := func(operation string, input any) map[string]any {
		t.Helper()
		sequence++
		answer, _ := h.exchange(h.wire(page.id, sequence, "core.settings."+operation, mustJSON(input)), h.origin, "", 200)
		return answer
	}
	choose := func(client string) {
		t.Helper()
		if err := h.sessions.WithStoreOnly(func(store *remotestore.Store) error {
			_, err := store.Designate(t.Context(), client, h.origin)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	agree := func(state string, writable []any, reason any) {
		t.Helper()
		var read map[string]any
		if err := json.Unmarshal([]byte(h.get(page.cookie, testPrefix+"/x/-/config", 200)), &read); err != nil || read["state"] != "ok" {
			t.Fatal(state, read, err)
		}
		shown := ask("show", object_())
		for name, answer := range map[string]map[string]any{"the door": read, "the operation": shown} {
			why, named := answer["readOnlyReason"]
			if !equalJSON(t, answer["writable"], writable) || !named || why != reason {
				t.Fatalf("%s, %s: writable %v, reason %v", state, name, answer["writable"], why)
			}
		}
		if !equalJSON(t, read["groups"], shown["groups"]) {
			t.Fatalf("%s: groups differ", state)
		}
	}
	refused := func(state string) {
		t.Helper()
		got := ask("set", object_("key", "preambleEvery", "seen", 5, "value", 10))
		data, err := os.ReadFile(filepath.Join(core.root, "config.json"))
		if path(got, "error", "code") != "REMOTE_MANAGEMENT_READ_ONLY" || err != nil || string(data) != storedConfig {
			t.Fatal(state, got, string(data), err)
		}
	}
	all, none := []any{"preambleEvery", "ui.paneBadge"}, []any{}
	other := (&browser{ownerDoor: h.ownerDoor}).pair()

	agree("a paired browser that was not chosen", none, "local_cli_required")
	refused("a paired browser that was not chosen")
	choose(h.grant.ClientID)
	agree("the chosen browser", all, nil)
	// The answer that tabs share is fresh for some seconds; the right is not part of it.
	choose(other.ClientID)
	agree("the choice was just withdrawn", none, "local_cli_required")
	refused("the choice was just withdrawn")
	choose(h.grant.ClientID)
	agree("chosen again", all, nil)
	h.oracle("UPDATE members SET role='user'")
	agree("a guest", none, "local_cli_required")
	refused("a guest")
	if h.get("", testPrefix+"/x/-/config", 404) != "{}" {
		t.Fatal("a request without a session got an answer")
	}
}
