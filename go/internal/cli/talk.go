package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"io"
	"math"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/delivery"
	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type talkPlan struct {
	root          home.Root
	target        string
	message       string
	room          *string
	sender        *string
	detach        bool
	warnOverlap   bool
	passthrough   bool
	delay         time.Duration
	timeout       time.Duration
	poll          time.Duration
	pasteDelay    time.Duration
	preambleEvery uint64
	preamble      string
	retention     uint64
	digestKind    core.DigestKind
	urgent        bool
	// piRequest is the receipt window reserved for an enrolled Pi
	// recipient before the claim (native talk_command.rs receipt_window).
	piRequest *channel.PiRequest
	// expectedBinding and deadline are native talk_command.rs Input for a
	// switch handoff: the recipient's attachment it was written for and the
	// launcher's time budget, both rechecked before anything is sent.
	expectedBinding *core.Binding
	deadline        time.Time
	now             func() time.Time
	// captured is native Prepared.captured: the recipient's driver records
	// its turn's final as the reply, decided once before the request is
	// stored (preparation.rs:213-217).
	captured bool
}

func prepareTalk(root home.Root, inv invocation) (talkPlan, *output.Failure) {
	plan := talkPlan{
		root:   root,
		target: inv.operands[0], message: inv.operands[1], detach: inv.has("detach"), urgent: inv.has("urgent"),
		digestKind: core.DigestKind(inv.options["kind"]), passthrough: inv.has("passthrough"),
		warnOverlap: !inv.json && !inv.has("force"),
	}
	if sender, present := inv.options["identity"]; present {
		plan.sender = &sender
	}
	if room, present := inv.options["room"]; present {
		plan.room = &room
	}
	if inv.has("timeout") {
		value, failure := durationSeconds(inv.options["timeout"])
		if failure != nil {
			return plan, failure
		}
		if !core.ValidObserverTimeoutSeconds(value) {
			return plan, talkUsage("Talk timeout must be finite, positive, and no greater than 24 hours.")
		}
		plan.timeout = timerSeconds(value)
	}
	if inv.has("delay") {
		value, failure := durationSeconds(inv.options["delay"])
		if failure != nil {
			return plan, failure
		}
		if !core.ValidTimerDelayMs(value * 1000) {
			return plan, talkUsage("Talk delay exceeds the supported timer limit.")
		}
		plan.delay = timerSeconds(value)
	}

	settings, err := loadSettings(root)
	if err != nil {
		return plan, talkConfigFailure()
	}
	if !inv.has("timeout") {
		plan.timeout = timerSeconds(settings["timeout"].value.(float64))
	}
	if !inv.has("no-preamble") && settings["preambleMode"].value != "disabled" {
		plan.preambleEvery = settings["preambleEvery"].value.(uint64)
	}
	plan.retention = settings["exchange.retentionDays"].value.(uint64)
	plan.pasteDelay = timerSeconds(settings["pasteEnterDelayMs"].value.(float64) / 1000)
	// No observation interval needs to exceed the request's own deadline.
	plan.poll = timerSeconds(min(settings["pollInterval"].value.(float64), plan.timeout.Seconds()))

	if !utf8.ValidString(plan.message) {
		return plan, &output.Failure{Code: "REQUEST_INPUT_INVALID", Message: "Original request is invalid.", Status: 1}
	}
	if len(plan.message) > core.MaxExchangeTextBytes {
		return plan, &output.Failure{Code: "REQUEST_INPUT_TOO_LARGE", Message: "Original request exceeds the UTF-8 byte limit.", Status: 1}
	}

	return plan, nil
}

func durationSeconds(raw string) (float64, *output.Failure) {
	text := strings.ToLower(raw)
	scale := 1.0
	switch {
	case strings.HasSuffix(text, "ms"):
		text, scale = strings.TrimSuffix(text, "ms"), 0.001
	case strings.HasSuffix(text, "m"):
		text, scale = strings.TrimSuffix(text, "m"), 60
	default:
		text = strings.TrimSuffix(text, "s")
	}
	integer, fraction, hasFraction := strings.Cut(text, ".")
	if decimalText(integer) && (!hasFraction || decimalText(fraction)) {
		if value, err := strconv.ParseFloat(text, 64); err == nil {
			return value * scale, nil
		}
	}
	return 0, talkUsage(fmt.Sprintf("Invalid time format: %s. Use number (seconds) or number with ms/s/m suffix.", raw))
}

func timerSeconds(seconds float64) time.Duration {
	return time.Duration(math.Ceil(seconds*1000)) * time.Millisecond
}

func talkUsage(message string) *output.Failure {
	return &output.Failure{Code: "USAGE_ERROR", Message: message, Status: 1}
}

func talkConfigFailure() *output.Failure {
	return &output.Failure{Code: "CONFIG_ERROR", Message: "Could not read talk settings.", Status: 1}
}

