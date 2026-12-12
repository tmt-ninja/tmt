package extobjects

import (
	"strconv"
	"strings"
)

// Canonical compact JSON for a checked frame: fixed field order, no
// whitespace. Every string written is a constrained spelling (UUID, counter,
// base64url, hex or a fixed word), so none needs escaping.

type jsonObject struct{ b strings.Builder }

func newObject() *jsonObject {
	o := &jsonObject{}
	o.b.WriteByte('{')
	return o
}

func (o *jsonObject) key(name string) {
	if o.b.Len() > 1 {
		o.b.WriteByte(',')
	}
	o.b.WriteByte('"')
	o.b.WriteString(name)
	o.b.WriteString(`":`)
}

func (o *jsonObject) text(name, value string) *jsonObject {
	o.key(name)
	o.b.WriteByte('"')
	o.b.WriteString(value)
	o.b.WriteByte('"')
	return o
}

func (o *jsonObject) number(name string, value uint64) *jsonObject {
	o.key(name)
	o.b.WriteString(strconv.FormatUint(value, 10))
	return o
}

func (o *jsonObject) raw(name, value string) *jsonObject {
	o.key(name)
	o.b.WriteString(value)
	return o
}

func (o *jsonObject) boolean(name string, value bool) *jsonObject {
	return o.raw(name, strconv.FormatBool(value))
}

func (o *jsonObject) finish() string {
	o.b.WriteByte('}')
	return o.b.String()
}

func writeFrame(frame Frame) string {
	o := newObject().number("version", 1)
	switch f := frame.(type) {
	case *Admit:
		o.text("kind", "admit").text("generation", f.Generation.String()).
			text("callbackId", f.CallbackID.String()).text("requestId", f.RequestID.String()).
			text("boundary", checkpointNames[f.Boundary]).raw("context", writeContext(f.Context)).
			raw("operation", writeOperation(f.Operation))
	case *Admission:
		o.text("kind", "admission").text("generation", f.Generation.String()).
			text("callbackId", f.CallbackID.String()).text("requestId", f.RequestID.String()).
			text("decision", decisionNames[f.Decision])
	case *OriginState:
		o.text("kind", "origin-state").text("generation", f.Generation.String()).
			text("originId", f.OriginID.String()).text("state", [...]string{"", "established", "closed"}[f.Phase])
	case *Request:
		o.text("kind", "request").text("generation", f.Generation.String()).
			text("requestId", f.RequestID.String()).raw("origin", writeOrigin(f.Origin)).
			text("method", f.Call.Method().String()).raw("input", writeCall(f.Call))
	case *ResultFrame:
		o.text("kind", "result").text("generation", f.Generation.String()).
			text("requestId", f.RequestID.String()).text("method", f.Method.String())
		if f.TransferID != nil {
			o.text("transferId", f.TransferID.String())
		}
		if f.Success != nil {
			o.raw("ok", writeSuccess(f.Success))
		} else {
			o.raw("error", writeErrorCode(*f.Failure))
		}
	}
	return o.finish()
}

func writeOrigin(origin Origin) string {
	o := newObject()
	if origin.Mounted {
		o.text("kind", "mounted").text("originId", origin.ID.String())
	} else {
		o.text("kind", "local-extension")
	}
	return o.finish()
}

