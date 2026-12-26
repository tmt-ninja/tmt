package ptyprotocol

import (
	"bytes"
	"encoding/binary"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func strPtr(s string) *string { return &s }
func u64Ptr(v uint64) *uint64 { return &v }
func exitPtr(e Exit) *Exit    { return &e }

func TestCoreControlsRoundTripSeparatelyFromAttachFrames(t *testing.T) {
	controls := []Control{
		{Tag: ControlInspect},
		{Tag: ControlCapabilities},
		{Tag: ControlTerminal},
		{Tag: ControlTerminalDetail},
		{
			Tag:         ControlTerminalRun,
			Owner:       "11111111-1111-4111-8111-111111111111",
			MemberPID:   123,
			MemberStart: "start-token",
			Command:     "printf '%s' 'hello world'",
		},
		{Tag: ControlAwaitLaunch},
		{Tag: ControlWaitLauncher},
		{Tag: ControlLaunchReady, PanePID: 123},
		{Tag: ControlCapture},
		{Tag: ControlPublish, PanePID: 123, Key: "binding", Marker: "marker"},
		{Tag: ControlPublishIf, PanePID: 123, Key: "binding", ExpectedKey: nil, Marker: "marker"},
		{Tag: ControlClear, Key: "binding"},
		{Tag: ControlPaste, Data: []byte("two lines\nkept together")},
		{Tag: ControlEnter},
		{Tag: ControlResume},
		{Tag: ControlRelaunch, RelaunchKind: RelaunchResume, Program: []string{"/bin/tmt", "resume", ""}},
		{Tag: ControlRelaunch, RelaunchKind: RelaunchShell, Program: []string{"/bin/sh"}},
		{Tag: ControlClose},
	}
	for _, ctrl := range controls {
		c := ctrl
		frame := ClientMessage{Tag: ClientControl, Control: &c}
		if k := frame.Kind(); k < 0x20 || k > 0x30 {
			t.Errorf("control kind %#02x outside 0x20..=0x30", k)
		}
		roundTripClient(t, frame)
	}

	replies := []ControlReply{
		{Tag: ReplyState, SupervisorPID: 12, PanePID: 123},
		{
			Tag: ReplyState, SupervisorPID: 12, PanePID: 123,
			KeyIdleMs: u64Ptr(0), Marker: strPtr("marker"), Paused: true,
			Ended: exitPtr(Exit{Kind: ExitSignal, Value: 2}), Shell: true, Relaunching: true,
		},
		{
			Tag: ReplyState, SupervisorPID: 12, PanePID: 123,
			Ended: exitPtr(Exit{Kind: ExitCode, Value: -1}),
		},
		{Tag: ReplyState, Headless: true, SupervisorPID: 12, PanePID: 123, Marker: strPtr("member")},
		{Tag: ReplyLaunched, Text: "committed-marker"},
		{Tag: ReplyTerminalRan, TerminalRan: TerminalRunSubmitted},
		{Tag: ReplyTerminalRan, TerminalRan: TerminalRunStale},
		{Tag: ReplyTerminalRan, TerminalRan: TerminalRunBusy},
		{Tag: ReplyTerminalRan, TerminalRan: TerminalRunEnded},
		{Tag: ReplyApplied, Applied: true},
		{Tag: ReplyApplied, Applied: false},
		{Tag: ReplyCapabilities, CapResume: true, CapRelaunch: true, CapClose: true},
		{Tag: ReplyCapabilities},
		{Tag: ReplyCapabilities, CapResume: true, CapClose: true},
		{Tag: ReplyCapabilities, CapClose: true, CapTerminal: true},
		{Tag: ReplyTerminal, Owner: "11111111-1111-4111-8111-111111111111", CreatedMs: 1_762_300_000_000, Busy: true},
		{Tag: ReplyTerminal, Owner: "11111111-1111-4111-8111-111111111111", CreatedMs: 0, Busy: false},
		{Tag: ReplyTerminalDetail, Owner: "11111111-1111-4111-8111-111111111111", CreatedMs: 7, Busy: true, ShellName: strPtr("zsh"), ProgramName: strPtr("cargo")},
		{Tag: ReplyTerminalDetail, Owner: "11111111-1111-4111-8111-111111111111", CreatedMs: 7, Busy: false},
		{Tag: ReplyScreen, Text: ""},
		{Tag: ReplyScreen, Text: "visible"},
		{Tag: ReplyError, Text: "screen exceeds capture bound"},
	}
	for _, rep := range replies {
		r := rep
		roundTripServer(t, ServerMessage{Tag: ServerControl, Control: &r})
	}
}

func TestLegacyPublishAndResumeAndPasteAndDimensions(t *testing.T) {
	pub := ClientMessage{
		Tag:     ClientControl,
		Control: &Control{Tag: ControlPublish, PanePID: 123, Key: "b", Marker: "m"},
	}
	wantPub := []byte{0x21, 0, 0, 0, 10, 0, 0, 0, 123, 0, 1, 'b', 0, 1, 'm'}
	if !bytes.Equal(pub.Encode(), wantPub) {
		t.Errorf("legacy publish bytes = %x, want %x", pub.Encode(), wantPub)
	}
	res := ClientMessage{Tag: ClientControl, Control: &Control{Tag: ControlResume}}
	if !bytes.Equal(res.Encode(), []byte{0x2b, 0, 0, 0, 0}) {
		t.Errorf("resume bytes = %x", res.Encode())
	}
	if _, err := ReadClientMessage(0x2b, []byte{0}); err == nil {
		t.Errorf("non-empty resume accepted")
	}

	paste := bytes.Repeat([]byte{'x'}, MaxPayload)
	roundTripClient(t, ClientMessage{Tag: ClientControl, Control: &Control{Tag: ControlPaste, Data: paste}})
	if _, err := ReadControl(0x24, make([]byte, MaxPayload+1)); err == nil {
		t.Errorf("oversized paste accepted")
	}

	if _, err := NewSize(1000, 1000); err != nil {
		t.Errorf("Size(1000,1000) failed: %v", err)
	}
	if _, err := NewSize(1001, 1); err == nil {
		t.Errorf("Size(1001,1) accepted")
	}
	if _, err := NewSize(1, 1001); err == nil {
		t.Errorf("Size(1,1001) accepted")
	}
	if _, err := ReadClientMessage(0x03, []byte{0x03, 0xe9, 0, 1}); err == nil {
		t.Errorf("client resize 1001 cols accepted")
	}
	if _, err := ReadServerMessage(0x86, []byte{0, 1, 0x03, 0xe9}); err == nil {
		t.Errorf("server resized 1001 rows accepted")
	}

	// Malformed controls never become input.
	for _, tc := range []struct {
		kind byte
		data []byte
	}{
		{0x20, []byte{1}},
		{0x21, nil},
		{0x22, nil},
		{0x23, []byte{1}},
		{0x24, make([]byte, MaxPayload+1)},
		{0x25, []byte{1}},
	} {
		if _, err := ReadClientMessage(tc.kind, tc.data); err == nil {
			t.Errorf("malformed control kind=%#02x accepted", tc.kind)
		}
	}
	if _, err := ReadServerMessage(0xa1, []byte{2}); err == nil {
		t.Errorf("Applied(2) accepted")
	}
	if _, err := ReadServerMessage(0xa0, make([]byte, 16)); err == nil {
		t.Errorf("State with zero pids accepted")
	}
}

func TestStateBackwardCompatibilityAndCapabilityFlags(t *testing.T) {
	var legacy []byte
	legacy = binary.BigEndian.AppendUint32(legacy, 12)
	legacy = binary.BigEndian.AppendUint32(legacy, 123)
	legacy = binary.BigEndian.AppendUint64(legacy, math.MaxUint64)
	legacy = append(legacy, 0, 1, 'm')

	msg, err := ReadServerMessage(0xa0, legacy)
	if err != nil || msg.Control.SupervisorPID != 12 || msg.Control.PanePID != 123 ||
		msg.Control.KeyIdleMs != nil || msg.Control.Marker == nil || *msg.Control.Marker != "m" ||
		msg.Control.Paused || msg.Control.Ended != nil || msg.Control.Shell || msg.Control.Relaunching {
		t.Fatalf("legacy state decode mismatch: %+v err=%v", msg.Control, err)
	}

	for _, pausedByte := range []byte{0, 1} {
		cur := append(bytes.Clone(legacy), pausedByte)
		m, err := ReadServerMessage(0xa0, cur)
		if err != nil || m.Control.Paused != (pausedByte == 1) {
			t.Errorf("paused=%d decode failed: %+v err=%v", pausedByte, m.Control, err)
		}
	}

	full := append(bytes.Clone(legacy), 0, 1, 0, 0, 0, 3, 1, 1)
	m, err := ReadServerMessage(0xa0, full)
	if err != nil || m.Control.Ended == nil || m.Control.Ended.Kind != ExitCode || m.Control.Ended.Value != 3 ||
		!m.Control.Shell || !m.Control.Relaunching {
		t.Fatalf("full state decode mismatch: %+v err=%v", m.Control, err)
	}

	for _, trailing := range [][]byte{
		{2}, {0xff}, {0, 0}, {1, 0}, {0, 0, 0, 0, 0, 0, 0},
		{0, 0, 0, 0, 0, 0, 0, 2}, {0, 0, 0, 0, 0, 0, 2, 0},
		{0, 3, 0, 0, 0, 0, 0, 0}, {0, 0, 0, 0, 0, 1, 0, 0},
		{0, 1, 0, 0, 0, 0, 0, 0, 0},
	} {
		if _, err := ReadServerMessage(0xa0, append(bytes.Clone(legacy), trailing...)); err == nil {
			t.Errorf("invalid state trailing %v accepted", trailing)
		}
	}

	// Capability flags read every bit and require exactly one byte.
	allCaps, err := ReadServerMessage(0xa5, []byte{0xff})
	if err != nil || !allCaps.Control.CapResume || !allCaps.Control.CapRelaunch || !allCaps.Control.CapClose ||
		!allCaps.Control.CapTerminal || !allCaps.Control.CapTermDetail || !allCaps.Control.CapTermRun || !allCaps.Control.CapTermScript {
		t.Errorf("0xff capability flags: %+v err=%v", allCaps.Control, err)
	}
	unknownOnly, err := ReadServerMessage(0xa5, []byte{0xc0})
	if err != nil || unknownOnly.Control.CapResume || unknownOnly.Control.CapTermRun || !unknownOnly.Control.CapTermScript {
		t.Errorf("0xc0 capability flags: %+v err=%v", unknownOnly.Control, err)
	}
	if _, err := ReadServerMessage(0xa5, nil); err == nil {
		t.Errorf("empty capability flags accepted")
	}
	if _, err := ReadServerMessage(0xa5, []byte{1, 0}); err == nil {
		t.Errorf("2-byte capability flags accepted")
	}
}

func TestRelaunchCloseTerminalDetailAndTerminalRunStrictness(t *testing.T) {
	relaunch := ClientMessage{
		Tag:     ClientControl,
		Control: &Control{Tag: ControlRelaunch, RelaunchKind: RelaunchNew, Program: []string{"a"}},
	}
	wantRelaunch := []byte{0x2c, 0, 0, 0, 6, 1, 0, 1, 0, 1, 'a'}
	if !bytes.Equal(relaunch.Encode(), wantRelaunch) {
		t.Errorf("relaunch bytes = %x, want %x", relaunch.Encode(), wantRelaunch)
	}
	tooManyWords := append([]byte{0, 1, 1}, bytes.Repeat([]byte{0, 1, 'a'}, 257)...)
	for _, bad := range [][]byte{
		{0, 0, 0}, {3, 0, 1, 0, 1, 'a'}, {0, 0, 1, 0, 0},
		{0, 0, 2, 0, 1, 'a'}, {0, 0, 1, 0, 1, 'a', 0}, tooManyWords,
	} {
		if _, err := ReadClientMessage(0x2c, bad); err == nil {
			t.Errorf("malformed relaunch %x accepted", bad[:min(len(bad), 16)])
		}
	}

	detailPayload := func(busy byte, shell, prog []byte) []byte {
		var p []byte
		p = binary.BigEndian.AppendUint16(p, 1)
		p = append(p, 'x')
		p = binary.BigEndian.AppendUint64(p, 7)
		p = append(p, busy)
		for _, s := range [][]byte{shell, prog} {
			p = binary.BigEndian.AppendUint16(p, uint16(len(s)))
			p = append(p, s...)
		}
		return p
	}

	// Released Terminal reply exact bytes, strict fields, and refusal of trailing detail names.
	termReply := ControlReply{Tag: ReplyTerminal, Owner: "x", CreatedMs: 7, Busy: true}
	var gotTermPayload []byte
	termReply.WritePayload(&gotTermPayload)
	wantTermPayload := []byte{0, 1, 'x', 0, 0, 0, 0, 0, 0, 0, 7, 1}
	if !bytes.Equal(gotTermPayload, wantTermPayload) {
		t.Errorf("ReplyTerminal payload = %x, want %x", gotTermPayload, wantTermPayload)
	}
	for _, bad := range [][]byte{
		{0, 0, 0, 0, 0, 0, 0, 0, 0, 7, 0},      // empty owner
		{0, 1, 'x', 0, 0, 0, 0, 0, 0, 0, 7, 2}, // invalid flag byte
		{0, 1, 'x', 0, 0, 0, 0, 0, 0, 0, 7},    // missing flag byte
	} {
		if _, err := ReadServerMessage(0xa6, bad); err == nil {
			t.Errorf("0xa6 accepted malformed terminal payload %x", bad)
		}
	}
	if _, err := ReadServerMessage(0xa6, detailPayload(1, []byte("zsh"), []byte("cargo"))); err == nil {
		t.Errorf("0xa6 accepted trailing detail names")
	}

	// TerminalDetail cleans escape sequences on write and read, and drops program when not busy.
	m, err := ReadServerMessage(0xa7, detailPayload(1, []byte("zsh"), []byte("\x1b[31mcargo\x1b]0;x\x07")))
	if err != nil || m.Control.ShellName == nil || *m.Control.ShellName != "zsh" ||
		m.Control.ProgramName == nil || *m.Control.ProgramName != "[31mcargo]0;x" {
		t.Errorf("detail escape cleaning: %+v err=%v", m.Control, err)
	}
	long := strings.Repeat("編譯", 20)
	cut, ok := DisplayName(long)
	if !ok || len(cut) > NameLimit || !strings.HasPrefix(long, cut) || utf8.RuneCountInString(cut) != NameLimit/3 {
		t.Errorf("DisplayName multibyte truncation: %q ok=%v len=%d", cut, ok, len(cut))
	}
	if _, ok := DisplayName(" \u202e\t "); ok {
		t.Errorf("blank+bidi DisplayName should be empty")
	}
	if got, ok := DisplayName("  vim\x1b "); !ok || got != "vim" {
		t.Errorf("DisplayName(vim) = (%q, %v)", got, ok)
	}

	dirty := ControlReply{
		Tag:         ReplyTerminalDetail,
		Owner:       "x",
		CreatedMs:   7,
		Busy:        false,
		ShellName:   strPtr("\x1b" + long),
		ProgramName: strPtr("sleep"),
	}
	var dirtyPayload []byte
	dirty.WritePayload(&dirtyPayload)
	mDirty, err := ReadServerMessage(0xa7, dirtyPayload)
	if err != nil || mDirty.Control.ShellName == nil || *mDirty.Control.ShellName != cut || mDirty.Control.ProgramName != nil {
		t.Errorf("write-side clean+bound+drop-program mismatch: %+v err=%v", mDirty.Control, err)
	}

	m2, err := ReadServerMessage(0xa7, detailPayload(0, nil, []byte("sleep")))
	if err != nil || m2.Control.ShellName != nil || m2.Control.ProgramName != nil {
		t.Errorf("not-busy detail should drop program: %+v err=%v", m2.Control, err)
	}
	if _, err := ReadServerMessage(0xa7, detailPayload(1, bytes.Repeat([]byte{'a'}, NameLimit+1), nil)); err == nil {
		t.Errorf("oversized detail name accepted")
	}
	if _, err := ReadServerMessage(0xa7, detailPayload(1, []byte{0xff}, nil)); err == nil {
		t.Errorf("non-UTF8 detail name accepted")
	}
	validDetail := detailPayload(1, []byte("zsh"), []byte("cargo"))
	if _, err := ReadServerMessage(0xa7, append(bytes.Clone(validDetail), 0)); err == nil {
		t.Errorf("0xa7 accepted trailing byte")
	}
	if _, err := ReadServerMessage(0xa7, validDetail[:len(validDetail)-2]); err == nil {
		t.Errorf("0xa7 accepted truncated short name")
	}

	// TerminalRun carries only a normalized script (native
	// terminal_run_refuses_hidden_empty_unnormalized_and_oversized_scripts).
	for _, cmd := range []string{"", "   ", " \n\t\n", "echo a\recho b", "echo a\r\necho b", "echo \x00", "echo a\r", "echo \x1b[0m", "echo \u202ehidden"} {
		ctrl := Control{Tag: ControlTerminalRun, Owner: "owner", MemberPID: 1, MemberStart: "start", Command: cmd}
		if _, err := ReadClientMessage(ctrl.Kind(), ctrl.Encode()[5:]); err == nil {
			t.Errorf("TerminalRun accepted invalid command %q", cmd)
		}
	}
	if ValidCommand(strings.Repeat("x", CommandLimit+1)) || !ValidCommand(strings.Repeat("x", CommandLimit)) {
		t.Errorf("ValidCommand length boundary mismatch")
	}
	if _, err := ReadControlReply(0xa8, []byte{4}); err == nil {
		t.Errorf("TerminalRan(4) accepted")
	}
	if _, err := ReadControlReply(0xa8, []byte{0, 0}); err == nil {
		t.Errorf("2-byte TerminalRan accepted")
	}
}

// Native control_tests.rs stop_keys_type_only_escape_enter_or_a_short_slash_command.
func TestStopKeysTypeOnlyEscapeEnterOrAShortSlashCommand(t *testing.T) {
	decode := func(c Control) (Control, error) {
		var payload []byte
		c.WritePayload(&payload)
		return ReadControl(c.Kind(), payload)
	}
	for _, c := range []Control{
		{Tag: ControlStopKey, MemberPID: 7, MemberStart: "start", StopKey: StopKeyEscape},
		{Tag: ControlStopKey, MemberPID: 7, MemberStart: "start", StopKey: StopKeyEnter},
		{Tag: ControlStopKey, MemberPID: 7, MemberStart: "start", StopKey: StopKeyCommand, Command: "/exit"},
		{Tag: ControlStopKey, MemberPID: 7, MemberStart: "start", StopKey: StopKeyCommand, Command: "/quit"},
	} {
		if got, err := decode(c); err != nil || !reflect.DeepEqual(got, c) || c.Kind() != 0x33 {
			t.Fatalf("stop key %+v decoded as %+v, %v", c, got, err)
		}
	}
	if !StopCommand("/" + strings.Repeat("a", StopCommandLimit-1)) {
		t.Fatal("the longest quit command is refused")
	}
	for _, text := range []string{"", "/", "exit", "/Exit", "/exit now", "/exit\n", "/e-x", "rm -rf /", "/" + strings.Repeat("a", StopCommandLimit)} {
		if StopCommand(text) {
			t.Fatalf("%q is a quit command", text)
		}
		if _, err := decode(Control{Tag: ControlStopKey, MemberPID: 7, MemberStart: "start", StopKey: StopKeyCommand, Command: text}); err == nil {
			t.Fatalf("%q must be refused at decode", text)
		}
	}
	if _, err := decode(Control{Tag: ControlStopKey, MemberStart: "start", StopKey: StopKeyEnter}); err == nil {
		t.Fatal("a stop key without a pid decoded")
	}
	var payload []byte
	Control{Tag: ControlStopKey, MemberPID: 7, MemberStart: "start", StopKey: StopKeyEnter}.WritePayload(&payload)
	payload[len(payload)-1] = 3
	if _, err := ReadControl(0x33, payload); err == nil {
		t.Fatal("an unknown stop key tag decoded")
	}
}

// Native control_tests.rs features_and_stop_key_replies_round_trip.
func TestFeaturesAndStopKeyRepliesRoundTrip(t *testing.T) {
	if got, err := ReadControl(Control{Tag: ControlFeatures}.Kind(), nil); err != nil || got.Tag != ControlFeatures {
		t.Fatalf("features probe = %+v, %v", got, err)
	}
	for _, r := range []ControlReply{
		{Tag: ReplyFeatures, Features: FeatureStopKeys},
		{Tag: ReplyFeatures, Features: math.MaxUint32},
		{Tag: ReplyShellProcess, PanePID: 4242},
		{Tag: ReplyShellProcess},
		{Tag: ReplyStopKeyed, StopKeyed: StopKeyTyped},
		{Tag: ReplyStopKeyed, StopKeyed: StopKeyNotForeground},
		{Tag: ReplyStopKeyed, StopKeyed: StopKeyReplaced},
		{Tag: ReplyStopKeyed, StopKeyed: StopKeyBusy},
	} {
		var payload []byte
		r.WritePayload(&payload)
		if got, err := ReadControlReply(r.Kind(), payload); err != nil || !reflect.DeepEqual(got, r) {
			t.Fatalf("reply %+v decoded as %+v, %v", r, got, err)
		}
	}
	if _, err := ReadControlReply(0xaa, []byte{4}); err == nil {
		t.Fatal("an unknown stop key result decoded")
	}
	if _, err := ReadControlReply(0xab, []byte{0, 0, 1}); err == nil {
		t.Fatal("a short features reply decoded")
	}
}

// Native control_tests.rs a_script_keeps_lines_and_tabs_normalizes_crlf_and_refuses_the_rest
// and the admitted half of terminal_run_refuses_hidden_empty_unnormalized_and_oversized_scripts.
func TestScriptKeepsLinesAndTabsNormalizesCRLFAndRefusesTheRest(t *testing.T) {
	if got, ok := Script("cd /tmp\r\n\tpwd\n"); !ok || got != "cd /tmp\n\tpwd\n" {
		t.Fatalf("script = %q, %t", got, ok)
	}
	if ValidCommand("cd /tmp\npwd") {
		t.Fatal("one-line uses stay one line")
	}
	if !Staged("cd /tmp\npwd") || !Staged("printf\tx") || Staged("printf x") {
		t.Fatal("staged mismatch")
	}
	for _, refused := range []string{"", " \n\t", "a\rb", "a\x1bb", "a\x00b", "a\x7fb", "a\u200bb", "a\u2028b"} {
		if _, ok := Script(refused); ok {
			t.Fatalf("script admitted %q", refused)
		}
	}
	if got, ok := Script(strings.Repeat("x", CommandLimit-1) + "\r\n"); !ok || len(got) != CommandLimit {
		t.Fatal("the cap applies after normalization")
	}
	if _, ok := Script(strings.Repeat("x", CommandLimit+1)); ok {
		t.Fatal("an oversized script was admitted")
	}
	run := Control{Tag: ControlTerminalRun, Owner: "owner", MemberPID: 1, MemberStart: "start", Command: "cd /tmp\n\tpwd"}
	if got, err := ReadClientMessage(run.Kind(), run.Encode()[5:]); err != nil || got.Control == nil || !reflect.DeepEqual(*got.Control, run) {
		t.Fatalf("multi-line terminal run = %+v, %v", got, err)
	}
}

// Native control.rs TERMINAL_RENAME (0x31), TERMINAL_NAMED_DETAIL (0x32),
// TERMINAL_RENAME_FLAG (0x40) and TERMINAL_NAMED_DETAILS (0xa9), byte for
// byte: an empty name clears, a name is cleaned on read, and only a reply
// carrying a custom name uses the named kind.
func TestTerminalRenameAndNamedDetailsMatchNativeBytes(t *testing.T) {
	name := "Build shell"
	for _, tc := range []struct {
		control Control
		kind    byte
		payload []byte
	}{
		{Control{Tag: ControlTerminalNamedDetail}, 0x32, nil},
		{Control{Tag: ControlTerminalRename}, 0x31, []byte{0, 0}},
		{Control{Tag: ControlTerminalRename, Name: &name}, 0x31, append([]byte{0, 11}, name...)},
	} {
		var payload []byte
		tc.control.WritePayload(&payload)
		if tc.control.Kind() != tc.kind || !bytes.Equal(payload, tc.payload) {
			t.Fatalf("%+v encoded %#x %v, want %#x %v", tc.control, tc.control.Kind(), payload, tc.kind, tc.payload)
		}
		if got, err := ReadControl(tc.kind, tc.payload); err != nil || !reflect.DeepEqual(got, tc.control) {
			t.Fatalf("%#x %v decoded as %+v, %v", tc.kind, tc.payload, got, err)
		}
	}
	// A name that cleans to nothing is malformed; surrounding space is trimmed.
	if _, err := ReadControl(0x31, []byte{0, 1, 0x1b}); err == nil {
		t.Fatal("a control-character-only name decoded")
	}
	if got, err := ReadControl(0x31, append([]byte{0, 3}, " a "...)); err != nil || got.Name == nil || *got.Name != "a" {
		t.Fatalf("a padded name decoded as %+v, %v", got, err)
	}

	// Capability bit 6, alone and among every bit.
	if got, err := ReadControlReply(0xa5, []byte{0x40}); err != nil || !reflect.DeepEqual(got, ControlReply{Tag: ReplyCapabilities, CapTermRename: true}) {
		t.Fatalf("rename flag decoded as %+v, %v", got, err)
	}
	all, err := ReadControlReply(0xa5, []byte{0xff})
	if err != nil || !all.CapTermRename || !all.CapTermScript || !all.CapResume {
		t.Fatalf("every flag decoded as %+v, %v", all, err)
	}
	var flags []byte
	all.WritePayload(&flags)
	if !bytes.Equal(flags, []byte{0xff}) {
		t.Fatalf("every flag re-encoded as %v", flags)
	}

	shell := "zsh"
	plain := ControlReply{Tag: ReplyTerminalDetail, Owner: "o", CreatedMs: 7, ShellName: &shell}
	named := plain
	named.CustomName = &name
	wantPlain := append(append([]byte{0, 1, 'o', 0, 0, 0, 0, 0, 0, 0, 7, 0, 0, 3}, shell...), 0, 0)
	for _, tc := range []struct {
		reply   ControlReply
		kind    byte
		payload []byte
	}{
		{plain, 0xa7, wantPlain},
		{named, 0xa9, append(append(slices.Clone(wantPlain), 0, 11), name...)},
	} {
		var payload []byte
		tc.reply.WritePayload(&payload)
		if tc.reply.Kind() != tc.kind || !bytes.Equal(payload, tc.payload) {
			t.Fatalf("%+v encoded %#x %v, want %#x %v", tc.reply, tc.reply.Kind(), payload, tc.kind, tc.payload)
		}
		if got, err := ReadControlReply(tc.kind, tc.payload); err != nil || !reflect.DeepEqual(got, tc.reply) {
			t.Fatalf("%#x decoded as %+v, %v", tc.kind, got, err)
		}
	}
	// A named reply whose name is empty reads as no custom name.
	if got, err := ReadControlReply(0xa9, append(slices.Clone(wantPlain), 0, 0)); err != nil || got.CustomName != nil {
		t.Fatalf("an empty custom name decoded as %+v, %v", got, err)
	}
	if _, err := ReadControlReply(0xa9, wantPlain); err == nil {
		t.Fatal("a named reply without its name decoded")
	}
}

// Native lib.rs routes every control kind 0x20..=0x34 to Control::read: a
// rename, a named-detail request, a stop key and a features probe reach the
// supervisor as controls, not as unknown frames.
func TestClientFramesRouteEveryControlKindLikeNative(t *testing.T) {
	name := "x"
	for _, control := range []Control{
		{Tag: ControlTerminalRename, Name: &name},
		{Tag: ControlTerminalNamedDetail},
		{Tag: ControlFeatures},
		{Tag: ControlShellProcess},
	} {
		var payload []byte
		control.WritePayload(&payload)
		got, err := ReadClientMessage(control.Kind(), payload)
		if err != nil || got.Tag != ClientControl || got.Control == nil || !reflect.DeepEqual(*got.Control, control) {
			t.Fatalf("client frame %#x = %+v, %v", control.Kind(), got, err)
		}
	}
	if _, err := ReadClientMessage(0x36, nil); err == nil {
		t.Fatal("kind 0x36 routed as a control")
	}
}