type talkReport struct {
	Status              string                 `json:"status"`
	RequestID           core.RequestID         `json:"requestId"`
	Target              string                 `json:"target"`
	Mode                string                 `json:"mode,omitempty"`
	Identity            *output.TargetIdentity `json:"identity"`
	Pane                string                 `json:"pane,omitempty"`
	RecipientIdentityID core.IdentityID        `json:"recipientIdentityId,omitempty"`
	boundOffline        bool
	unbound             bool    // native Correlation.unbound: no recorded endpoint
	Offline             bool    `json:"offline,omitempty"`
	DeliveryState       string  `json:"deliveryState,omitempty"`
	Notification        string  `json:"notification,omitempty"`
	Digest              bool    `json:"digest,omitempty"`
	DigestUntilMs       *uint64 `json:"digestUntilMs,omitempty"`
	RemainingMs         *uint64 `json:"remainingMs,omitempty"`
	WaitingFor          string  `json:"waitingFor,omitempty"`
	Suggestion          string  `json:"suggestion,omitempty"`
	Response            *string `json:"response,omitempty"`
	BodyBytes           *uint64 `json:"bodyBytes,omitempty"`
	SubmittedAtMs       *uint64 `json:"submittedAtMs,omitempty"`
}

func (r talkReport) JSON() any { return r }

// MarshalJSON is native talk_command/presentation.rs json_document: the keys in
// the order it inserts them (serde_json preserves insertion order, and a key it
// sets again keeps its first position).
func (r talkReport) MarshalJSON() ([]byte, error) {
	var document orderedJSON
	document.set("requestId", r.RequestID)
	document.set("target", r.Target)
	if r.Pane != "" {
		document.set("pane", r.Pane)
	}
	if r.Identity != nil {
		document.set("identity", r.Identity)
		if r.RecipientIdentityID != "" {
			document.set("recipientIdentityId", r.RecipientIdentityID)
		}
	}
	if r.Response != nil {
		document.set("status", r.Status)
		document.set("response", *r.Response)
		document.setPresent("bodyBytes", r.BodyBytes)
		document.setPresent("submittedAtMs", r.SubmittedAtMs)
	} else {
		document.set("status", r.Status)
		if r.Offline {
			document.set("offline", true)
			document.setText("notification", r.Notification)
			document.setText("waitingFor", r.WaitingFor)
			document.setText("suggestion", r.Suggestion)
		}
		if r.Digest {
			document.set("digest", true)
			document.setPresent("digestUntilMs", r.DigestUntilMs)
			document.setPresent("remainingMs", r.RemainingMs)
			document.setText("notification", r.Notification)
			document.setText("waitingFor", r.WaitingFor)
		}
		// held_for_person and any other notice keep the first position native
		// gives them after status.
		document.setText("notification", r.Notification)
		document.setText("waitingFor", r.WaitingFor)
		document.setText("suggestion", r.Suggestion)
	}
	if r.Mode != "" {
		document.set("mode", r.Mode)
	}
	if r.DeliveryState != "" {
		document.set("deliveryState", r.DeliveryState)
	}
	return document.MarshalJSON()
}

// orderedJSON is a JSON object that keeps insertion order; setting a present
// key replaces its value in place, as serde_json's preserve_order map does.
type orderedJSON struct {
	keys   []string
	values map[string]any
}

func (o *orderedJSON) set(key string, value any) {
	if o.values == nil {
		o.values = map[string]any{}
	}
	if _, present := o.values[key]; !present {
		o.keys = append(o.keys, key)
	}
	o.values[key] = value
}

func (o *orderedJSON) setText(key, value string) {
	if value != "" {
		o.set(key, value)
	}
}

func (o *orderedJSON) setPresent(key string, value *uint64) {
	if value != nil {
		o.set(key, *value)
	}
}

func (o orderedJSON) MarshalJSON() ([]byte, error) {
	var buffer bytes.Buffer
	buffer.WriteByte('{')
	for i, key := range o.keys {
		if i > 0 {
			buffer.WriteByte(',')
		}
		name, err := json.Marshal(key)
		if err != nil {
			return nil, err
		}
		value, err := json.Marshal(o.values[key])
		if err != nil {
			return nil, err
		}
		buffer.Write(name)
		buffer.WriteByte(':')
		buffer.Write(value)
	}
	buffer.WriteByte('}')
	return buffer.Bytes(), nil
}
func (r talkReport) HumanStream() output.Stream { return output.Stdout }
func (r talkReport) ExitStatus() int            { return 0 }

