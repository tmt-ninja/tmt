package core

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestMemberOperationRecordFitsItsMetadataValue(t *testing.T) {
	runtime := &ProcessIncarnation{PID: 4194304, StartIdentity: "ps-v1:Wed Dec 23 18:00:00 2026"}
	operation := MemberOperation{ID: "d092a9fe-c775-455d-9217-135450d5061a", Kind: MemberRestart, State: OperationFailed,
		Driver: DriverClaude, From: DriverCodex, Model: "claude-opus-5-6", Effort: "medium", Fresh: true, WhenIdle: true, Host: HeadlessHost, FromHost: BuiltinHost, Back: true,
		Reason: "one\nline \x1b[31m" + strings.Repeat("過", 200), RequestedAtMs: 1789000000000, SinceMs: 1789000004000,
		Worker: runtime, Owner: runtime, Runtime: runtime, Stopped: true, Launched: true}
	document, ok := operation.Document()
	if !ok {
		t.Fatal("the largest record does not fit")
	}
	read := ReadMemberOperation(document)
	if read == nil {
		t.Fatalf("unreadable: %s", document)
	}
	if !strings.HasPrefix(read.Reason, "one line [31m過") || !strings.HasSuffix(read.Reason, "過…") ||
		!utf8.ValidString(read.Reason) || len(read.Reason) > operationReasonLimit+len("…") {
		t.Errorf("reason %q", read.Reason)
	}
	read.Reason = operation.Reason
	if *read.Worker != *runtime || *read.Owner != *runtime || *read.Runtime != *runtime {
		t.Errorf("processes %+v", read)
	}
	read.Worker, read.Owner, read.Runtime = runtime, runtime, runtime
	if *read != operation {
		t.Errorf("read %+v, want %+v", *read, operation)
	}
	for _, foreign := range []string{"", "null", "restart", "[]", `{"id":"a","kind":"restart"}`, `{"kind":"restart","state":"done"}`} {
		if got := ReadMemberOperation(foreign); got != nil {
			t.Errorf("%q read as %+v", foreign, got)
		}
	}
}

func TestMemberPlaceBelongsToOneOperation(t *testing.T) {
	place := MemberPlace{Operation: "d092a9fe-c775-455d-9217-135450d5061a", Host: "tmux", Socket: strings.Repeat("s", 104),
		PID: 4194304, PaneID: "%4294967295", Folder: strings.Repeat("f", 700)}
	document, ok := place.Document()
	if read := ReadMemberPlace(document, place.Operation); !ok || read == nil || *read != place {
		t.Fatalf("%t, %+v", ok, read)
	}
	if read := ReadMemberPlace(document, "another"); read != nil {
		t.Fatalf("%+v", read)
	}
	place.Folder = strings.Repeat("f", MaxMetadataValueBytes)
	if _, ok := place.Document(); ok {
		t.Fatal("a place that is too long is kept")
	}
}

func TestMemberOperationStates(t *testing.T) {
	for state, want := range map[MemberOperationState][2]bool{
		OperationWaiting: {}, OperationQueued: {true}, OperationHandoff: {true}, OperationStarting: {true},
		OperationNeedsYou: {}, OperationDone: {false, true}, OperationFailed: {false, true},
	} {
		operation := MemberOperation{State: state}
		if got := [2]bool{operation.Working(), operation.Finished()}; got != want {
			t.Errorf("%s working, finished = %v, want %v", state, got, want)
		}
	}
}
