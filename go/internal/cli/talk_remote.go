package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/adapters/extcmd"
	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remotemsg"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Native tmt-cli talk_command/remote.rs: one request to an agent on a Remote
// peer, handed to Remote's message --json command. Core prepares and records
// the request and owns its receipts; Remote owns the wire. Nothing is retried:
// a request whose delivery is unknown stays uncertain.

// remoteSendBudget is how long Core waits for Remote before the request is
// recorded as uncertain.
const remoteSendBudget = 60 * time.Second

const (
	remoteRefMaxBytes  = 64
	remoteNameMaxBytes = 128
)

type remoteTalkPlan struct {
	root       home.Root
	remote     string
	target     string
	expectName *string
	message    string
	sender     *string
	retention  uint64
	program    string
	budget     time.Duration
}

// prepareRemoteTalk resolves everything before a request is prepared: a
// missing or incompatible Remote refuses here, so nothing is stored for a send
// that could not start.
func prepareRemoteTalk(root home.Root, inv invocation) (*remoteTalkPlan, *output.Failure) {
	plan := &remoteTalkPlan{
		root: root, remote: inv.options["remote"], target: inv.operands[0], message: inv.operands[1],
		budget: remoteSendBudget,
	}
	if name, present := inv.options["expect-name"]; present {
		plan.expectName = &name
	}
	if sender, present := inv.options["identity"]; present {
		plan.sender = &sender
	}
	settings, err := loadSettings(root)
	if err != nil {
		return nil, talkConfigFailure()
	}
	plan.retention = settings["exchange.retentionDays"].value.(uint64)
	program, err := extcmd.Resolve("remote", os.Getenv("PATH"))
	if err != nil {
		return nil, &output.Failure{Code: "REMOTE_UNAVAILABLE", Message: "Could not look for Remote.", Status: 1}
	}
	if program == "" {
		return nil, remoteUnavailable()
	}
	prefix, err := remoteInstallPrefix()
	if err != nil {
		return nil, &output.Failure{Code: "REMOTE_UNAVAILABLE", Message: "Could not find the TMT installation.", Status: 1}
	}
	protocols, err := install.MessageProtocols(prefix, "remote")
	if err != nil || !slices.Contains(protocols, remotemsg.Protocol) {
		return nil, remoteUnavailable()
	}
	plan.program = program
	return plan, validateRemoteTalk(plan)
}

// remoteInstallPrefix is native native_install::default_install_prefix.
func remoteInstallPrefix() (string, error) {
	dir, present := invoke.LookupEnv("HOME")
	if !present {
		account, err := user.Current()
		if err != nil || account.HomeDir == "" {
			return "", errors.New("cannot determine the native installation home directory")
		}
		dir = account.HomeDir
	}
	return filepath.Abs(filepath.Join(dir, ".local"))
}

func remoteUnavailable() *output.Failure {
	return &output.Failure{
		Code: "REMOTE_UNAVAILABLE", Status: 1,
		Message:    "Remote is not installed or does not support this message protocol; no message was sent.",
		Suggestion: "Install or upgrade Remote with TMT's extension install and upgrade commands, then run the command again.",
	}
}

func validateRemoteTalk(plan *remoteTalkPlan) *output.Failure {
	invalid := func(message string) *output.Failure {
		return &output.Failure{Code: "REMOTE_TARGET_INVALID", Message: message, Status: 1}
	}
	controls := func(s string) bool { return strings.ContainsFunc(s, unicode.IsControl) }
	if plan.remote == "" || len(plan.remote) > remoteRefMaxBytes || controls(plan.remote) {
		return invalid("The Remote peer name must be 1 to 64 bytes without controls.")
	}
	name := plan.target
	if plan.expectName != nil {
		name = *plan.expectName
	}
	if name == "" || len(name) > remoteNameMaxBytes || controls(name) {
		return invalid("The target name must be 1 to 128 bytes without controls.")
	}
	if !core.ValidExchangeText(plan.message) {
		return &output.Failure{Code: "REQUEST_INPUT_TOO_LARGE", Message: "Original request exceeds the UTF-8 byte limit.", Status: 1}
	}
	return nil
}

func remoteStorageFailure(root home.Root, err error) *output.Failure {
	const effect = "No message was sent; retrying the identical command is safe."
	if errors.Is(err, os.ErrPermission) {
		return identityStorageNotWritable(root, effect)
	}
	return &output.Failure{Code: "REQUEST_STATE_ERROR", Message: "Could not open request storage; no message was sent.", Status: 1}
}

type remoteTalkReport struct {
	Status    string         `json:"status"`
	RequestID core.RequestID `json:"requestId"`
	Remote    string         `json:"remote"`
	Target    remoteTarget   `json:"target"`
}

type remoteTarget struct {
	Name string  `json:"name"`
	ID   *string `json:"id,omitempty"`
}

func (r remoteTalkReport) JSON() any                  { return r }
func (r remoteTalkReport) HumanStream() output.Stream { return output.Stdout }
func (r remoteTalkReport) ExitStatus() int            { return 0 }

func (r remoteTalkReport) Human(w io.Writer) error {
	text := fmt.Sprintf("Sent request %s to %s on %s; it is in the peer's inbox", r.RequestID, r.Target.Name, r.Remote)
	if r.Status == "queued" {
		text = fmt.Sprintf("Queued request %s for %s on %s; it waits for the peer owner's approval", r.RequestID, r.Target.Name, r.Remote)
	}
	return clistyle.WriteSuccess(w, outputTerminal(w), text)
}