func (r talkReport) Human(w io.Writer) error {
	target := r.Target
	term := outputTerminal(w)
	if r.DigestUntilMs != nil {
		seconds := *r.RemainingMs / 1000
		if *r.RemainingMs%1000 != 0 {
			seconds++
		}
		if _, err := fmt.Fprintf(w, "Queued %s: %s is in digest mode for %d seconds (until UTC epoch %d ms); delivery is in its next checklist.\n",
			r.RequestID, clistyle.Escape(target), seconds, *r.DigestUntilMs); err != nil {
			return err
		}
		return clistyle.WriteHint(w, term, fmt.Sprintf("retrieve it later with "+flavor.Binary+" result %s", r.RequestID))
	}
	var message string
	switch {
	case r.Pane != "" && r.Response != nil:
		message = fmt.Sprintf("Completed request %s for %s (%s)", r.RequestID, target, r.Pane)
	case r.Mode == "passthrough":
		message = fmt.Sprintf("Typed %s into %s's pane as written", r.RequestID, target)
	case r.Pane != "":
		message = fmt.Sprintf("Sent request %s to %s (%s)", r.RequestID, target, r.Pane)
	case r.Response != nil:
		message = fmt.Sprintf("Completed queued request %s for %s", r.RequestID, target)
	default:
		message = fmt.Sprintf("Queued request %s for %s without a live endpoint", r.RequestID, target)
	}
	if r.DeliveryState == "uncertain" && r.Response == nil {
		message := fmt.Sprintf("Handed request %s to %s (%s); delivery is unconfirmed", r.RequestID, target, r.Pane)
		if err := clistyle.WriteWarning(w, term, message, "the channel gives no receipt; do not resend"); err != nil {
			return err
		}
	} else if r.boundOffline {
		if _, err := fmt.Fprintf(w, "%s is offline; the request was not delivered live and is kept in Inbox (%s).\n", clistyle.Escape(target), r.RequestID); err != nil {
			return err
		}
	} else if err := clistyle.WriteSuccess(w, term, message); err != nil {
		return err
	}
	if r.Response != nil {
		if r.DeliveryState == "uncertain" {
			if err := clistyle.WriteHint(w, term, "delivery was unconfirmed at send time; this reply confirms it"); err != nil {
				return err
			}
		}
		if _, err := fmt.Fprintln(w, *r.Response); err != nil {
			return err
		}
	} else if r.Offline && r.Suggestion != "" {
		if err := clistyle.WriteHint(w, term, r.Suggestion); err != nil {
			return err
		}
	}
	return clistyle.WriteHint(w, term, fmt.Sprintf("retrieve it later with "+flavor.Binary+" result %s", r.RequestID))
}

func (r talkReport) heldByDigest(until uint64, recipient core.IdentityID, now uint64) talkReport {
	remaining := until - min(until, now)
	r.Pane = ""
	r.Status, r.RecipientIdentityID = "queued", recipient
	r.Offline, r.boundOffline = false, false
	r.Digest, r.DigestUntilMs, r.RemainingMs = true, &until, &remaining
	r.Notification, r.WaitingFor = "held", "digest_checklist"
	return r
}

// inboxHints is native talk_command/presentation.rs inbox_hints.
func (r talkReport) inboxHints() []string {
	hints := []string{"no live notification was attempted; waiting for the recipient's inbox pull"}
	if r.Identity != nil && r.RecipientIdentityID != "" {
		hints = append(hints,
			fmt.Sprintf("recipient pull: "+flavor.Binary+" inbox --identity '%s' --json", r.RecipientIdentityID),
			fmt.Sprintf("recipient inspection: "+flavor.Binary+" x show %s --incoming --identity '%s' --json", r.RequestID, r.RecipientIdentityID))
	}
	return hints
}

// inbox is native Correlation.inbox: the request waits in the recipient's
// inbox (offline, unbound or held by Digest), so no pane is named.
func (r talkReport) inbox() bool { return r.Pane == "" }

// inspection is native talk_command.rs Correlation::inspection (:126-150).
func (r talkReport) inspection() string {
	switch {
	case r.unbound:
		suggestion := fmt.Sprintf("Inspect with '"+flavor.Binary+" result %s --json'. The request stays queued for a later reply; do not resend solely because the observer ended.", r.RequestID)
		for _, hint := range r.inboxHints()[1:] {
			suggestion += " " + hint + "."
		}
		return suggestion
	case r.inbox():
		return fmt.Sprintf("Inspect with '"+flavor.Binary+" result %s'. Do not resend solely because the observer ended.", r.RequestID)
	}
	return fmt.Sprintf("Inspect with '"+flavor.Binary+" result %s' and '"+flavor.Binary+" check %s' before deciding whether to retry.",
		r.RequestID, r.Target)
}

// recipientRecovery is native Correlation::recipient_recovery (:157-170).
func (r talkReport) recipientRecovery() string {
	if r.unbound {
		return strings.Join(r.inboxHints(), "; ")
	}
	recipient := r.Target
	if r.Identity != nil {
		recipient = r.Identity.Name
	}
	word := core.CommandWord(recipient)
	return "The recipient must pull with " + flavor.Binary + " inbox --identity " + word + " --json. In the recipient's pane, start a new turn or session, or run " +
		flavor.Binary + " resume " + word + " there to repair live delivery."
}