// writeInput writes the inputs a request and an admission share.
func writeInput(o *jsonObject, input any) {
	switch i := input.(type) {
	case ConfigInput:
		o.text("namespace", i.Namespace.String()).text("policyInput", i.Policy.String())
	case NamespaceInput:
		o.text("namespace", i.Namespace.String())
	case UsageScope:
		if i.Namespace == nil {
			o.text("scope", "extension")
		} else {
			o.text("scope", "namespace").text("namespace", i.Namespace.String())
		}
	case RemoveInput:
		o.text("namespace", i.Namespace.String()).text("opaqueKey", i.OpaqueKey.String()).
			text("payloadSha256", i.PayloadSHA256.String()).number("payloadBytes", i.PayloadBytes)
	case ListInput:
		o.text("namespace", i.Namespace.String())
		if i.After != nil {
			o.text("after", i.After.String())
		}
		o.number("limit", uint64(i.Limit))
	case BeginInput:
		o.text("transferId", i.TransferID.String()).text("namespace", i.Namespace.String()).
			text("opaqueKey", i.OpaqueKey.String()).text("policyInput", i.Policy.String()).
			text("payloadSha256", i.PayloadSHA256.String()).number("payloadBytes", i.PayloadBytes)
	case StatusInput:
		o.text("transferId", i.TransferID.String()).text("namespace", i.Namespace.String()).
			text("policyInput", i.Policy.String())
	case ReadInput:
		o.text("namespace", i.Namespace.String()).text("opaqueKey", i.OpaqueKey.String()).
			text("policyInput", i.Policy.String()).text("payloadSha256", i.PayloadSHA256.String()).
			number("payloadBytes", i.PayloadBytes).number("offset", i.Offset).number("count", uint64(i.Count))
	case MintReadInput:
		o.raw("object", writeRetained(i.Object))
	case PartInput:
		o.text("transferId", i.TransferID.String()).number("index", uint64(i.Index)).text("bytes", i.Bytes.String())
	case CommitInput:
		o.text("transferId", i.TransferID.String())
	case DiscardInput:
		o.text("transferId", i.TransferID.String())
	case PartAdmit:
		o.text("transferId", i.TransferID.String()).number("index", uint64(i.Index)).
			number("length", uint64(i.Length)).raw("retained", writeRetained(i.Retained))
	case CommitAdmit:
		o.text("transferId", i.TransferID.String()).raw("retained", writeRetained(i.Retained))
	case DiscardAdmit:
		o.text("transferId", i.TransferID.String()).raw("retained", writeRetained(i.Retained))
	}
}

func writeCall(call Call) string {
	o := newObject()
	writeInput(o, call)
	return o.finish()
}

func writeRetained(r Retained) string {
	return newObject().text("namespace", r.Namespace.String()).text("opaqueKey", r.OpaqueKey.String()).
		text("policyInput", r.Policy.String()).text("payloadSha256", r.PayloadSHA256.String()).
		number("payloadBytes", r.PayloadBytes).finish()
}

func writeUsage(o *jsonObject, u Usage) {
	o.number("chargedBytes", u.ChargedBytes).number("entries", uint64(u.Entries)).
		number("activeUploads", uint64(u.ActiveUploads)).number("retainedIdentities", uint64(u.RetainedIdentities))
}

func writeSuccess(success Success) string {
	o := newObject()
	switch s := success.(type) {
	case Removed:
		o.text("result", "removed")
	case UsageResult:
		o.text("result", "usage")
		writeUsage(o, s.Usage)
	case Listing:
		o.text("result", "listed")
		entries := make([]string, len(s.Entries))
		for i, e := range s.Entries {
			entries[i] = newObject().text("opaqueKey", e.OpaqueKey.String()).
				text("payloadSha256", e.PayloadSHA256.String()).number("payloadBytes", e.PayloadBytes).
				number("adoptedAtMs", e.AdoptedAtMs).finish()
		}
		o.raw("entries", "["+strings.Join(entries, ",")+"]")
		if s.Next != nil {
			o.text("next", s.Next.String())
		}
	case ConfigResult:
		o.text("result", "config")
		writeConfig(o, s)
	case Pending:
		o.text("result", "pending").number("nextIndex", uint64(s.NextIndex)).number("received", s.Received)
		if s.ExpiresAtMs != nil {
			o.number("expiresAtMs", *s.ExpiresAtMs)
		}
	case Progress:
		o.text("result", "progress").number("nextIndex", uint64(s.NextIndex)).number("received", s.Received)
	case Committed:
		o.text("result", "committed").text("opaqueKey", s.OpaqueKey.String()).
			text("payloadSha256", s.PayloadSHA256.String()).number("payloadBytes", s.PayloadBytes)
	case StateResult:
		o.text("result", "state").text("state", s.State.String())
	case MintedRead:
		o.text("result", "minted-read").text("id", s.ID.String()).text("proof", s.Proof.String())
	case ReadResult:
		o.text("result", "read").number("offset", s.Offset).number("totalBytes", s.TotalBytes).
			text("bytes", s.Bytes.String())
	}
	return o.finish()
}

