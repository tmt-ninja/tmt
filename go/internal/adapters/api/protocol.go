package api

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/config"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/exthooks"
	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tick"
	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

const ProtocolVersion = 1

const sessionStaleCode = "API_SESSION_STALE"

type versionRange struct {
	Min uint64 `json:"min"`
	Max uint64 `json:"max"`
}

var supported = versionRange{ProtocolVersion, ProtocolVersion}

// Fault is the public error resource for an admitted API request.
type Fault struct {
	Code       string             `json:"code"`
	Message    string             `json:"message"`
	Reason     string             `json:"reason,omitempty"`
	Fix        string             `json:"fix,omitempty"`
	Supported  *versionRange      `json:"supported,omitempty"`
	Current    map[string]*string `json:"current,omitempty"`
	Signalled  *bool              `json:"signalled,omitempty"`
	TerminalID string             `json:"terminalId,omitempty"`
	// Agent is what a refused identity.remove may leave behind.
	Agent *IdentityAgent `json:"agent,omitempty"`
	// Programs run in the member's shell, which a stop would end with it.
	Programs []string `json:"programs,omitempty"`
	// Seen goes back with the stop that may end them.
	Seen []string `json:"seen,omitempty"`
}

func (f *Fault) Error() string { return f.Message }

func invalid() *Fault {
	return &Fault{Code: "API_INPUT_INVALID", Message: "Invalid operation, fields or bounded input."}
}

// Request is the admitted v1 envelope. Operation-specific input validation
// happens before an operation can open storage or perform effects.
type Request struct {
	Operation string
	Input     jsontext.Value
	Identity  *string
	Anonymous bool
}

type envelope struct {
	Version    *uint64        `json:"version"`
	Operation  *string        `json:"operation"`
	Input      jsontext.Value `json:"input"`
	Identity   *string        `json:"identity"`
	Originator *string        `json:"originator"`
}

// Decode admits the version, exact field names and attribution rules of v1.
func Decode(body []byte) (Request, *Fault) {
	var wire envelope
	if len(body) > InputLimit || json.Unmarshal(body, &wire, json.RejectUnknownMembers(true)) != nil ||
		wire.Version == nil || wire.Operation == nil || len(wire.Input) == 0 {
		return Request{}, invalid()
	}
	if *wire.Version != ProtocolVersion {
		version := supported
		return Request{}, &Fault{
			Code: "API_VERSION_UNSUPPORTED", Message: "Unsupported API major version.", Supported: &version,
		}
	}
	// v1 input is a JSON object for every operation (native api.rs, #7163): an array never
	// binds by position, and any other value is refused here, once.
	if !bytes.HasPrefix(bytes.TrimLeft(wire.Input, " \t\r\n"), []byte("{")) {
		return Request{}, invalid()
	}
	anonymous := wire.Originator != nil && *wire.Originator == "anonymous"
	if wire.Originator != nil && !anonymous {
		return Request{}, invalid()
	}
	if wire.Identity != nil && (len(*wire.Identity) > 256 || strings.TrimSpace(*wire.Identity) == "") {
		return Request{}, invalid()
	}
	hasIdentity := wire.Identity != nil
	if requiresOriginator(*wire.Operation) {
		if hasIdentity == anonymous {
			return Request{}, invalid()
		}
	} else if anonymous || hasIdentity && *wire.Operation != orchestrationWrite {
		return Request{}, invalid()
	}
	return Request{Operation: *wire.Operation, Input: wire.Input, Identity: wire.Identity, Anonymous: anonymous}, nil
}

func requiresOriginator(operation string) bool {
	switch operation {
	case "dispatch.create", "orchestration.job.run", opsRoomsWrite, opsRoomsRetire, opsRequestsSendNow, opsRequestsAck:
		return true
	default:
		return false
	}
}