// failure is native Correlation::error (:118-125): the request and target
// envelope with no suggestion; each constructor adds its own.
func (r talkReport) failure(code, message string, status int) *output.Failure {
	failure := r.correlated(&output.Failure{Code: code, Message: message, Status: status})
	failure.Target = &output.TargetFailure{Target: r.Target, Pane: r.Pane, Identity: r.Identity}
	return failure
}

// correlated is native Correlation::correlated: the request ID, and the
// delivery state only when the channel write was uncertain.
func (r talkReport) correlated(failure *output.Failure) *output.Failure {
	failure.Request = &output.RequestFailure{RequestID: string(r.RequestID)}
	if r.DeliveryState == "uncertain" {
		failure.Request.DeliveryState = "uncertain"
	}
	return failure
}

// requestFailure keeps a typed request refusal's own code and gives every
// other error native state_error's shape.
func (r talkReport) requestFailure(root home.Root, err error, possibleDelivery bool) *output.Failure {
	var typed *core.RequestFailure
	if errors.As(err, &typed) && typed != nil && typed.Code != "REQUEST_WITHDRAWN" {
		return talkFailure(err)
	}
	return r.stateFailure(root, err, possibleDelivery)
}

// stateFailure is native Correlation::state_error (:191-238): a withdrawn
// request, an unwritable data directory, or request state that failed
// before or after transport.
func (r talkReport) stateFailure(root home.Root, err error, possibleDelivery bool) *output.Failure {
	var typed *core.RequestFailure
	if errors.As(err, &typed) && typed != nil && typed.Code == "REQUEST_WITHDRAWN" {
		failure := r.failure("REQUEST_WITHDRAWN", "Request was withdrawn by its originator.", 5)
		failure.Request.DeliveryState = "withdrawn"
		return failure
	}
	message := "Request state failed before transport; no message was sent."
	effect := "No message was sent; inspect the retained request before retrying."
	if possibleDelivery {
		message = "Request state failed after transport; delivery may have occurred."
		effect = "Pane input may have happened; inspect the retained request before retrying."
	}
	if r.DeliveryState == "uncertain" {
		effect = "The channel write may have been delivered; do not resend. Inspect the retained request."
	}
	failure := r.failure("REQUEST_STATE_ERROR", message, 1)
	if err != nil && (typed == nil || storage.IsNotWritable(err)) {
		// A repository error is correlated(Failure::storage_access(...)):
		// the request without the target envelope.
		failure = r.correlated(storageAccessFailure(root, err, effect,
			&output.Failure{Code: "REQUEST_STATE_ERROR", Message: message, Status: 1}))
	}
	failure.Suggestion = r.inspection()
	return failure
}

// interrupted is native Correlation::interrupted (:240-247).
func (r talkReport) interrupted() *output.Failure {
	failure := r.failure("INTERRUPTED", "Interrupted while waiting for a durable reply.", 1)
	failure.Suggestion = r.inspection()
	return failure
}

