package ops

import (
	"os"
	"path/filepath"
	"testing"
)

func (f *cronFixture) config() *Config {
	config, err := LoadConfig(f.core)
	if err != nil {
		f.t.Fatal(err)
	}
	return config
}

func (f *cronFixture) creates() []any {
	calls, _ := Arr(f.model().Get("calls"))
	var creates []any
	for _, call := range calls {
		if Path(call, "request", "operation") == "dispatch.create" {
			creates = append(creates, Path(call, "request"))
		}
	}
	return creates
}

func TestChatReadsCoreDeliveryWordsAfterAcceptanceAndNeverResendsOnAFailedRead(t *testing.T) {
	const text = "Core changed its words: waiting, not a client guess."
	for _, fails := range []bool{false, true} {
		f := newCronFixture(t)
		f.change(func(m *Object) {
			m.Set("canPassthrough", Obj("available", true))
			Path(m, "members").([]any)[0].(*Object).Get("metadata").(*Object).Set("user", "true")
			m.Set("dispatchWake", "sent")
			m.Set("requestShowFailure", fails)
			m.Set("requestShow", Obj("messageState", Obj("canSendNow", true, "reason", Obj("text", text))))
		})
		sent, err := sendChat(f.core, f.config(), cronUser, cronLead, "hello", "fallback", false)
		if err != nil {
			t.Fatal(err)
		}
		if (sent.messageState != nil) == fails || sent.canSendNow == fails || sent.disposition != dispositionSent {
			t.Fatal(fails, sent)
		}
		if !fails && sent.messageState.text != text {
			t.Fatal(sent.messageState)
		}
		if f.calls("dispatch.create") != 1 {
			t.Fatal("one dispatch")
		}
	}
}

func TestChatCapabilityNeverGuessesAndItsReasonsAreAnOpenSet(t *testing.T) {
	if chatUnavailable(Obj(), "a") == "" {
		t.Fatal("no row is unavailable")
	}
	for _, reason := range []string{"no_pane", "not_running", "awaiting_approval", "future_reason"} {
		for _, available := range []bool{false, true} {
			row := Obj("identities", []any{Obj("id", "a", "found", true, "canPassthrough", Obj("available", available, "reason", reason))})
			if chatUnavailable(row, "a") == "" {
				t.Fatal(reason, available)
			}
		}
	}
	if chatUnavailable(Obj("identities", []any{Obj("id", "a", "found", true, "canPassthrough", Obj("available", true))}), "a") != "" {
		t.Fatal("an available capability without a reason types")
	}
}

func TestChatFreezesItsModeAndRawTextAndKeepsARequestFallback(t *testing.T) {
	for _, direct := range []bool{false, true} {
		for _, keep := range []bool{false, true} {
			f := newCronFixture(t)
			f.change(func(m *Object) {
				m.Set("canPassthrough", Obj("available", direct))
				Path(m, "members").([]any)[0].(*Object).Get("metadata").(*Object).Set("user", "true")
				m.Set("dispatchWake", "sent")
			})
			sent, err := sendChat(f.core, f.config(), cronUser, cronLead, "/yes!\n漢字", "[product · Sol] /yes!\n漢字", keep)
			if err != nil {
				t.Fatal(err)
			}
			if sent.passthrough != direct || (sent.fallback == "") != direct || sent.disposition != dispositionSent {
				t.Fatal(direct, sent)
			}
			creates := f.creates()
			if len(creates) != 1 {
				t.Fatal(len(creates))
			}
			request := creates[0]
			want, mode := "[product · Sol] /yes!\n漢字", any(nil)
			if direct {
				want, mode = "/yes!\n漢字", "passthrough"
			}
			ids, _ := Arr(Path(request, "input", "recipientIds"))
			if Path(request, "identity") != cronUser || len(ids) != 1 || ids[0] != cronLead || Path(request, "input", "room") != nil ||
				Path(request, "input", "message") != want || Path(request, "input", "mode") != mode || (Path(request, "input", "keepReply") == true) != keep {
				t.Fatal(Encode(request))
			}
			// The accepted intent's journal is removed.
			if entries, _ := os.ReadDir(filepath.Join(filepath.Dir(f.config().Path()), "board-dispatches")); len(entries) != 0 {
				t.Fatal(entries)
			}
		}
	}
}

func TestADispatchAcceptanceNamesEachRecipientOnceAndRefusesAMismatch(t *testing.T) {
	recipients := []leadRecipient{{"a", "1", "Sol"}, {"b", "1", "Sol\tx"}, {"a", "2", "Ann"}}
	receipt := Obj("operationId", "op", "items", []any{
		Obj("recipientId", "1", "acceptance", "queued", "requestId", "req_1"),
		Obj("recipientId", "2", "acceptance", "recipientUnavailable"),
	})
	if outcome, err := dispatchAcceptance("op", recipients, receipt); err != nil || outcome != `Sol/Sol\tx: queued; Ann: unavailable` {
		t.Fatal(outcome, err)
	}
	if _, err := dispatchAcceptance("other", recipients, receipt); err == nil {
		t.Fatal("another operation's receipt is refused")
	}
}

func TestDispatchJournalPermissions(t *testing.T) {
	config := &Config{path: filepath.Join(t.TempDir(), "settings", "ops.toml")}
	intent := dispatchIntent{operation: "private", input: Obj("message", "fixture")}
	path, err := intent.journal(config)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]os.FileMode{filepath.Dir(path): 0700, path: 0600} {
		info, err := os.Stat(name)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != want {
			t.Errorf("%s permissions %o, want %o", name, info.Mode().Perm(), want)
		}
	}
}