// Server serves local API requests against the invocation's resolved data root.
type Server struct {
	Board     BoardReads
	Service   ServiceActions
	JobActor  JobActorResolver
	RuleActor func(context.Context, *storage.Storage, bool) storage.RuleActor
	// IsPerson reports whether the user calls from their own terminal.
	IsPerson   func(context.Context) bool
	Root       home.Root
	ExecuteJob JobExecution
	// ResolveEvaluators decides who judges a check job that is saved.
	ResolveEvaluators func(*storage.Storage) orchestration.EvaluatorResolver
	CaptureWorkspace  workspace.CaptureSocket
	ResolveUserName   func() (string, error)
	DispatchDelivery  DispatchDelivery
	SendNow           SendNowExecution
	IdentityAction    IdentityActionExecution
	// Discover, when set, resolves the root lazily like native
	// api_command.rs:59-89: the server's own Root and executions are unused,
	// and the first request that needs paths calls Discover, which returns
	// the bound server, or false on a refused discovery. A refusal answers
	// that request unavailable and the next one discovers again.
	Discover func() (Server, bool)
}

type requestSession struct {
	board     BoardReads
	service   ServiceActions
	jobActor  JobActorResolver
	flow      boardFlowSnapshot
	ruleActor func(context.Context, *storage.Storage, bool) storage.RuleActor
	isPerson  func(context.Context) bool
	// discover is set while the session has no root yet (Server.Discover).
	discover          func() (Server, bool)
	root              home.Root
	store             *storage.Storage
	executeJob        JobExecution
	resolveEvaluators func(*storage.Storage) orchestration.EvaluatorResolver
	captureWorkspace  workspace.CaptureSocket
	resolveUserName   func() (string, error)
	dispatchDelivery  DispatchDelivery
	sendNow           SendNowExecution
	identityAction    IdentityActionExecution
	commandRun        opsCommandSession
	lifecycle         *exthooks.Collector
	// working is working.read's per-identity state, held only while this
	// session lives (#8040).
	working map[core.IdentityID]*workingEntry
}

func (s Server) newRequestSession() requestSession {
	if s.Discover != nil {
		return requestSession{discover: s.Discover}
	}
	var session requestSession
	session.bind(s)
	return session
}

// bind gives the session the server's root and its root-bound executions.
func (s *requestSession) bind(server Server) {
	s.ruleActor, s.isPerson = server.RuleActor, server.IsPerson
	s.board, s.service, s.jobActor = server.Board, server.Service, server.JobActor
	s.discover, s.root, s.executeJob, s.captureWorkspace = nil, server.Root, server.ExecuteJob, server.CaptureWorkspace
	s.resolveUserName, s.dispatchDelivery, s.sendNow, s.identityAction = server.ResolveUserName, server.DispatchDelivery,
		server.SendNow, server.IdentityAction
	s.resolveEvaluators = server.ResolveEvaluators
	s.lifecycle = exthooks.NewCollector(server.Root, process.Runner{})
}

// flushLifecycle delivers captured lifecycle events; a session that never
// discovered its root has none.
func (s *requestSession) flushLifecycle() {
	if s.lifecycle != nil {
		s.lifecycle.Flush(context.Background())
	}
}

func (s *requestSession) close() error {
	if s.store == nil {
		return nil
	}
	return s.store.Close()
}

func unavailable() *Fault {
	return &Fault{
		Code:    "API_UNAVAILABLE",
		Message: "Operation could not be confirmed. For a write, inspect its operation receipt or current revision before retrying.",
	}
}

func operationFault(err error) *Fault {
	var failure *core.RequestFailure
	if errors.As(err, &failure) {
		return &Fault{Code: failure.Code, Message: failure.Message}
	}
	return unavailable()
}