func (app application) talk(ctx context.Context, plan talkPlan) output.Report {
	var recipient *core.Identity
	var binding *core.Binding
	var directPane bool
	var room *core.MeetingRoom
	// Native names::is_pane_target reads every approved host's target syntax.
	approvals := host.ReadExternalApprovals(plan.root)
	targets := approvals.Targets()
	err := app.store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		if plan.room != nil {
			room, err = resolveRoom(tx.Rooms(), *plan.room, false)
			if err != nil {
				return roomFailure(err)
			}
		}
		records := tx.Identities()
		directPane, err = targets.AddressesPane(records, plan.target)
		if err != nil {
			return err
		}
		if !directPane {
			recipient, err = targets.FindIdentityByName(records, plan.target)
			if errors.Is(err, core.ErrNameEmptyOrControl) || errors.Is(err, core.ErrNamePaneTarget) || errors.Is(err, core.ErrNameTooLong) {
				return nil
			}
			if err != nil || recipient == nil {
				return err
			}
			binding, err = tx.Bindings().FindByIdentity(recipient.ID)
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		var failure *output.Failure
		if errors.As(err, &failure) {
			return failure
		}
		return talkFailure(err)
	}
	// A name miss ends before any caller discovery or host observation.
	if !directPane && recipient == nil {
		return identityMissing(plan.target)
	}
	// Native preparation.rs :20-24: the implicit caller's host is selected,
	// and its runtime refusal answered, before any recipient work. The
	// caller itself is observed only after the recipient (:144-157).
	anonymous, failure := app.talkSenderHost(ctx, plan.sender)
	if failure != nil {
		return failure
	}

	var pane directTalkPane
	if name := approvals.TargetHost(core.TargetText(plan.target)); directPane && name != "" {
		// Native talk preparation resolves the target like channel (target.rs
		// resolve); an active binding takes the Inbox route.
		presence, failure := resolveExternalTarget(ctx, plan.root, app.store, approvals, name, plan.target)
		if failure != nil {
			return failure
		}
		if presence.active.binding == nil {
			// No active binding: native target.rs refresh re-snapshots the
			// pane for the Pane route.
			pane, failure = refreshExternalTargetPane(ctx, plan.root, presence)
			if failure != nil {
				return failure
			}
		}
		recipient, binding = presence.active.identity, presence.active.binding
	} else if directPane {
		pane, failure = app.resolveDirectTalkPane(ctx, plan.root, plan.target, room == nil && !plan.passthrough)
		if failure != nil {
			return failure
		}
		recipient, binding = pane.recipient, pane.binding
	}

	// Native preparation.rs :53-71: the recipient's availability is decided
	// once, before the delay and before anything is stored. Nothing about
	// the recipient is read again after the delay until delivery.
	var availability talkAvailability
	if !directPane && !plan.passthrough && binding != nil {
		binding, availability, err = app.talkRecipientAvailability(ctx, plan.root, *recipient, binding)
		if err != nil {
			return bindingFailure("DELIVERY_PREPARATION_FAILED", "Could not read recipient state.", 1)
		}
		if availability.notAgent != nil {
			return talkNotAgent(recipient.Name, *availability.notAgent)
		}
		if !availability.offline {
			var failure *output.Failure
			if binding, failure = app.resolveTalkRecipient(ctx, plan.target, *recipient, binding, availability); failure != nil {
				return failure
			}
		}
	}
	// Native's order from here (preparation.rs :99-190): the handoff
	// recheck against what resolution observed, then the caller, then room
	// membership. A recipient that was refused above is reported before
	// any of them.
	if plan.expectedBinding != nil {
		observed := binding
		if availability.offline {
			// Native resolves nothing for an offline recipient, so its
			// recheck has no observed binding to match.
			observed = nil
		}
		if failure := app.recheckHandoff(ctx, plan, recipient, observed); failure != nil {
			return failure
		}
	}
	originator, senderName, failure := app.talkObservedOriginator(ctx, plan.sender, directPane, anonymous)
	if failure != nil {
		return failure
	}

	var roomID *core.RoomID
	if room != nil {
		if recipient == nil || !slices.Contains(room.MemberIDs, recipient.ID) {
			failure := bindingFailure("ROOM_RECIPIENT_NOT_MEMBER",
				"The direct target must be an identified member of the selected room. No message was sent.", 1)
			failure.Request = &output.RequestFailure{RequestID: "req_" + talkUUID()}
			failure.Target = &output.TargetFailure{Target: plan.target, Pane: pane.snapshot.Pane.PaneID}
			if recipient != nil {
				failure.Target.Identity = &output.TargetIdentity{Name: string(recipient.Name), CanonicalName: recipient.CanonicalName}
			}
			return failure
		}
		roomID = &room.ID
	}

	if !waitForTalkTimer(ctx, plan.delay) {
		// Native talk_command/preparation.rs :202-208.
		return &output.Failure{Code: "INTERRUPTED", Message: "Interrupted before sending; no message was sent.", Status: 1,
			Suggestion: "It is safe to run the command again when ready."}
	}
	kind := plan.digestKind
	if kind == "" {
		kind = core.DigestKindFyi
	}
	req := core.PrepareRequest{
		RequestID: core.RequestID("req_" + talkUUID()), AttemptID: core.AttemptID(talkUUID()),
		Kind: core.RequestKindRequest, Origin: core.RequestOriginPerson, Originator: originator, RoomID: roomID,
		Message: plan.message, Wait: !plan.detach, RetentionDays: plan.retention,
		ExpiresAtMs: uint64(time.Now().Add(plan.timeout + plan.pasteDelay + time.Second).UnixMilli()),
		DeliveryPolicy: &core.RequestDeliveryPolicy{
			Urgent: plan.urgent, Kind: kind, Automatic: true, Mode: core.RequestDeliveryRequest,
		},
	}
	if plan.passthrough {
		return app.talkPassthrough(ctx, plan, recipient, binding, pane, req)
	}
	if recipient == nil {
		endpoint := core.RequestEndpoint{Server: pane.snapshot.Server, PaneID: pane.snapshot.Pane.PaneID, PanePID: pane.snapshot.Process.PID}
		req.Route = core.RequestRoute{Kind: core.RequestRoutePane, Pane: &endpoint}
		return app.deliverTalk(ctx, plan, delivery.PasteTarget{
			Pane:    pane.snapshot.Pane,
			Unbound: &delivery.UnboundPasteFence{Server: pane.snapshot.Server, Process: pane.snapshot.Process},
		}, req, senderName)
	}
	req.Route, req.Recipient = core.RequestRoute{Kind: core.RequestRouteInbox, Recipient: &recipient.ID}, &recipient.ID
	offline := availability.offline
	if offline {
		req.Wait = false
	}
	if binding != nil && !offline {
		// Native preparation.rs:213-216 reads reply_capture before the
		// preamble and before the request is stored.
		captured, failure := app.talkReplyCapture(ctx, plan, *recipient, *binding, req.RequestID)
		if failure != nil {
			return failure
		}
		plan.captured = captured
	}
	if binding != nil && !offline && plan.preambleEvery > 0 {
		var profile *core.TextProfile
		err := app.store.Read(ctx, func(tx ports.StoreTx) error {
			var err error
			profile, err = tx.Profiles().Get(core.ProfilePreamble, recipient.ID)
			return err
		})
		if err != nil {
			return bindingFailure("PREAMBLE_ERROR", "Could not read recipient preamble.", 1)
		}
		if profile != nil && profile.Content != "" {
			plan.preamble = profile.Content
			req.PreambleEvery = plan.preambleEvery
		}
	}
	app.flushTalkRecipient(ctx, plan, *recipient, talkFlushBinding(binding, offline))
	var prepared core.PreparedRequest
	if notices, ok := app.requests.(ports.RequestNoticeService); ok && originator.IdentityID != nil {
		prepared, err = notices.EnqueueWithNotifications(ctx, req, talkNoticePolicy(ctx, plan.timeout, req.Wait))
	} else {
		prepared, err = app.requests.Enqueue(ctx, req)
	}
	if err != nil {
		return talkFailure(err)
	}
	app.warnTalkOverlap(plan, prepared)
	report := talkReport{
		RequestID: prepared.RequestID, Target: plan.target, RecipientIdentityID: recipient.ID,
		Identity: &output.TargetIdentity{Name: string(recipient.Name), CanonicalName: recipient.CanonicalName},
	}
	if prepared.DigestUntilMs != nil {
		return report.heldByDigest(*prepared.DigestUntilMs, recipient.ID, uint64(wallClock{}.NowMs()))
	}
	if binding != nil && !offline {
		report.RecipientIdentityID = ""
		report.Pane = binding.PaneID
		target := delivery.PasteTarget{
			Pane:    ports.PaneRef{Server: binding.Server.Socket, PaneID: binding.PaneID},
			Binding: binding, Identity: *recipient,
		}
		return app.deliverQueuedTalk(ctx, plan, target, prepared, report, req.Wait, senderName)
	}
	if plan.detach || offline {
		report.Status, report.Offline, report.boundOffline = "queued", true, offline
		report.Notification, report.WaitingFor = "not_attempted", "recipient_inbox_pull"
		report.unbound = binding == nil
		// Native Correlation::recipient_recovery (talk_command.rs :157-170):
		// the inbox hints for an unbound recipient, and for a bound one
		// that is offline the pull and the resume that repairs delivery.
		report.Suggestion = report.recipientRecovery()
		if offline {
			result := app.deliverQueuedTalk(ctx, plan, delivery.PasteTarget{Identity: *recipient}, prepared, report, false, senderName)
			if queued, ok := result.(talkReport); ok && queued.boundOffline && queued.Response == nil &&
				!plan.detach && originator.IdentityID != nil {
				app.scheduleRequestObserver(ctx, plan.root, report.RequestID)
			}
			return result
		}
		return report
	}
	report.unbound = true
	return app.waitForTalk(ctx, plan, prepared, report)
}