func writeConfig(o *jsonObject, c ConfigResult) {
	backend := newObject().text("id", c.BackendID).text("source", "default").boolean("editable", false).finish()
	capabilities := newObject().boolean("immutableCreate", c.ImmutableCreate).
		boolean("chunkedRead", c.ChunkedRead).boolean("recoverByOriginalId", c.RecoverByOriginalID).finish()
	limits := newObject().number("payloadBytes", c.Limits.Bounds.PayloadBytes).
		number("chunkBytes", uint64(c.Limits.Bounds.ChunkBytes))
	projection := "browser"
	if c.Limits.Local {
		projection = "local"
		limits.number("namespaceBytes", c.Limits.NamespaceBytes).number("extensionBytes", c.Limits.ExtensionBytes).
			number("installationBytes", c.Limits.InstallationBytes)
	}
	o.text("projection", projection).raw("backend", backend).raw("capabilities", capabilities).
		raw("limits", limits.finish())
}

func writeErrorCode(code ErrorCode) string {
	o := newObject().text("code", codeNames[code.Code])
	if code.Code == CodeCapacity {
		o.text("limit", limitNames[code.Limit])
	}
	return o.finish()
}

func writeContext(c Context) string {
	o := newObject()
	switch c.Kind {
	case ContextOwnerSession:
		o.text("kind", "owner-session").text("originId", c.OriginID.String()).
			text("deviceId", c.DeviceID.String()).number("grantRevision", c.GrantRevision)
	case ContextMounted:
		o.text("kind", "mounted").text("originId", c.OriginID.String())
	default:
		o.text("kind", "local-extension")
	}
	return o.finish()
}

func writeOperation(op Operation) string {
	input := newObject()
	writeInput(input, op.Input)
	o := newObject().text("method", op.Input.Method().String()).raw("input", input.finish())
	if op.Disclosure != nil {
		o.raw("disclosure", writeDisclosure(op.Disclosure))
	}
	return o.finish()
}

func writeDisclosure(disclosure Disclosure) string {
	o := newObject()
	switch d := disclosure.(type) {
	case DisclosedRemoved:
		o.text("class", "removed")
	case DisclosedUsage:
		o.text("class", "usage")
		writeUsage(o, d.Usage)
	case DisclosedListed:
		o.text("class", "listed").number("count", uint64(d.Count))
	case DisclosedConfig:
		projection := "browser"
		if d.Local {
			projection = "local"
		}
		o.text("class", "config").text("projection", projection)
	case DisclosedStatus:
		o.text("class", "status").number("nextIndex", uint64(d.NextIndex)).number("received", d.Received)
		if d.ExpiresAtMs != nil {
			o.number("expiresAtMs", *d.ExpiresAtMs)
		}
	case DisclosedProgress:
		o.text("class", "progress").number("nextIndex", uint64(d.NextIndex)).number("received", d.Received)
	case DisclosedReceipt:
		o.text("class", "receipt").text("opaqueKey", d.OpaqueKey.String()).
			text("payloadSha256", d.PayloadSHA256.String()).number("payloadBytes", d.PayloadBytes)
	case DisclosedTerminal:
		o.text("class", "terminal").text("state", d.State.String())
	case DisclosedMintedRead:
		o.text("class", "minted-read")
	case DisclosedBytes:
		o.text("class", "bytes").number("offset", d.Offset).number("length", uint64(d.Length))
	}
	return o.finish()
}