// ServeOnce reads one JSON document through EOF and writes one response.
func (s Server) ServeOnce(input *os.File, output io.Writer) (int, error) {
	body, err := process.ReadInputStdin(input, InputLimit)
	session := s.newRequestSession()
	var result SessionResponse
	if err != nil || len(body) > InputLimit {
		code := "API_INPUT_INVALID"
		if errors.Is(err, process.ErrInputTimeout) {
			code = "API_INPUT_TIMEOUT"
		}
		result, err = encodeFault(&Fault{
			Code: code, Message: "Expected one bounded JSON request on non-terminal stdin, closed within five seconds.",
		})
	} else {
		result, err = session.respond(body)
		if closeErr := session.close(); closeErr != nil && err == nil && result.Status == 0 {
			result, err = encodeFault(unavailable())
		}
	}
	if err != nil {
		return 1, err
	}
	line := append(result.Body, '\n')
	n, err := output.Write(line)
	if err == nil && n != len(line) {
		err = io.ErrShortWrite
	}
	if err != nil {
		return 1, err
	}
	session.flushLifecycle()
	return result.Status, nil
}

// ServeSession serves consecutive requests on the same redirected descriptors.
func (s Server) ServeSession(input, output *os.File) (int, error) {
	session := s.newRequestSession()
	session.commandRun = opsCommandSession{input: input, output: output}
	// Native api_command::serve_session delivers only after publishing a frame.
	status, err := ServeSession(input, output, session.respond, session.flushLifecycle)
	if closeErr := session.close(); closeErr != nil {
		return 1, errors.Join(err, closeErr)
	}
	return status, err
}

func (s *requestSession) respond(body []byte) (SessionResponse, error) {
	return s.respondContext(context.Background(), body)
}

