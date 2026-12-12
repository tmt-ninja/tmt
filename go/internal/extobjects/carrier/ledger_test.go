package carrier

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/extobjects"
)

var (
	gen, _      = extobjects.ParseUuid4(testGeneration)
	transfer, _ = extobjects.ParseUuid4(otherGeneration)
	ones, _     = extobjects.ParseBytes32("AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE")
	digest, _   = extobjects.ParseSha256Hex("ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad")
)

func request(id uint64, call extobjects.Call) *extobjects.Request {
	return &extobjects.Request{Generation: gen, RequestID: extobjects.Counter(id), Call: call}
}

func configCall() extobjects.Call { return extobjects.ConfigInput{Namespace: ones} }
func beginCall() extobjects.Call {
	return extobjects.BeginInput{TransferID: transfer, Namespace: ones, OpaqueKey: ones, PayloadSHA256: digest, PayloadBytes: 3}
}

func result(id uint64, method extobjects.Method, transferID *extobjects.Uuid4) *extobjects.ResultFrame {
	return &extobjects.ResultFrame{Generation: gen, RequestID: extobjects.Counter(id), Method: method,
		TransferID: transferID, Failure: &extobjects.ErrorCode{Code: extobjects.CodeDenied}}
}

func admit(callback, id uint64, input extobjects.AdmitInput) *extobjects.Admit {
	return &extobjects.Admit{Generation: gen, CallbackID: extobjects.Counter(callback), RequestID: extobjects.Counter(id),
		Boundary: extobjects.CheckpointAcquire, Operation: extobjects.Operation{Input: input}}
}

func admission(callback, id uint64) *extobjects.Admission {
	return &extobjects.Admission{Generation: gen, CallbackID: extobjects.Counter(callback), RequestID: extobjects.Counter(id),
		Decision: extobjects.DecisionAllow}
}

func applied(t *testing.T, l *ledger, f extobjects.Frame, sending bool, want Reason) {
	t.Helper()
	reason, ok := l.apply(f, sending)
	if want == 0 && !ok || want != 0 && (ok || reason != want) {
		t.Fatalf("apply %T sending=%t = %d %t, want %d", f, sending, reason, ok, want)
	}
}

// TestAcceptedConversationPassesInBothRoles mirrors the native ledger row:
// the extension's sends are Remote's receipts and the reverse.
func TestAcceptedConversationPassesInBothRoles(t *testing.T) {
	for _, role := range []Role{RoleExtension, RoleRemote} {
		l := newLedger(role, ContractCaps(), nil)
		extension := role == RoleExtension
		applied(t, l, request(1, beginCall()), extension, 0)
		applied(t, l, admit(1, 1, beginCall().(extobjects.AdmitInput)), !extension, 0)
		applied(t, l, admission(1, 1), extension, 0)
		applied(t, l, result(1, extobjects.MethodBegin, &transfer), !extension, 0)
		applied(t, l, &extobjects.OriginState{Generation: gen, OriginID: transfer, Phase: extobjects.OriginClosed}, !extension, 0)
	}
}

func TestOutOfOrderStaleOrMismatchedFramesAreRefusedAndChangeNothing(t *testing.T) {
	l := newLedger(RoleExtension, ContractCaps(), nil)
	applied(t, l, request(5, beginCall()), true, 0)
	applied(t, l, request(5, configCall()), true, ReasonOrder)
	applied(t, l, request(4, configCall()), true, ReasonOrder)
	applied(t, l, result(5, extobjects.MethodBegin, &transfer), true, ReasonDirection)
	applied(t, l, result(6, extobjects.MethodBegin, &transfer), false, ReasonUnknown)
	applied(t, l, result(5, extobjects.MethodStatus, &transfer), false, ReasonMismatch)
	other := gen
	applied(t, l, result(5, extobjects.MethodBegin, &other), false, ReasonMismatch)
	applied(t, l, admit(1, 5, configCall().(extobjects.AdmitInput)), false, ReasonMismatch)
	applied(t, l, admit(2, 5, beginCall().(extobjects.AdmitInput)), false, 0)
	applied(t, l, admit(3, 5, beginCall().(extobjects.AdmitInput)), false, ReasonBusy)
	applied(t, l, result(5, extobjects.MethodBegin, &transfer), false, ReasonBusy)
	applied(t, l, admission(2, 4), true, ReasonMismatch)
	applied(t, l, admission(9, 5), true, ReasonUnknown)
	applied(t, l, admission(2, 5), true, 0)
	applied(t, l, admission(2, 5), true, ReasonUnknown)
	// A late callback below the high-water mark never satisfies a successor.
	applied(t, l, admit(2, 5, beginCall().(extobjects.AdmitInput)), false, ReasonOrder)
	applied(t, l, result(5, extobjects.MethodBegin, &transfer), false, 0)
	applied(t, l, result(5, extobjects.MethodBegin, &transfer), false, ReasonUnknown)
}

