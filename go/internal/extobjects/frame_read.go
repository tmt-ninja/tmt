package extobjects

// Typed reading of an admitted JSON value. Structure (a missing, unknown or
// wrongly typed field, an unknown discriminator) is ErrShape; a well-formed
// value outside its grammar or range is ErrValue. Fields are read in the
// native crate's order, so the first refusal has the same class.

// object is one JSON object whose fields are each taken exactly once; any
// field left over when it is finished is unknown.
type object struct {
	value *node
	taken int
}

func asObject(value *node) (*object, error) {
	if value.kind != '{' {
		return nil, ErrShape
	}
	return &object{value: value}, nil
}

func (o *object) optional(name string) *node {
	for _, m := range o.value.members {
		if m.name == name {
			o.taken++
			return m.val
		}
	}
	return nil
}

func (o *object) take(name string) (*node, error) {
	if value := o.optional(name); value != nil {
		return value, nil
	}
	return nil, ErrShape
}

func (o *object) finish() error {
	if o.taken != len(o.value.members) {
		return ErrShape
	}
	return nil
}

// reader accumulates the first refusal, so field reads stay in order.
type reader struct{ err error }

func (r *reader) fail(err error) {
	if r.err == nil {
		r.err = err
	}
}

func (r *reader) field(o *object, name string) *node {
	if r.err != nil {
		return nil
	}
	value, err := o.take(name)
	r.fail(err)
	return value
}

func (r *reader) text(value *node) string {
	if r.err != nil {
		return ""
	}
	if value.kind != '"' {
		r.fail(ErrShape)
		return ""
	}
	return value.text
}

func (r *reader) boolean(value *node) bool {
	if r.err != nil {
		return false
	}
	switch value.kind {
	case 't':
		return true
	case 'f':
		return false
	}
	r.fail(ErrShape)
	return false
}

func (r *reader) number(value *node) uint64 {
	if r.err != nil {
		return 0
	}
	if value.kind != '0' {
		r.fail(ErrShape)
		return 0
	}
	n := uint64(0)
	for i := 0; i < len(value.text); i++ {
		n = n*10 + uint64(value.text[i]-'0')
	}
	return n
}

func (r *reader) index(value *node) uint32 {
	n := r.number(value)
	if r.err == nil && n > 1<<32-1 {
		r.fail(ErrValue)
	}
	return uint32(n)
}

func (r *reader) textOf(o *object, name string) string   { return r.text(r.field(o, name)) }
func (r *reader) numberOf(o *object, name string) uint64 { return r.number(r.field(o, name)) }
func (r *reader) indexOf(o *object, name string) uint32  { return r.index(r.field(o, name)) }

func parsed[T any](r *reader, text string, parse func(string) (T, error)) T {
	var zero T
	if r.err != nil {
		return zero
	}
	value, err := parse(text)
	r.fail(err)
	return value
}

func (r *reader) uuid(o *object, name string) Uuid4 {
	return parsed(r, r.textOf(o, name), ParseUuid4)
}
func (r *reader) counter(o *object, name string) Counter {
	return parsed(r, r.textOf(o, name), ParseCounter)
}
func (r *reader) bytes32(o *object, name string) Bytes32 {
	return parsed(r, r.textOf(o, name), ParseBytes32)
}
func (r *reader) sha(o *object, name string) Sha256Hex {
	return parsed(r, r.textOf(o, name), ParseSha256Hex)
}
func (r *reader) policy(o *object, name string) Policy {
	return parsed(r, r.textOf(o, name), ParsePolicy)
}
func (r *reader) chunk(o *object, name string) Chunk {
	return parsed(r, r.textOf(o, name), ParseChunk)
}

// optionalBytes32 reads a member that may be absent.
func (r *reader) optionalBytes32(o *object, name string) *Bytes32 {
	if r.err != nil {
		return nil
	}
	value := o.optional(name)
	if value == nil {
		return nil
	}
	parsedValue := parsed(r, r.text(value), ParseBytes32)
	return &parsedValue
}

func (r *reader) optionalNumber(o *object, name string) *uint64 {
	if r.err != nil {
		return nil
	}
	value := o.optional(name)
	if value == nil {
		return nil
	}
	n := r.number(value)
	return &n
}