func (s *requestSession) respondContext(ctx context.Context, body []byte) (SessionResponse, error) {
	request, decodeFault := Decode(body)
	// Ops bounds the child externally. Give each aggregate read one Core
	// contention budget across discovery, schema checks and every snapshot.
	// A session gets a fresh budget for each frame. Never time out a mutation
	// on account of a preceding read.
	switch request.Operation {
	case boardFlow, boardMembers, boardConfig, boardRooms, boardInbox, opsRoomsRoster, opsRequestsList, opsRequestsShow, opsChangesCursor,
		opsReferencesResolve, opsIdentitiesStatus, opsResponsesRecent, opsResponsesTimeline:
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, storage.ReadTimeout)
		defer cancel()
	}
	var keep opsKeepCommand
	var keepOK bool
	if request.Operation == opsTerminalCommandKeep {
		keep, keepOK = decodeOpsKeepCommand(request.Input)
	}
	var keepTag *uint64
	if keepOK && s.commandRun.input != nil {
		keepTag = keep.ReplyTag
	}
	if s.lifecycle != nil {
		ctx = s.lifecycle.Context(ctx)
	}
	now := uint64(time.Now().UnixMilli())
	if s.discover != nil {
		// Native api_command.rs:59-89: an invalid envelope keeps its own
		// fault and the constant capabilities answer without paths. Any
		// other request discovers the root first; a refusal is unavailable,
		// and the session stays unbound so a later request retries.
		if decodeFault != nil {
			return encodeFault(decodeFault)
		}
		if request.Operation != "capabilities" {
			server, ok := s.discover()
			if !ok {
				response, err := encodeFault(unavailable())
				return withOpsKeepReply(response, err, keepTag)
			}
			s.bind(server)
			ctx = s.lifecycle.Context(ctx)
		}
	}
	if s.discover != nil {
		// The constant capabilities: no schema check without a root.
	} else if fault := s.checkSchema(ctx); fault != nil {
		response, err := encodeFault(fault)
		return withOpsKeepReply(response, err, keepTag)
	}
	if decodeFault != nil {
		return encodeFault(decodeFault)
	}

	var value any
	switch request.Operation {
	case opsWorkingRead:
		data, fault := s.workingRead(ctx, request.Input)
		if fault != nil {
			return encodeFault(fault)
		}
		value = data
	case "digest.rhythm":
		var q struct {
			IDs  []core.IdentityID `json:"identityIds"`
			From uint64            `json:"fromMs"`
			To   uint64            `json:"toMs"`
		}
		if !decodeObject(request.Input, &q) || !validIdentities(q.IDs, 1, 256) || q.From >= q.To || q.To-q.From > 30*86400000 || q.To > now {
			return encodeFault(invalid())
		}
		if fault := s.open(ctx); fault != nil {
			return encodeFault(fault)
		}
		data, err := s.store.DigestRhythm(ctx, q.IDs, q.From, q.To)
		if err != nil {
			return encodeFault(operationFault(err))
		}
		value = data
	case "digest.rules.counts", "digest.rules.list", "digest.rules.show", "digest.rules.history", "digest.rules.set", "digest.rules.revert", "digest.rules.delete", "digest.rules.evaluate", "digest.rules.dry-run", "digest.rules.effect":
		var input core.DigestRuleInput
		counts := request.Operation == "digest.rules.counts"
		if counts {
			var pin struct {
				Team string `json:"team"`
				ID   string `json:"teamId"`
			}
			if !decodeObject(request.Input, &pin) || !core.ValidUUID(pin.ID) {
				return encodeFault(invalid())
			}
			input.Team, input.TeamId = pin.Team, pin.ID
		} else if !decodeObject(request.Input, &input) {
			return encodeFault(invalid())
		}
		if input.Team == "" || s.ruleActor == nil {
			return encodeFault(invalid())
		}
		if fault := s.open(ctx); fault != nil {
			return encodeFault(fault)
		}
		preview := counts || request.Operation == "digest.rules.show" && input.DryRun
		result, err := s.store.DigestRulesAs(ctx, strings.TrimPrefix(request.Operation, "digest.rules."), input, s.ruleActor(ctx, s.store, preview), now)
		if err != nil {
			return encodeFault(operationFault(err))
		}
		value = result
	case opsIdentityHooksRegister, opsIdentityHooksPending, opsIdentityHooksAttempt, opsIdentityHooksAck:
		result, fault := s.respondIdentityHooks(ctx, request)
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case opsIdentityStop, opsIdentityRemove:
		result, fault := s.respondIdentityAction(ctx, request)
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case opsIdentitiesStatus:
		result, fault := s.respondIdentitiesStatus(ctx, request, now)
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case opsIdentityMetadataApply, opsIdentityRename:
		var fault *Fault
		if request.Operation == opsIdentityRename {
			value, fault = s.respondIdentityRename(ctx, request.Input, now)
		} else {
			value, fault = s.respondIdentityMetadataApply(ctx, request.Input)
		}
		if fault != nil {
			return encodeFault(fault)
		}
	case opsRoomsWrite, opsRoomsRetire:
		respond := s.respondOpsRoomWrite
		if request.Operation == opsRoomsRetire {
			respond = s.respondOpsRoomRetire
		}
		result, fault := respond(ctx, request)
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case opsSkillsInstall, opsSkillsRemove:
		respond := respondSkillInstall
		if request.Operation == opsSkillsRemove {
			respond = respondSkillRemove
		}
		result, fault := respond(s.root, request.Input)
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case opsSkillsList:
		result, fault := s.respondOpsSkillsList(ctx, request.Input)
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case consumptionChanges:
		since, query, ok := decodeConsumptionChanges(request.Input, now)
		if !ok {
			return encodeFault(invalid())
		}
		if fault := s.open(ctx); fault != nil {
			return encodeFault(fault)
		}
		changed, err := consumptionChangesDocument(ctx, s.store, since, query)
		if err != nil {
			return encodeFault(unavailable())
		}
		value = changed
	case consumptionLimits:
		if !emptyObject(request.Input) {
			return encodeFault(invalid())
		}
		limits, fault := consumptionLimitsDocument(s.root, now)
		if fault != nil {
			return encodeFault(fault)
		}
		value = limits
	case boardService, serviceStart, serviceStop, serviceEnsure, serviceDuty:
		result, fault := s.respondService(ctx, request)
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case boardFlow, boardMembers, boardConfig, boardRooms, boardInbox:
		result, fault := s.respondBoard(ctx, request, now)
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case "capabilities", "storage.root":
		if !emptyObject(request.Input) {
			return encodeFault(invalid())
		}
		if request.Operation == "capabilities" {
			value = capabilities()
		} else {
			value = map[string]string{"dataRoot": s.root.Dir}
		}
	case opsRoomsRoster, opsUserIdentity, opsUserPerson, opsChangesCursor, opsReferencesResolve, opsPaneScreen, opsTerminalStream, opsTerminalResume, opsTerminalCommandTarget, opsTerminalSavedList, opsTerminalSavedGet:
		result, fault := s.respondOpsStartup(ctx, request, now)
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case opsPaneGlance, opsPaneChoose:
		result, fault := s.respondOpsPaneGlance(ctx, request)
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case opsTerminalSavedOpenShell, opsTerminalSavedRemove:
		result, fault := s.respondOpsSavedShell(ctx, request)
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case opsTerminalSavedMove:
		result, fault := s.respondOpsSavedMove(ctx, request)
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case extensionUses:
		result, fault := respondExtensionUses(request.Input)
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case opsDriverModels:
		if !emptyObject(request.Input) {
			return encodeFault(invalid())
		}
		result, fault := respondOpsDriverModels()
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case opsTerminalRename:
		result, fault := respondOpsAuxiliaryRename(ctx, s.root, request)
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case opsTerminalClose:
		result, fault := respondOpsAuxiliaryClose(ctx, s.root, request)
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case opsTerminalRun:
		result, fault := s.respondOpsAuxiliaryRun(ctx, request)
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case opsTerminalSendsList, opsTerminalSendsAnswer:
		var result any
		var fault *Fault
		if request.Operation == opsTerminalSendsList {
			result, fault = s.respondTerminalSendsList(ctx, request)
		} else {
			result, fault = s.respondTerminalSendsAnswer(ctx, request)
		}
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case opsTerminalRead:
		result, fault := s.respondOpsTerminalRead(ctx, request)
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case opsTerminalOpen, opsTerminalList:
		result, fault := s.respondOpsAuxiliary(ctx, request)
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case opsTerminalReset:
		result, fault := s.respondOpsTerminalReset(ctx, request)
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case opsTerminalRelaunch:
		result, fault := s.respondOpsTerminalRelaunch(ctx, request)
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case opsResponsesTimeline:
		result, fault := s.respondOpsResponseTimeline(ctx, request, now)
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case opsResponsesRecent:
		result, fault := s.respondOpsRecentResponses(ctx, request, now)
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case opsRequestsSendNow:
		result, fault := s.respondOpsSendNow(ctx, request)
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case opsRequestsAck:
		result, fault := s.respondOpsRequestAck(ctx, request)
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case opsRequestsList:
		result, fault := s.respondOpsRequestList(ctx, request.Input, now)
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case opsRequestsShow:
		result, fault := s.respondOpsRequestDetail(ctx, request, now)
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case opsFormsList, opsFormsAnswer:
		respond := s.respondOpsFormsList
		if request.Operation == opsFormsAnswer {
			respond = s.respondOpsFormsAnswer
		}
		result, fault := respond(ctx, request.Input)
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case memberSettings:
		result, fault := s.respondMemberSettings(ctx, request.Input)
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case memberStream:
		result, fault := s.respondMemberStream(ctx, request)
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case memberHeadless:
		result, fault := s.respondMemberHeadless(ctx, request.Input)
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case memberInterrupt:
		result, fault := s.respondMemberInterrupt(ctx, request.Input)
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case opsKeptList, opsKeptShow, opsKeptRemove, opsKeptAdd:
		result, fault := s.respondOpsKept(ctx, request)
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case opsNotesRead:
		result, fault := s.respondOpsNotes(ctx, request)
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case opsTerminalCommandKeep:
		if !keepOK {
			return encodeFault(invalid())
		}
		result, fault := s.respondOpsCommandKeep(ctx, keep)
		if fault != nil {
			response, err := encodeFault(fault)
			return withOpsKeepReply(response, err, keepTag)
		}
		body, err := json.Marshal(result)
		return withOpsKeepReply(SessionResponse{Body: body}, err, keepTag)
	case opsShellRun:
		result, fault := s.respondOpsShellRun(ctx, request)
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case opsTerminalCommandRun:
		result, fault, err := s.respondOpsCommandRun(ctx, request, &s.commandRun)
		if err != nil {
			return SessionResponse{}, err
		}
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case dispatchCreate:
		result, fault := s.createDispatch(ctx, request)
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case dispatchShow:
		id, ok := decodeDispatchShow(request.Input)
		if !ok {
			return encodeFault(invalid())
		}
		if fault := s.open(ctx); fault != nil {
			return encodeFault(fault)
		}
		receipt, fault := ReadDispatchReceipt(ctx, storage.NewRequestService(s.store, nil), id)
		if fault != nil {
			return encodeFault(fault)
		}
		value = receipt
	case "workspace.capture":
		if !emptyObject(request.Input) {
			return encodeFault(invalid())
		}
		enabled, err := config.WorkspaceCaptureEnabled(s.root)
		if err != nil {
			return encodeFault(unavailable())
		}
		var report workspace.CaptureReport
		if enabled {
			report, err = workspace.CaptureRecorded(ctx, s.root, now, s.captureWorkspace)
			if err != nil {
				return encodeFault(unavailable())
			}
		}
		value = report
	case "tick.status":
		if !emptyObject(request.Input) {
			return encodeFault(invalid())
		}
		status, err := tick.Status(s.root, now)
		if errors.Is(err, tick.ErrInvalid) {
			return encodeFault(&Fault{Code: "TICK_INPUT_INVALID", Message: tick.ErrInvalid.Error()})
		}
		if err != nil {
			return encodeFault(&Fault{Code: "TICK_IO", Message: "Tick I/O failed: " + err.Error()})
		}
		value = status
	case orchestrationRead:
		read := decodeOrchestration(request.Input, now)
		if read == nil {
			return encodeFault(invalid())
		}
		if fault := s.open(ctx); fault != nil {
			return encodeFault(fault)
		}
		result, failure := read(ctx, s.store)
		if failure != nil {
			return encodeFault(operationFault(failure))
		}
		value = result
	case orchestrationJobRun:
		result, fault := s.runJob(ctx, request)
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case orchestrationJobHold:
		result, fault := s.holdJob(ctx, request.Input, now)
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case orchestrationWrite:
		result, fault := s.writeOrchestration(ctx, request.Input, request.Identity, now)
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case digestReceivingSync:
		input, ok := decodeReceivingSync(request.Input)
		if !ok {
			return encodeFault(invalid())
		}
		if fault := s.open(ctx); fault != nil {
			return encodeFault(fault)
		}
		result, fault := s.syncReceiving(ctx, input)
		if fault != nil {
			return encodeFault(fault)
		}
		value = result
	case "digest.wake.step":
		input, ok := decodeWake(request.Input)
		if !ok {
			return encodeFault(invalid())
		}
		if fault := s.open(ctx); fault != nil {
			return encodeFault(fault)
		}
		result, err := s.wake(ctx, input)
		if err != nil {
			return encodeFault(operationFault(err))
		}
		value = result
	case "digest.checklist.claim":
		input, ok := decodeClaim(request.Input)
		if !ok {
			return encodeFault(invalid())
		}
		if fault := s.open(ctx); fault != nil {
			return encodeFault(fault)
		}
		result, err := s.claimChecklist(ctx, input, now)
		if err != nil {
			return encodeFault(operationFault(err))
		}
		value = result
	case "digest.checklist.flush":
		input, ok := decodeFlush(request.Input)
		if !ok {
			return encodeFault(invalid())
		}
		// Native api.rs:816-834: Flush alone among Digest operations loads
		// delivery settings, before storage opens.
		var delay time.Duration
		if s.dispatchDelivery.Settings != nil {
			settings, err := s.dispatchDelivery.Settings()
			if err != nil {
				return encodeFault(&Fault{Code: "CONFIG_ERROR", Message: "Could not load delivery settings."})
			}
			delay = settings.PasteEnterDelay
		}
		if fault := s.open(ctx); fault != nil {
			return encodeFault(fault)
		}
		result, err := s.flushChecklist(ctx, input, now, delay)
		if err != nil {
			return encodeFault(operationFault(err))
		}
		value = result
	default:
		digest := decodeDigest(request.Operation, request.Input, now)
		usage := decodeUsage(request.Operation, request.Input, now)
		if digest == nil && usage == nil {
			return encodeFault(invalid())
		}
		if fault := s.open(ctx); fault != nil {
			return encodeFault(fault)
		}
		var err error
		if digest != nil {
			value, err = digest(ctx, s.store)
		} else {
			value, err = usage(ctx, s.store)
		}
		if err != nil {
			return encodeFault(operationFault(err))
		}
	}
	encoded, err := json.Marshal(value, json.Deterministic(true))
	if err != nil {
		return encodeFault(unavailable())
	}
	if len(encoded) > OutputLimit {
		return encodeFault(&Fault{Code: "API_OUTPUT_TOO_LARGE", Message: "Response exceeds the API bound; request a smaller page."})
	}
	return SessionResponse{Body: encoded}, nil
}

