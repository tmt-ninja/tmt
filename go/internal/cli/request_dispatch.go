package cli

import (
	"context"
	"io"
	"os"
	"os/signal"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type wallClock struct{}

func (wallClock) NowMs() int64 { return time.Now().UnixMilli() }

func (app application) runRequest(ctx context.Context, source commandRoot, inv invocation, stderr io.Writer) output.Report {
	return app.runRequestWithOpen(ctx, source, inv, stderr, storage.Open, requestInterruptContext)
}

func requestInterruptContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return signal.NotifyContext(ctx, os.Interrupt)
}

func (app application) runRequestWithOpen(ctx context.Context, source commandRoot, inv invocation, stderr io.Writer,
	open func(context.Context, home.Root) (*storage.Storage, error),
	notifyInterrupt func(context.Context) (context.Context, context.CancelFunc),
) (report output.Report) {
	app.requestDiagnostics = stderr
	var root home.Root
	var selected identitySelection
	var body string
	var failure *output.Failure
	command := inv.path[0]
	flow := command == "x" && len(inv.path) == 2 && inv.path[1] == "flow"
	var talk talkPlan
	talkWait := ctx
	var sendDelay time.Duration
	var stopSendNow context.CancelFunc
	var listenStarted time.Time
	var listenWait context.Context
	switch command {
	case "talk":
		if root, failure = source.discover(); failure != nil {
			return failure
		}
		talk, failure = prepareTalk(root, inv)
		if failure != nil {
			return failure
		}
		if !talk.detach {
			var stop context.CancelFunc
			talkWait, stop = notifyInterrupt(ctx)
			defer stop()
		}

	case "send-now":
		selected, failure = app.caller.selectIdentity(ctx, inv)
		if failure != nil {
			return failure
		}
		if root, failure = source.discover(); failure != nil {
			return failure
		}
		settings, err := loadSettings(root)
		if err != nil {
			return talkConfigFailure()
		}
		sendDelay = timerSeconds(settings["pasteEnterDelayMs"].value.(float64) / 1000)
		// Unregister after the store's deferred cleanup if the handler was armed.
		defer func() {
			if stopSendNow != nil {
				stopSendNow()
			}
		}()

	case "inbox", "answer", "x":
		if flow {
			break
		}
		if command == "x" && len(inv.path) == 2 {
			switch inv.path[1] {
			case "listen":
				listenStarted = time.Now()
				var stop context.CancelFunc
				// Native latches the signal for the wait without cancelling startup or reads.
				listenWait, stop = notifyInterrupt(ctx)
				defer stop()
			}
		}
		selected, failure = app.caller.selectIdentity(ctx, inv)
		if failure != nil {
			return failure
		}
	case "reply":
		// Decode the wire shape before acquiring input or opening storage. The
		// service keeps lookup and verification in the acceptance transaction.
		if _, err := core.DecodeReceipt(core.Receipt(inv.options["receipt"]), core.RequestID(inv.operands[0])); err != nil {
			return responseServiceFailure(err)
		}
	}

	switch command {
	case "reply":
		body, failure = responseBody(app.stdin, inv, inv.options["message"])
	case "answer":
		body, failure = responseBody(app.stdin, inv, answerOperands(inv).text)
	}
	if failure != nil {
		return failure
	}
	// The discovery point of the identity, receipt and body checks above
	// (native exchange_command.rs, answer_command.rs:117-142 and
	// response_command.rs:187).
	if root, failure = source.discover(); failure != nil {
		return failure
	}

	if app.requests == nil {
		store, err := open(ctx, root)
		if err != nil {
			if flow {
				return exchangeFlowFailure(err)
			}
			if command == "x" && len(inv.path) == 2 && inv.path[1] == "ack" && storage.IsNotWritable(err) {
				return commandStorageNotWritable(root, "x ack", "No exchange attention was changed.", app.codexReplyProof(ctx, root))
			}
			return app.requestOpenFailure(ctx, root, command, err)
		}
		app.store = store
		app.requests = storage.NewRequestService(store, wallClock{})
		defer func() {
			if err := store.Close(); err != nil {
				if _, alreadyFailed := report.(*output.Failure); alreadyFailed {
					return
				}
				failure := &output.Failure{
					Code: "CLEANUP_ERROR", Message: "Could not clean up command resources. Effects may already have occurred.", Status: 1,
				}
				if result, ok := report.(responseReport); ok {
					failure.Request = &output.RequestFailure{RequestID: string(result.RequestID)}
				}
				report = failure
			}
		}()
	}

	switch command {
	case "talk":
		return app.talkWithInterrupt(ctx, talkWait, talk)
	case "send-now":
		// Native uses default SIGINT during startup (send_now_command.rs:80–104).
		// Retain cancellation for Go's release, delivery and settlement path.
		var deliveryCtx context.Context
		deliveryCtx, stopSendNow = notifyInterrupt(ctx)
		return app.sendNow(deliveryCtx, root, selected, inv.operands[0], sendDelay)
	case "reply":
		return app.reply(ctx, root, inv, body)
	case "result":
		return app.resultWithFailure(ctx, inv.operands[0], func(err error) *output.Failure {
			return app.responseStorageFailure(ctx, root, command, err, "No result was changed; retrying the identical command is safe.")
		})
	case "x":
		if flow {
			reader, _ := app.requests.(ports.ExchangeFlowReader)
			return readExchangeFlow(ctx, reader, app.store, inv)
		}
		if !listenStarted.IsZero() {
			return app.listenX(ctx, listenWait, inv, selected, listenStarted)
		}
		return app.exchange(ctx, inv, selected)
	default:
		return app.incoming(ctx, root, inv, selected, body)
	}
}

func (app application) requestOpenFailure(ctx context.Context, root home.Root, command string, err error) *output.Failure {
	if storage.IsNotWritable(err) {
		switch command {
		case "x":
			return commandStorageNotWritable(root, command, "No exchange attention was changed.", nil)
		case "reply":
			return commandStorageNotWritable(root, command, "Nothing was stored; retrying the identical reply command is safe.", app.codexReplyProof(ctx, root))
		case "result":
			return commandStorageNotWritable(root, command, "No result was changed; retrying the identical command is safe.", nil)
		case "talk":
			return commandStorageNotWritable(root, command, "No message was sent; retrying the identical command is safe.", nil)
		}
	}
	switch command {
	case "x":
		return exchangeFailure(err)
	case "talk":
		return talkFailure(err)
	case "send-now":
		return sendNowFailure(err)
	case "answer", "inbox":
		return incomingFailure(err)
	default:
		return responseServiceFailure(err)
	}
}