func (r *reader) object(value *node) *object {
	if r.err != nil {
		return nil
	}
	o, err := asObject(value)
	r.fail(err)
	return o
}

func (r *reader) finish(o *object) {
	if r.err == nil {
		r.fail(o.finish())
	}
}

// word reads a closed vocabulary member; an unknown word is unknown.
func (r *reader) word(value *node, words []string, unknown error) uint8 {
	text := r.text(value)
	if r.err != nil {
		return 0
	}
	for i, w := range words {
		if i > 0 && w == text {
			return uint8(i)
		}
	}
	r.fail(unknown)
	return 0
}

func readFrame(root *node) (Frame, error) {
	r := &reader{}
	o := r.object(root)
	if r.numberOf(o, "version") != 1 && r.err == nil {
		return nil, ErrValue
	}
	kind := r.textOf(o, "kind")
	if r.err != nil {
		return nil, r.err
	}
	var frame Frame
	switch kind {
	case "request":
		frame = readRequest(r, o)
	case "result":
		frame = readResult(r, o)
	case "admit":
		frame = readAdmit(r, o)
	case "admission":
		frame = readAdmission(r, o)
	case "origin-state":
		frame = readOriginState(r, o)
	default:
		return nil, ErrShape
	}
	if r.err != nil {
		return nil, r.err
	}
	return frame, nil
}

func readRequest(r *reader, o *object) *Request {
	request := &Request{Generation: r.uuid(o, "generation"), RequestID: r.counter(o, "requestId")}
	request.Origin = readOrigin(r, r.field(o, "origin"))
	method := Method(r.word(r.field(o, "method"), methodNames[:], ErrShape))
	input := r.field(o, "input")
	r.finish(o)
	if r.err == nil {
		request.Call = readCall(r, method, input)
	}
	return request
}

func readOrigin(r *reader, value *node) Origin {
	o := r.object(value)
	var origin Origin
	switch r.textOf(o, "kind") {
	case "local-extension":
	case "mounted":
		origin = Origin{Mounted: true, ID: r.uuid(o, "originId")}
	default:
		r.fail(ErrShape)
	}
	r.finish(o)
	return origin
}

func readCall(r *reader, method Method, input *node) Call {
	o := r.object(input)
	if r.err != nil {
		return nil
	}
	var call Call
	switch method {
	case MethodConfig:
		call = readConfigInput(r, o)
	case MethodRemoveNamespace:
		call = NamespaceInput{Namespace: r.bytes32(o, "namespace")}
	case MethodUsage:
		call = readUsageScope(r, o)
	case MethodRemove:
		call = readRemoveInput(r, o)
	case MethodList:
		call = readListInput(r, o)
	case MethodBegin:
		call = readBeginInput(r, o)
	case MethodPart:
		call = PartInput{TransferID: r.uuid(o, "transferId"), Index: r.indexOf(o, "index"), Bytes: r.chunk(o, "bytes")}
	case MethodCommit:
		call = CommitInput{TransferID: r.uuid(o, "transferId")}
	case MethodDiscard:
		call = DiscardInput{TransferID: r.uuid(o, "transferId")}
	case MethodStatus:
		call = readStatusInput(r, o)
	case MethodRead:
		call = readReadInput(r, o)
	case MethodMintRead:
		call = MintReadInput{Object: readRetained(r, r.field(o, "object"))}
	}
	r.finish(o)
	return call
}

func readRemoveInput(r *reader, o *object) RemoveInput {
	return RemoveInput{Namespace: r.bytes32(o, "namespace"), OpaqueKey: r.bytes32(o, "opaqueKey"),
		PayloadSHA256: r.sha(o, "payloadSha256"), PayloadBytes: r.numberOf(o, "payloadBytes")}
}

func readListInput(r *reader, o *object) ListInput {
	input := ListInput{Namespace: r.bytes32(o, "namespace")}
	input.After = r.optionalBytes32(o, "after")
	input.Limit = r.indexOf(o, "limit")
	return input
}

func readUsageScope(r *reader, o *object) UsageScope {
	switch r.textOf(o, "scope") {
	case "extension":
		return UsageScope{}
	case "namespace":
		namespace := r.bytes32(o, "namespace")
		return UsageScope{Namespace: &namespace}
	}
	r.fail(ErrValue)
	return UsageScope{}
}

