# Browser and tmt wire (proto)

This buf v2 module is the typed wire between browser clients and tmt (#6938,
Connect foundation). Browser clients are the Colab app and client, the Remote
client, the browser add-on and paired devices. The prose contracts it carries
stay authoritative for behavior, for example [extension-api.md](../extension-api.md)
and [identity-status-v1.md](../identity-status-v1.md). This tree owns the
message shapes and their JSON form.

## Layout

- `tmt/<area>/v1/<area>.proto`: one `tmt.<area>.v1` package and one `Service`
  per area. A method's full name, such as
  `tmt.identity.v1.IdentityService/Status`, is its operation name on every
  transport.
- `tmt/wire/v1/wire.proto`: `WireService.Info`, which reports the wire version.
- `vectors/*.json`: one request and response pair per file, for a named
  method, in canonical proto3 JSON. A Go test (`go/internal/wire`) and a
  TypeScript test read the same files. Every method has at least one vector.
- Generated code is committed. Go goes to `go/internal/wire/gen`. TypeScript
  (protobuf-es v2, whose service descriptors connect-es clients use) goes to
  `@tmt/wire` in `typescript/packages/wire`. Core owns that package, and GUI
  and Remote import it. It imports nothing from an app.

Run `go/scripts/proto.sh lint | breaking <ref> | generate | check`. buf and the
generators are pinned as tools in `go/tools/proto/go.mod`. Code quality runs
lint, a breaking check against `main` and the generated-code drift check when
these inputs change, and on every push to `main`.

## Rules

- **Codec:** Connect JSON (proto3 JSON) on every browser path. Binary comes
  only after a measured need.
- **Defaults:** canonical proto3 JSON omits default values: `false`, `0`, `""`,
  empty lists and absent messages. An absent `found` is `false`, and an absent
  `status` means none.
- **Generated code only:** every consumer, Go or TypeScript, decodes these
  messages through the generated code. No code reads their JSON by hand.
- **Vectors:** vectors are canonical proto3 JSON in field order. The Go and the
  TypeScript test each round-trip every vector byte for byte, apart from
  insignificant whitespace.
- **Presence:** where "unset" means something other than `false`, `0` or `""`,
  the field is `optional` or a message: `paused`, `mood`, `reason`, `since_ms`.
  A plain `bool` such as `found` or `stale` is used only where `false` is its
  real meaning.
- **Switching on:** no Connect-served method goes live before its consumer
  reads it through generated code. Until a port switches, today's JSON (for
  example `found: false` and `status: null`) stays on the current wire.
- **Times and revisions:** `int64` only. JSON carries them as strings, never as
  a number in some places and a string in others.
- **Open sets:** values such as activity `state` or passthrough `reason` are
  strings, and consumers treat an unknown value as documented in the prose
  contract. Closed sets may be enums.
- **Signed canonical bytes** travel as opaque `bytes` fields. The Yjs stream
  stays outside proto.
- **Breaking changes:** `buf breaking` (FILE rules) runs against `main`. A
  breaking change needs a new `tmt.<area>.v2` package and a new wire version.

## Serving

No new network listener in the tmt CLI.

- **Plain HTTP surfaces** that already admit sessions, such as the Colab serve
  routes and Digest web, mount Connect handlers in the same server, behind the
  same origin and session checks.
- **Remote** keeps its signed envelope. The payload is the proto JSON request
  or response, and the operation is the method's full name. Per-message
  signatures, grants and scope checks stay where they are. There is no
  unsigned Connect side door.
- **The `tmt api` pipe** between extension servers and tmt may carry the same
  messages as proto JSON, but it is not a Connect transport.

## Wire version

`WireService.Info` returns `{wire, minPeer}`, versions and nothing else. It is
the only method callable before authentication, and only over loopback. A
paired device calls it inside its authenticated signed-envelope channel. The
browser add-on and paired devices call it first. They refuse, with a named
error, a peer whose range excludes their own wire version.