func (s *requestSession) open(ctx context.Context) *Fault {
	if s.store != nil {
		return nil
	}
	store, err := storage.Open(ctx, s.root)
	if err != nil {
		if storage.IsNotWritable(err) {
			return storageNotWritable(s.root.Dir)
		}
		fault := unavailable()
		if message, ok := storage.UpdateProblem(err); ok {
			fault.Message = message
		}
		return fault
	}
	s.store = store
	return s.checkSchema(ctx)
}

// storageNotWritable is native api_command's fault for an unwritable root
// (Failure::storage_access): the runtime's storage refusal (Codex's
// sandbox) when there is one, else the generic sandbox explanation.
func storageNotWritable(dir string) *Fault {
	const effect = "No API operation was performed."
	if refusal, refused := codex.StorageRefusal(invoke.LookupEnv, dir, "api", nil); refused {
		return &Fault{Code: "STORAGE_NOT_WRITABLE", Reason: refusal.Reason, Fix: refusal.Fix,
			Message: refusal.Why + " " + effect}
	}
	return &Fault{Code: "STORAGE_NOT_WRITABLE", Message: fmt.Sprintf(
		"TMT cannot write its data directory %s. An agent sandbox may be blocking it: use the provider's escalation for the next authorized command. %s", dir, effect)}
}