func (app application) talkRemote(ctx context.Context, plan remoteTalkPlan) output.Report {
	sender, originator, failure := app.talkSender(ctx, plan.sender, false)
	if failure != nil {
		return failure
	}
	if sender == nil {
		return &output.Failure{
			Code: "REMOTE_SENDER_REQUIRED", Message: "A Remote message needs a confirmed sender; no message was sent.", Status: 1,
			Suggestion: "Run it from an agent pane, or pass --identity with an existing identity.",
		}
	}
	target := remoteTarget{Name: plan.target}
	if plan.expectName != nil {
		target = remoteTarget{Name: *plan.expectName, ID: &plan.target}
	}
	route := core.RequestRoute{Kind: core.RequestRouteRemote, Remote: &core.RemoteRequestRoute{
		Remote: plan.remote, TargetName: target.Name, SenderName: string(sender.Name),
	}}
	if target.ID != nil {
		id := core.IdentityID(*target.ID)
		route.Remote.TargetID = &id
	}
	stateError := func(id *core.RequestID) *output.Failure {
		failure := &output.Failure{Code: "REQUEST_STATE_ERROR", Message: "Could not record the request state.", Status: 1}
		if id != nil {
			failure.Request = &output.RequestFailure{RequestID: string(*id)}
		}
		return failure
	}
	expires, ok := core.CheckedDeadline(uint64(wallClock{}.NowMs()),
		max(uint64(plan.budget.Milliseconds())+1000, core.RequestMinExpiryMs))
	if !ok {
		return &output.Failure{Code: "CONFIG_ERROR", Message: "Request expiry is outside the supported range.", Status: 1}
	}
	prepared, err := app.requests.Prepare(ctx, core.PrepareRequest{
		RequestID: core.RequestID("req_" + talkUUID()), AttemptID: core.AttemptID(talkUUID()),
		Kind: core.RequestKindRequest, Origin: core.RequestOriginPerson, Originator: originator,
		Message: plan.message, Route: route, ExpiresAtMs: expires, RetentionDays: plan.retention,
	})
	if err != nil {
		return stateError(nil)
	}
	id := prepared.RequestID
	var createdAtMs uint64
	err = app.store.Read(ctx, func(tx ports.StoreTx) error {
		attempt, err := tx.Requests().FindByID(id)
		if err == nil && attempt == nil {
			err = errors.New("prepared remote request is missing")
		}
		if err == nil {
			createdAtMs = attempt.PreparedAtMs
		}
		return err
	})
	if err != nil {
		return stateError(&id)
	}
	if err := app.requests.BeginSend(ctx, prepared.AttemptID); err != nil {
		return stateError(&id)
	}
	outcome := remotemsg.Send(ctx, process.Runner{}, plan.program, plan.root, remotemsg.Message{
		Remote: plan.remote, RequestUUID: strings.TrimPrefix(string(id), "req_"), CreatedAtMs: createdAtMs,
		FromID: string(sender.ID), FromName: string(sender.Name), TargetID: target.ID, TargetName: target.Name,
		Text: plan.message, ReplyRequestID: string(id), ReplyReceipt: string(prepared.Receipt),
	}, plan.budget)
	settlement, failure := remoteSettlement(outcome)
	if err := app.requests.Settle(context.WithoutCancel(ctx), prepared.AttemptID, settlement); err != nil {
		return stateError(&id)
	}
	if failure != nil {
		failure.Request = &output.RequestFailure{RequestID: string(id)}
		if settlement == core.SettlementUncertain {
			failure.Request.DeliveryState = "uncertain"
		}
		return failure
	}
	status := "sent"
	if settlement == core.SettlementHeld {
		status = "queued"
	}
	return remoteTalkReport{Status: status, RequestID: id, Remote: plan.remote, Target: target}
}

// remoteSettlement maps how the exchange ended to the attempt settlement and
// the failure it reports. Only what Remote proves was not delivered is a
// definite failure; anything that may have been sent is uncertain.
func remoteSettlement(outcome remotemsg.Outcome) (core.Settlement, *output.Failure) {
	coded := func(code, message string, reason *string) *output.Failure {
		if reason != nil {
			message = fmt.Sprintf("%s (%s)", message, *reason)
		}
		return &output.Failure{Code: code, Message: message, Status: 1}
	}
	switch outcome.Kind {
	case remotemsg.Sent:
		return core.SettlementSent, nil
	case remotemsg.Held:
		return core.SettlementHeld, nil
	case remotemsg.Refused:
		return core.SettlementDefinitelyFailed, coded("REMOTE_REFUSED", "The peer refused the message; nothing was delivered.", outcome.Reason)
	case remotemsg.Unavailable:
		return core.SettlementDefinitelyFailed, coded("REMOTE_UNAVAILABLE", "The peer is unavailable; nothing was delivered.", outcome.Reason)
	case remotemsg.NotSent:
		return core.SettlementDefinitelyFailed, &output.Failure{
			Code: outcome.Code, Message: "Remote refused to send the message; nothing was delivered.", Status: 1,
		}
	case remotemsg.Unconfirmed:
		failure := coded("REMOTE_UNCONFIRMED", "The peer may have received the message.", outcome.Reason)
		failure.Suggestion = "Do not resend. Inspect the request with its result command; a reply arrives by the normal receipt."
		return core.SettlementUncertain, failure
	}
	return core.SettlementUncertain, &output.Failure{
		Code: "REMOTE_UNCONFIRMED", Message: outcome.Detail + "; the message may have been sent.", Status: 1,
		Suggestion: "Do not resend. Inspect the request with its result command.",
	}
}