func readUsage(r *reader, o *object) Usage {
	return Usage{ChargedBytes: r.numberOf(o, "chargedBytes"), Entries: r.indexOf(o, "entries"),
		ActiveUploads: r.indexOf(o, "activeUploads"), RetainedIdentities: r.indexOf(o, "retainedIdentities")}
}

func readConfigInput(r *reader, o *object) ConfigInput {
	return ConfigInput{Namespace: r.bytes32(o, "namespace"), Policy: r.policy(o, "policyInput")}
}

func readBeginInput(r *reader, o *object) BeginInput {
	return BeginInput{TransferID: r.uuid(o, "transferId"), Namespace: r.bytes32(o, "namespace"),
		OpaqueKey: r.bytes32(o, "opaqueKey"), Policy: r.policy(o, "policyInput"),
		PayloadSHA256: r.sha(o, "payloadSha256"), PayloadBytes: r.numberOf(o, "payloadBytes")}
}

func readStatusInput(r *reader, o *object) StatusInput {
	return StatusInput{TransferID: r.uuid(o, "transferId"), Namespace: r.bytes32(o, "namespace"),
		Policy: r.policy(o, "policyInput")}
}

func readReadInput(r *reader, o *object) ReadInput {
	return ReadInput{Namespace: r.bytes32(o, "namespace"), OpaqueKey: r.bytes32(o, "opaqueKey"),
		Policy: r.policy(o, "policyInput"), PayloadSHA256: r.sha(o, "payloadSha256"),
		PayloadBytes: r.numberOf(o, "payloadBytes"), Offset: r.numberOf(o, "offset"), Count: r.indexOf(o, "count")}
}

func readRetained(r *reader, value *node) Retained {
	o := r.object(value)
	retained := Retained{Namespace: r.bytes32(o, "namespace"), OpaqueKey: r.bytes32(o, "opaqueKey"),
		Policy: r.policy(o, "policyInput"), PayloadSHA256: r.sha(o, "payloadSha256"),
		PayloadBytes: r.numberOf(o, "payloadBytes")}
	r.finish(o)
	return retained
}

func readResult(r *reader, o *object) *ResultFrame {
	result := &ResultFrame{Generation: r.uuid(o, "generation"), RequestID: r.counter(o, "requestId")}
	result.Method = Method(r.word(r.field(o, "method"), methodNames[:], ErrShape))
	if r.err != nil {
		return result
	}
	if value := o.optional("transferId"); value != nil {
		id := parsed(r, r.text(value), ParseUuid4)
		result.TransferID = &id
	}
	if r.err != nil {
		return result
	}
	ok, failure := o.optional("ok"), o.optional("error")
	switch {
	case ok != nil && failure == nil:
		result.Success = readSuccess(r, ok)
	case ok == nil && failure != nil:
		code := readErrorCode(r, failure)
		result.Failure = &code
	default:
		r.fail(ErrShape)
	}
	r.finish(o)
	return result
}

func readSuccess(r *reader, value *node) Success {
	o := r.object(value)
	kind := r.textOf(o, "result")
	if r.err != nil {
		return nil
	}
	var success Success
	switch kind {
	case "config":
		success = readConfig(r, o)
	case "removed":
		success = Removed{}
	case "usage":
		success = UsageResult{Usage: readUsage(r, o)}
	case "listed":
		success = readListing(r, o)
	case "pending":
		success = Pending{NextIndex: r.indexOf(o, "nextIndex"), Received: r.numberOf(o, "received"),
			ExpiresAtMs: r.optionalNumber(o, "expiresAtMs")}
	case "progress":
		success = Progress{NextIndex: r.indexOf(o, "nextIndex"), Received: r.numberOf(o, "received")}
	case "committed":
		success = Committed{OpaqueKey: r.bytes32(o, "opaqueKey"), PayloadSHA256: r.sha(o, "payloadSha256"),
			PayloadBytes: r.numberOf(o, "payloadBytes")}
	case "state":
		success = StateResult{State: State(r.word(r.field(o, "state"), stateNames[:], ErrValue))}
	case "minted-read":
		success = MintedRead{ID: r.uuid(o, "id"), Proof: r.uuid(o, "proof")}
	case "read":
		success = ReadResult{Offset: r.numberOf(o, "offset"), TotalBytes: r.numberOf(o, "totalBytes"),
			Bytes: r.chunk(o, "bytes")}
	default:
		r.fail(ErrShape)
	}
	r.finish(o)
	return success
}