// flushTalkRecipient is native preparation.rs:236-259: after the gates and
// the reply-capture and preamble reads, and before its own request is
// stored, talk gives an identified recipient's backlog one idle flush,
// whether the recipient is live, offline or unbound and also for a
// passthrough talk. That opportunity belongs to the recipient's existing
// checklist: its failure is a warning and never refuses the sender's new
// request. A raw pane with no identity has nothing to flush.
func (app application) flushTalkRecipient(ctx context.Context, plan talkPlan, recipient core.Identity, binding *core.Binding) {
	var pane ports.PaneRef
	if binding != nil {
		pane = ports.PaneRef{Server: binding.Server.Socket, PaneID: binding.PaneID}
	}
	if err := app.flushIdleDigest(ctx, plan.root, recipient, binding, pane, plan.pasteDelay); err != nil && app.requestDiagnostics != nil {
		_ = warn(app.requestDiagnostics, fmt.Sprintf("Could not flush Digest checklist for %s: %s.", recipient.ID, err))
	}
}

// talkFlushBinding is the delivery target the idle flush may use. A recipient
// talk already judged offline has none: native digest.rs:972-987 proves
// availability before it claims, so the flush still does its identity-level
// reads (and reports their errors) but must not claim a checklist against a
// binding that is known to be lost.
func talkFlushBinding(binding *core.Binding, offline bool) *core.Binding {
	if offline {
		return nil
	}
	return binding
}