func TestOutstandingEntriesAreBoundedPerChannelAndPerInstallation(t *testing.T) {
	budget := NewBudget(3, 32)
	first := newLedger(RoleExtension, Caps{Requests: 2, Callbacks: 8}, budget)
	applied(t, first, request(1, configCall()), true, 0)
	applied(t, first, request(2, configCall()), true, 0)
	applied(t, first, request(3, configCall()), true, ReasonCapacity)
	second := newLedger(RoleExtension, ContractCaps(), budget)
	applied(t, second, request(1, configCall()), true, 0)
	applied(t, second, request(2, configCall()), true, ReasonCapacity)
	if budget.IsIdle() {
		t.Fatal("budget idle with entries outstanding")
	}
	first.release()
	second.release()
	if !budget.IsIdle() {
		t.Fatal("ended channels kept installation slots")
	}
}

func syncRequest(id uint64, call extobjects.SyncCall) ChannelFrame {
	return ChannelFrame{Sync: &extobjects.SyncFrame{Kind: extobjects.SyncRequestKind, Version: 1,
		Generation: testGeneration, RequestID: extobjects.Counter(id).String(), Call: call}}
}

func syncResult(id uint64, method extobjects.SyncMethod, outcome extobjects.SyncOutcome) ChannelFrame {
	return ChannelFrame{Sync: &extobjects.SyncFrame{Kind: extobjects.SyncResultKind, Version: 1,
		Generation: testGeneration, RequestID: extobjects.Counter(id).String(), Method: method, Outcome: outcome}}
}

func notice(subscription, sequence uint64, terminal bool) ChannelFrame {
	return ChannelFrame{Sync: &extobjects.SyncFrame{Kind: extobjects.SyncNoticeKind, Version: 1,
		Generation: testGeneration, SubscriptionID: extobjects.Counter(subscription).String(),
		Sequence: extobjects.Counter(sequence).String(), Terminal: terminal,
		NoticeError: extobjects.SyncError{Code: extobjects.SyncDenied}}}
}

func channelApplied(t *testing.T, l *ledger, f ChannelFrame, sending bool, want Reason) {
	t.Helper()
	reason, ok := l.applyChannel(f, sending)
	if want == 0 && !ok || want != 0 && (ok || reason != want) {
		t.Fatalf("apply sending=%t = %d %t, want %d", sending, reason, ok, want)
	}
}

func TestSyncInterestsAdmitMonotonicNoticesAndCancelFencesThem(t *testing.T) {
	budget := ContractBudget()
	l := newLedger(RoleExtension, ContractCaps(), budget)
	subscribe := extobjects.SyncCall{Method: extobjects.SyncSubscribe, Binding: otherGeneration}
	channelApplied(t, l, syncRequest(1, subscribe), true, 0)
	channelApplied(t, l, notice(1, 1, false), false, ReasonBusy)
	channelApplied(t, l, syncResult(1, extobjects.SyncSubscribe, extobjects.SyncOutcome{Kind: extobjects.OutcomeSubscribed, ID: "2"}), false, ReasonMismatch)
	channelApplied(t, l, syncResult(1, extobjects.SyncSubscribe, extobjects.SyncOutcome{Kind: extobjects.OutcomeSubscribed, ID: "1"}), false, 0)
	channelApplied(t, l, notice(1, 2, false), false, 0)
	channelApplied(t, l, notice(1, 2, false), false, ReasonOrder)
	channelApplied(t, l, notice(1, 5, false), false, 0)
	channelApplied(t, l, notice(1, 6, false), true, ReasonDirection)
	channelApplied(t, l, notice(9, 6, false), false, ReasonUnknown)
	cancel := extobjects.SyncCall{Method: extobjects.SyncCancel, Binding: otherGeneration, SubscriptionID: "1"}
	channelApplied(t, l, syncRequest(2, cancel), true, 0)
	channelApplied(t, l, syncResult(2, extobjects.SyncCancel, extobjects.SyncOutcome{Kind: extobjects.OutcomeCancelled, ID: "1"}), false, 0)
	channelApplied(t, l, notice(1, 7, false), false, ReasonUnknown)
	for id := uint64(3); id <= 5; id++ {
		channelApplied(t, l, syncRequest(id, subscribe), true, 0)
	}
	channelApplied(t, l, syncRequest(6, subscribe), true, ReasonCapacity)
	l.release()
	if !budget.IsIdle() || budget.subscriptions.used.Load() != 0 {
		t.Fatal("ended channel kept installation sync slots")
	}
}