func readListing(r *reader, o *object) Listing {
	listing := Listing{}
	entries := r.field(o, "entries")
	if r.err == nil && entries.kind != '[' {
		r.fail(ErrShape)
	}
	if r.err != nil {
		return listing
	}
	for _, value := range entries.items {
		entry := r.object(value)
		listed := Listed{OpaqueKey: r.bytes32(entry, "opaqueKey"), PayloadSHA256: r.sha(entry, "payloadSha256"),
			PayloadBytes: r.numberOf(entry, "payloadBytes"), AdoptedAtMs: r.numberOf(entry, "adoptedAtMs")}
		r.finish(entry)
		if r.err != nil {
			return listing
		}
		listing.Entries = append(listing.Entries, listed)
	}
	listing.Next = r.optionalBytes32(o, "next")
	return listing
}

func readConfig(r *reader, o *object) ConfigResult {
	projection := r.textOf(o, "projection")
	backend := r.object(r.field(o, "backend"))
	config := ConfigResult{BackendID: r.textOf(backend, "id")}
	// As the native read: a non-default source refuses before editable is read.
	if source := r.textOf(backend, "source"); r.err == nil && source != "default" {
		r.fail(ErrValue)
	}
	if r.boolean(r.field(backend, "editable")) && r.err == nil {
		r.fail(ErrValue)
	}
	r.finish(backend)
	capabilities := r.object(r.field(o, "capabilities"))
	config.ImmutableCreate = r.boolean(r.field(capabilities, "immutableCreate"))
	config.ChunkedRead = r.boolean(r.field(capabilities, "chunkedRead"))
	config.RecoverByOriginalID = r.boolean(r.field(capabilities, "recoverByOriginalId"))
	r.finish(capabilities)
	fields := r.object(r.field(o, "limits"))
	config.Limits.Bounds = TransferBounds{PayloadBytes: r.numberOf(fields, "payloadBytes"),
		ChunkBytes: r.indexOf(fields, "chunkBytes")}
	if r.err != nil {
		return config
	}
	switch projection {
	case "browser":
	case "local":
		config.Limits.Local = true
		config.Limits.NamespaceBytes = r.numberOf(fields, "namespaceBytes")
		config.Limits.ExtensionBytes = r.numberOf(fields, "extensionBytes")
		config.Limits.InstallationBytes = r.numberOf(fields, "installationBytes")
	default:
		r.fail(ErrValue)
	}
	r.finish(fields)
	return config
}

func readErrorCode(r *reader, value *node) ErrorCode {
	o := r.object(value)
	code := ErrorCode{Code: Code(r.word(r.field(o, "code"), codeNames[:], ErrValue))}
	if r.err == nil && code.Code == CodeCapacity {
		code.Limit = Limit(r.word(r.field(o, "limit"), limitNames[:], ErrValue))
	}
	r.finish(o)
	return code
}

func readAdmit(r *reader, o *object) *Admit {
	admit := &Admit{Generation: r.uuid(o, "generation"), CallbackID: r.counter(o, "callbackId"),
		RequestID: r.counter(o, "requestId")}
	admit.Boundary = Checkpoint(r.word(r.field(o, "boundary"), checkpointNames[:], ErrValue))
	admit.Context = readContext(r, r.field(o, "context"))
	admit.Operation = readOperation(r, r.field(o, "operation"))
	r.finish(o)
	return admit
}

func readContext(r *reader, value *node) Context {
	o := r.object(value)
	var context Context
	switch r.textOf(o, "kind") {
	case "owner-session":
		context = Context{Kind: ContextOwnerSession, OriginID: r.uuid(o, "originId"),
			DeviceID: r.uuid(o, "deviceId"), GrantRevision: r.numberOf(o, "grantRevision")}
	case "mounted":
		context = Context{Kind: ContextMounted, OriginID: r.uuid(o, "originId")}
	case "local-extension":
	default:
		r.fail(ErrShape)
	}
	r.finish(o)
	return context
}