// warnTalkOverlap matches the native human warning after preparation and before delivery.
func (app application) warnTalkOverlap(plan talkPlan, prepared core.PreparedRequest) {
	if plan.warnOverlap && !plan.detach && prepared.PreviousRequestID != nil && app.requestDiagnostics != nil {
		_ = warn(app.requestDiagnostics, fmt.Sprintf("Another recent request exists for '%s' (id: %s). Input processing is not serialized; durable results remain associated by request ID",
			plan.target, *prepared.PreviousRequestID))
	}
}

// talkOriginator is both halves in one step, for callers with no recipient
// work between them.
func (app application) talkOriginator(ctx context.Context, explicit *string, directPane bool) (core.Originator, string, *output.Failure) {
	anonymous, failure := app.talkSenderHost(ctx, explicit)
	if failure != nil {
		return core.Originator{Kind: core.OriginatorUnknown}, "", failure
	}
	return app.talkObservedOriginator(ctx, explicit, directPane, anonymous)
}

func (app application) talkObservedOriginator(ctx context.Context, explicit *string, directPane, anonymous bool) (core.Originator, string, *output.Failure) {
	sender, originator, failure := app.talkSender(ctx, explicit, directPane, anonymous)
	switch {
	case failure != nil:
		return originator, "", failure
	case sender == nil:
		return originator, "unknown", nil
	}
	// Native talk_command/preparation.rs:145-157 frames the request with
	// the sender's display name.
	return originator, string(sender.Name), nil
}

// talkSenderHost is the first half of native identity_context for an
// implicit sender, which talk runs before any recipient work
// (preparation.rs :20-24, caller_context::host): a runtime refusal stops the
// talk; another host doubt sends anonymously.
func (app application) talkSenderHost(ctx context.Context, explicit *string) (anonymous bool, failure *output.Failure) {
	if explicit != nil {
		return false, nil
	}
	if failure := requireIndependentHost(ctx, ""); failure != nil {
		if failure.Refusal != nil {
			return false, failure
		}
		_ = clistyle.WriteWarning(os.Stderr, outputTerminal(os.Stderr),
			"Sender identity not established on a shared runtime host; using an anonymous sender.", "pass --identity <name>")
		return true, nil
	}
	return false, nil
}

// talkSender is the confirmed sender, or nil with an unknown originator when
// none is established (native identity_context::optional, preparation.rs
// :144-157, after the recipient). anonymous is talkSenderHost's answer.
func (app application) talkSender(ctx context.Context, explicit *string, directPane, anonymous bool) (*core.Identity, core.Originator, *output.Failure) {
	unknown := core.Originator{Kind: core.OriginatorUnknown}
	selected := identitySelection{explicit: explicit}
	if explicit == nil {
		if anonymous {
			return nil, unknown, nil
		}
		claim, probe, failure := app.caller.observe(ctx)
		if failure != nil {
			if failure.Code == "IDENTITY_REQUIRED" {
				return nil, unknown, nil
			}
			// A raw pane can be verified before the tmux server has binding
			// metadata. In that case the request has no inferred sender.
			if directPane && failure.Code == "PANE_NOT_FOUND" && app.caller.lookup != nil {
				value, _ := app.caller.lookup("TMUX")
				if _, _, _, valid := parseTmuxClaim(value); valid {
					return nil, unknown, nil
				}
			}
			return nil, unknown, failure
		}
		selected.claim, selected.probe = claim, probe
	}

	var sender *core.Identity
	kind := core.OriginatorVerified
	err := reconciled(app.store, selected).Read(ctx, func(tx ports.StoreTx) error {
		var err error
		if explicit == nil {
			sender, err = verifiedCaller(tx, selected.claim, selected.probe)
			return err
		}
		kind = core.OriginatorExplicit
		sender, err = core.ResolveIdentity(tx.Identities(), *explicit)
		if err == nil && sender == nil {
			return &core.RequestFailure{Code: "NAME_NOT_FOUND", Message: fmt.Sprintf("Identity '%s' was not found.", *explicit), Status: 3}
		}
		return err
	})
	if err != nil {
		return nil, unknown, talkFailure(err)
	}
	if sender == nil {
		return nil, unknown, nil
	}
	return sender, core.Originator{Kind: kind, IdentityID: &sender.ID}, nil
}

func (app application) waitForTalk(ctx context.Context, plan talkPlan, prepared core.PreparedRequest, report talkReport) (result output.Report) {
	defer app.releaseTalkWait(ctx, plan.root, prepared, report, &result)
	return app.observeTalk(ctx, plan, prepared, report, time.Now().Add(plan.timeout))
}