func (s *requestSession) checkSchema(ctx context.Context) *Fault {
	if s.store == nil {
		return nil
	}
	version, err := s.store.SchemaVersion(ctx)
	if err != nil {
		return unavailable()
	}
	if version != uint64(storage.SchemaVersion) {
		return &Fault{
			Code:    sessionStaleCode,
			Message: "Core storage changed schema; reopen the API session with the current executable.",
		}
	}
	return nil
}

func emptyObject(input jsontext.Value) bool {
	var object map[string]jsontext.Value
	return json.Unmarshal(input, &object) == nil && object != nil && len(object) == 0
}

func encodeFault(fault *Fault) (SessionResponse, error) {
	body, err := json.Marshal(struct {
		Error *Fault `json:"error"`
	}{fault})
	status := 1
	if fault.Code == "METADATA_CONFLICT" {
		status = 5
	}
	return SessionResponse{Body: body, Status: status, Stale: fault.Code == sessionStaleCode}, err
}

// nativeOperationOrder is native api.rs's operation list, in the order its
// capabilities answer advertises it.
var nativeOperationOrder = []string{
	"digest.rhythm",
	"digest.rules.counts", "digest.rules.list", "digest.rules.show", "digest.rules.history", "digest.rules.set", "digest.rules.revert", "digest.rules.delete", "digest.rules.evaluate", "digest.rules.dry-run", "digest.rules.effect",
	"orchestration.read", "orchestration.write", "orchestration.job.run", "orchestration.job.hold", "tick.status",
	"digest.receiving.sync", "digest.wake.step", "digest.policy.set", "digest.policy.clear",
	"digest.policy.show", "digest.checklist.dueNow", "digest.checklist.flush", "digest.stats.show",
	"digest.checklist.read", "digest.checklist.history", "digest.checklist.claim", "digest.checklist.settle",
	"digest.wakeTurns", "capabilities", "storage.root", "workspace.capture", "changes.cursor", "requests.list",
	"requests.show", "keptReplies.list", "keptReplies.show", "keptReplies.remove", "keptReplies.add",
	"requests.sendNow",
	"requests.ack", "responses.recent", "responses.timeline", "pane.screen", "terminal.stream",
	"terminal.resume", "terminal.relaunch", "terminal.reset", "terminal.open", "terminal.run", "terminal.list", "terminal.rename", "terminal.read", "terminal.close", "terminalSends.list", "terminalSends.answer",
	"terminal.command.target", "terminal.command.run", "terminal.command.keep", "terminal.saved.list",
	"terminal.saved.get", "terminal.saved.move", "terminal.saved.remove", "terminal.saved.openShell",
	"shell.run", "forms.list", "forms.answer", "dispatch.show", "dispatch.create", "rooms.write",
	"rooms.retire", "rooms.roster", "notes.read", "identityHooks.register", "identityHooks.pending",
	"identityHooks.attempt", "identityHooks.ack", "skills.install", "skills.remove", "skills.list",
	"references.resolve", "identities.status", "identity.meta.apply", "identity.rename", "identity.stop",
	"identity.remove", "user.identity", "user.person", "consumption.history", "consumption.changes",
	"consumption.retired", "consumption.limits", "drivers.models", "extensions.uses",
	boardFlow, boardMembers, boardConfig, boardRooms, boardInbox, opsWorkingRead, opsPaneGlance, opsPaneChoose,
	boardService, serviceStart, serviceStop, serviceEnsure, serviceDuty,
	memberStream, memberInterrupt, memberHeadless, memberSettings,
}

func supportedOperations() []string {
	return nativeOperationOrder
}

// SupportsOperation reports whether this executable advertises an API operation.
func SupportsOperation(name string) bool {
	return slices.Contains(supportedOperations(), name)
}

// capabilities follows native api.rs's capabilities json! field order.
func capabilities() any {
	type limits struct {
		InputBytes  int `json:"inputBytes"`
		OutputBytes int `json:"outputBytes"`
	}
	type session struct {
		Framing               string `json:"framing"`
		TerminalCommandOutput bool   `json:"terminalCommandOutput"`
	}
	return struct {
		Version    any      `json:"version"`
		Supported  any      `json:"supported"`
		Operations []string `json:"operations"`
		Limits     limits   `json:"limits"`
		Commands   []string `json:"commands"`
		Session    session  `json:"session"`
	}{ProtocolVersion, supported, supportedOperations(), limits{InputLimit, OutputLimit},
		[]string{"identity", "list", "room", "x", "reply", "result", "notes"}, session{"ndjson", true}}
}