func readOperation(r *reader, value *node) Operation {
	o := r.object(value)
	method := Method(r.word(r.field(o, "method"), methodNames[:], ErrShape))
	var operation Operation
	if input := r.field(o, "input"); r.err == nil {
		operation.Input = readAdmitInput(r, method, input)
	}
	if r.err == nil {
		if disclosure := o.optional("disclosure"); disclosure != nil {
			operation.Disclosure = readDisclosure(r, disclosure)
		}
	}
	r.finish(o)
	return operation
}

func readAdmitInput(r *reader, method Method, value *node) AdmitInput {
	o := r.object(value)
	if r.err != nil {
		return nil
	}
	var input AdmitInput
	switch method {
	case MethodConfig:
		input = readConfigInput(r, o)
	case MethodRemoveNamespace:
		input = NamespaceInput{Namespace: r.bytes32(o, "namespace")}
	case MethodUsage:
		input = readUsageScope(r, o)
	case MethodRemove:
		input = readRemoveInput(r, o)
	case MethodList:
		input = readListInput(r, o)
	case MethodBegin:
		input = readBeginInput(r, o)
	case MethodStatus:
		input = readStatusInput(r, o)
	case MethodRead:
		input = readReadInput(r, o)
	case MethodMintRead:
		input = MintReadInput{Object: readRetained(r, r.field(o, "object"))}
	case MethodPart:
		input = PartAdmit{TransferID: r.uuid(o, "transferId"), Index: r.indexOf(o, "index"),
			Length: r.indexOf(o, "length"), Retained: readRetained(r, r.field(o, "retained"))}
	case MethodCommit:
		input = CommitAdmit{TransferID: r.uuid(o, "transferId"), Retained: readRetained(r, r.field(o, "retained"))}
	case MethodDiscard:
		input = DiscardAdmit{TransferID: r.uuid(o, "transferId"), Retained: readRetained(r, r.field(o, "retained"))}
	}
	r.finish(o)
	return input
}

func readDisclosure(r *reader, value *node) Disclosure {
	o := r.object(value)
	class := r.textOf(o, "class")
	if r.err != nil {
		return nil
	}
	var disclosure Disclosure
	switch class {
	case "config":
		projection := r.word(r.field(o, "projection"), []string{"", "browser", "local"}, ErrValue)
		disclosure = DisclosedConfig{Local: projection == 2}
	case "status":
		disclosure = DisclosedStatus{NextIndex: r.indexOf(o, "nextIndex"), Received: r.numberOf(o, "received"),
			ExpiresAtMs: r.optionalNumber(o, "expiresAtMs")}
	case "progress":
		disclosure = DisclosedProgress{NextIndex: r.indexOf(o, "nextIndex"), Received: r.numberOf(o, "received")}
	case "receipt":
		disclosure = DisclosedReceipt{OpaqueKey: r.bytes32(o, "opaqueKey"), PayloadSHA256: r.sha(o, "payloadSha256"),
			PayloadBytes: r.numberOf(o, "payloadBytes")}
	case "terminal":
		disclosure = DisclosedTerminal{State: State(r.word(r.field(o, "state"), stateNames[:], ErrValue))}
	case "removed":
		disclosure = DisclosedRemoved{}
	case "usage":
		disclosure = DisclosedUsage{Usage: readUsage(r, o)}
	case "listed":
		disclosure = DisclosedListed{Count: r.indexOf(o, "count")}
	case "minted-read":
		disclosure = DisclosedMintedRead{}
	case "bytes":
		disclosure = DisclosedBytes{Offset: r.numberOf(o, "offset"), Length: r.indexOf(o, "length")}
	default:
		r.fail(ErrShape)
	}
	r.finish(o)
	return disclosure
}

func readAdmission(r *reader, o *object) *Admission {
	admission := &Admission{Generation: r.uuid(o, "generation"), CallbackID: r.counter(o, "callbackId"),
		RequestID: r.counter(o, "requestId")}
	admission.Decision = Decision(r.word(r.field(o, "decision"), decisionNames[:], ErrValue))
	r.finish(o)
	return admission
}

func readOriginState(r *reader, o *object) *OriginState {
	state := &OriginState{Generation: r.uuid(o, "generation"), OriginID: r.uuid(o, "originId")}
	state.Phase = OriginPhase(r.word(r.field(o, "state"), []string{"", "established", "closed"}, ErrValue))
	r.finish(o)
	return state
}