func (app application) releaseTalkWait(ctx context.Context, root home.Root, prepared core.PreparedRequest, report talkReport, result *output.Report) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	var err error
	if notices, ok := app.requests.(ports.RequestNoticeService); ok {
		finished, delivered := (*result).(talkReport)
		var hint *core.OriginatorHint
		hint, err = notices.FinishWaitWithHint(cleanup, prepared.AttemptID, delivered && finished.Response != nil)
		if err == nil {
			app.notifyClaimedHint(cleanup, root, hint, app.requestDiagnostics)
		}
	} else {
		err = app.requests.ReleaseWait(cleanup, prepared.AttemptID)
	}
	if err != nil {
		if _, failed := (*result).(*output.Failure); !failed {
			// Native finish_wait (talk_command.rs :639-641): state_error(error, true).
			*result = report.stateFailure(root, err, true)
		}
	}
}

func (app application) observeTalk(ctx context.Context, plan talkPlan, prepared core.PreparedRequest, report talkReport, deadline time.Time) output.Report {
	for {
		if failure := talkObserverState(ctx, plan, report, deadline); failure != nil {
			return failure
		}
		lookup, err := app.requests.Result(ctx, prepared.RequestID)
		if failure := talkObserverState(ctx, plan, report, deadline); failure != nil {
			return failure
		}
		if err != nil {
			return report.stateFailure(plan.root, err, true)
		}
		if lookup.Status == core.ResponseAvailable && lookup.Final != nil {
			report.Status, report.Response = "completed", &lookup.Final.Body
			report.BodyBytes, report.SubmittedAtMs = &lookup.Final.BodyBytes, &lookup.Final.SubmittedAtMs
			return report
		}
		waitForTalkTimer(ctx, min(plan.poll, time.Until(deadline)))
	}
}

// talkObserverState is native talk_command/observation.rs observe: the
// interrupt and the deadline, each with the inspection suggestion.
func talkObserverState(ctx context.Context, plan talkPlan, report talkReport, deadline time.Time) *output.Failure {
	if ctx.Err() != nil {
		return report.interrupted()
	}
	if !time.Now().Before(deadline) {
		message := fmt.Sprintf("Timed out waiting for %s after %gs", report.Target, plan.timeout.Seconds())
		if report.DeliveryState == "uncertain" {
			message += "; delivery was uncertain (the channel gave no receipt), so do not resend"
		}
		if report.unbound {
			message = fmt.Sprintf("%s has not responded within %gs; the request is still queued for inbox pull", report.Target, plan.timeout.Seconds())
		}
		failure := report.failure("TIMEOUT", message, 4)
		failure.Suggestion = report.inspection()
		failure.Request.Status = "timeout"
		return failure
	}
	return nil
}

func waitForTalkTimer(ctx context.Context, wait time.Duration) bool {
	if wait <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return ctx.Err() == nil
	}
}

func talkFailure(err error) *output.Failure {
	var typed *core.RequestFailure
	if errors.As(err, &typed) && typed != nil {
		return responseServiceFailure(err)
	}
	return &output.Failure{Code: "REQUEST_STATE_ERROR", Message: "Could not complete the request operation.", Status: 1}
}

func talkUUID() string {
	var data [16]byte
	rand.Read(data[:])
	data[6] = data[6]&0x0f | 0x40
	data[8] = data[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", data[:4], data[4:6], data[6:8], data[8:10], data[10:])
}

// recheckHandoff is native talk_command/preparation.rs:99-143: the stored
// attachment, the resolved recipient and its binding are still the ones the
// handoff was written for, and the launcher's time budget has not ended.
func (app application) recheckHandoff(ctx context.Context, plan talkPlan, recipient *core.Identity, observed *core.Binding) *output.Failure {
	expected := plan.expectedBinding
	var current *core.Binding
	if err := app.store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		current, err = tx.Bindings().FindByIdentity(expected.IdentityID)
		return err
	}); err != nil {
		return bindingFailure("IDENTITY_ERROR", "Could not recheck the handoff attachment.", 1)
	}
	matches := current != nil && current.ID == expected.ID && current.Server == expected.Server &&
		current.PaneID == expected.PaneID && current.PanePID == expected.PanePID &&
		reflect.DeepEqual(current.Session.Runtime, expected.Session.Runtime) &&
		reflect.DeepEqual(current.Session.ProviderSessionID, expected.Session.ProviderSessionID) &&
		reflect.DeepEqual(current.Session.LaunchOwner, expected.Session.LaunchOwner)
	recipientMatches := recipient != nil && recipient.ID == expected.IdentityID && observed != nil && observed.ID == expected.ID
	now := time.Now
	if plan.now != nil {
		now = plan.now
	}
	if !matches || !recipientMatches || (!plan.deadline.IsZero() && !now().Before(plan.deadline)) {
		return bindingFailure("IDENTITY_CONFLICT", "The handoff attachment changed or its time budget ended; nothing was sent.", 5)
	}
	return nil
}
