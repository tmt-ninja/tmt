# Remote channel protocol v1

**Implementation status:** the local door and its signed agent operations are shipped.
This document owns host-driver authentication, local device identity/grants, wire values, operations,
and the extension channel API. tmt-lead owns this contract and reviews its changes and cross-squad
seams before runtime/SDK code. The
[security design](https://github.com/wkh237/tmt/issues/478#issuecomment-5910827518),
[M1 ruling](https://github.com/wkh237/tmt/issues/478#issuecomment-5911118171) and
[transport-layer decision](https://github.com/wkh237/tmt/issues/478#issuecomment-5911165578) are
its inputs. The owner's 2026-10-02 decisions on [#955](https://github.com/wkh237/tmt/issues/955)
supersede the M1 rules for mandatory hold, per-agent allowlists, own-results-only reads, forced
grant expiry and serve windows.

## Owners and layers

Remote owns its listeners, exact carrier bytes, operation admission, replay, authority and private state.
Core owns its public dispatch, request and input-safety semantics independently of Remote
authentication. Remote uses only the fixed public Core APIs/JSON commands: Core has no dependency
on Remote device keys, pairing or trust grants, and no Remote base-trust check is added to Core.
Its existing safety checks remain.
Colab owns page/epoch/role/writer admission and content cryptography through the
[extension channel API](#extension-channel-api); content verification grants no machine access.

## Host driver authentication

The local door pairs a device key to the machine and exact origin. It checks Host and Origin,
authorizes operations with the persisted grant and revalidates effects at the existing fence.
Revoking a grant ends its sessions. Colab owns its own page, epoch, role and writer checks.

## Transport binding: `network-https`

The loopback entry always runs. Network options open a second entry in the same process,
with its own listener, origin, window, sessions and routes. The two share the store and the
machine key only: a grant, cookie or session of one entry is refused on the other, and the
loopback rules do not change. The process starts only when both listeners are bound, and a
network listener that fails later ends the process. To opt in, use `tmt remote serve --listen <ip:port> --public-origin <https-origin>`
with one TLS mode. An explicit `serve` may take each of these options from its environment variable instead
(`TMT_REMOTE_LISTEN` and so on); nothing else that starts Remote does.
The origin is a single canonical HTTPS origin with no path,
credentials, query, fragment or explicit default port.

- `--tls direct --tls-cert <path> --tls-key <path>` requires TLS 1.3. Protect the
  private key with owner-only permissions. New handshakes read the certificate
  and key again so they can be replaced without restarting.
- `--tls proxy --proxy-peers <cidrs>` accepts plaintext only from listed direct
  peer addresses. Restrict the backend to the TLS terminator, preserve Host and
  Origin, and disable request body logging. Forwarding headers confer no authority.
  For a `*.ts.net` origin in front of a loopback listener, `serve` prints the `tailscale serve`
  command that a person runs, always to that local port and never to a Unix socket, and the one that takes it back.
  Before them it names the oldest Tailscale version to use (1.104.4) and the command that shows it. Remote reads no
  version and runs no Tailscale command. When the entry closes, `stop` and `off` say that such a rule stays, with the
  command that shows it and the one that takes it back.

Host must equal the public authority. POST and upgrades require the exact Origin,
including on CLI requests. Reject foreign and null origins. No cross-origin API
is exposed. While the entry is open, plain `status` adds `origins`: the loopback origin, then
the public one. The readiness document adds `networkAddress`. A signed-in
owner browser can read it at `<prefix>/x/-/shell`. The public origin persists in
`remote.db`. Changing it with outstanding grants requires `--change-origin`,
which revokes the old grants and expires invitations. Without network options the
network grants stay dormant. The additive tables use the existing member and grant identities
and preserve the schema version and column layouts read by earlier binaries.

**Enrollment.** The local owner runs `members invite <name> [--role owner|user]`
or `agents create <name> [--owner <member-id>]` under `tmt remote`. An agent
belongs to a person. Omitting its owner requires exactly one active network owner.
Only the local control socket can issue an owner invitation. Treat the output as
private. The browser opens `<origin><prefix>/join#<code>` and clears the fragment.
For `tmt remote login <https-join-address>`, pass the address without the fragment
and supply the code separately on stdin or through `TMT_REMOTE_INVITE`. Never put
the code in command arguments. The 128-bit code expires after 24 hours. Only its
digest is stored.

Under the machine prefix, POST `/pair` with `{secret}` returns the local-v1
descriptor with binding `network-https`. The challenge is the first 16 bytes of
SHA-256 over the concatenated window and offer IDs. POST `{secret,candidate}`
to the same endpoint using the existing code proof, device signature and receipt
proof with the exact HTTPS origin. The invitation normally constitutes approval.
With `--confirm`, compare the device words and run
`tmt remote members confirm <invite-id> <four words>` while the request is pending.
Approval pins that key. Claim, device association and grant issuance are atomic.
The invite is single use. Neither a session nor an operation accepts the code
as a credential.

**Authority.** Each member has at most five devices. From its devices a member can have at most 20 agents and five
open invitations for own devices; one more answers a signed `REMOTE_MEMBER_LIMIT`. The next invitation removes the
member's ended ones and the agents that never used theirs. A new rotation replaces an unclaimed one. The local owner
has none of these limits. Network grants last 30 days,
have an empty agent list and carry only `ext.use`. No Core operation is available.
POST `/append` admits signed session opening and the signed network operations
`network.status` and `network.invite`. Inviting people and revoking devices belong to
the local owner on this machine. A network browser is never the owner's designated
browser, whatever its member's role is, and pairing one leaves that designation alone.
People can invite their own agents. Self invitations retain the member and device
kind. `tmt remote rotate` stages a replacement key before claim. The replacement
and old grant revocation commit together. Only the matching replacement can
recover its receipt. Revoking a person also revokes their agents in the same
transaction. End affected sessions and close their mounted sockets within one
second. Browser cookies require Secure, HttpOnly and SameSite Strict and are scoped
to `<prefix>/x/`.

**Signing in again.** A session ends with the Remote process. A paired browser opens a new one
without an invitation: it reads the current window from `POST /sdk/mount`, as on loopback. On the
network entry of a released build that answer never names an extension or a mount.

**Mount gate.** In a released build the network entry has no route to a mounted Colab, comments,
answers or upgrades, also for mounts added after startup. Colab stays on the loopback entry. A
build with the `networkcolab` tag, which no release step may name, adds the owner's mount for the
browser proof and the security review of #8762:

- It serves `/page/…`, a redirect from `/` to it, which is public and shows nothing, the legacy redirects from `/colab` and `/p/<id>`,
  `/sdk/shell.js` and `<prefix>/x/colab/`. The home, Remote,
  settings, Digest and reader routes, the owner reads and diagnostics stay 404.
- All but the mount carry no authority. Every request to the mount, including assets, file reads and
  the WebSocket, needs a live session of a remote owner: role `owner`, kind person, a `browser`, and
  `confirmed:true`. All others get 404 before Colab hears of the request. Headers of a proxy never count.
- The shell read lists the Colab module for such a browser, and no module for any other owner.
- Both entries share the object hub. A file read is bound to the session that asked for it. Access
  is checked right before each part of a file is written. After a removal no further part passes that check; a part
  that passed it before may still go out.
- The mount needs `--tls proxy`. With `--tls direct`, which has no WebSocket upgrade, Colab stays closed as in a released
  build.
- No Core operation becomes available, so no request from the network adds, changes or runs a job.

The network device context extends the loopback fields with `memberId`,
`memberRole` and `memberKind` (person or agent). Only an owner has `owner:true`. `confirmed:true`
is added for a device whose key the local owner approved with `tmt remote members confirm`.
These fields establish identity, never a page role. Enabling Colab requires GUI
confirmation of per-operation member role checks, page-specific socket closure
within one second on role change or removal, and sandbox and CSP isolation of
cross-user HTML. CLI devices must remain unable to post comments or answers.

## Transport binding: `loopback-http`

**Shipped local driver.** The door uses pairing, device grants and signed messages.

The door address is `http://127.0.0.1:<port>/`. Remote operations live under `/r/<16 lowercase
base32>/`, a stable per-machine prefix that is not a credential; extensions live under its
`x/<extension>/` subtree. Under the prefix, exactly the four POST operation routes below and that
subtree exist, and no path reaches both. Only the running remote binds IPv4 loopback by default.
Require exact numeric Host/bound port, reject forwarded-host authority, ambient bearer
authentication, duplicate framing headers, queries/fragments, percent escapes/dot segments or extra
slashes on remote routes. Cookies are admitted only as the door session described under signed
envelopes. No unauthenticated GET inventory.

Another Host gets status 400 with an empty answer. When it is `127.0.0.1`, `localhost` or `[::1]`
with another port, as through a tunnel with two different numbers, the answer says that both sides of
the tunnel need this door's port, and what to do when it is taken. A page request gets a static page, any other
request the error `REMOTE_OTHER_PORT`. Neither repeats anything of the request. The network entry never answers so.

**Colab origins (#7353).** A space's Colab origin set is exactly this door's origin,
`http://127.0.0.1:<port>`, which is also the origin the Colab app is served from, so a page reads it as
`location.origin` and the door serves no origin list. Loopback has no LAN binding, tunnel host or separate
short-link host: short links are paths on this origin. A page opens at `/page/<selector>` or through the legacy redirects below.
The reader entry stays `/read/<linkId>` with 4 to 64 characters from `[A-Za-z0-9_-]`. Any other origin, including `localhost:<port>`, IPv6 loopback, another scheme or
another port, is an outside link. Recognizing an origin only decides how a link is displayed; it grants
nothing. The network binding publishes its origin through the owner read above. [`colab-origins-v1.json`](colab-origins-v1.json) holds the accepted and refused forms;
the Remote tests check them against the door's own routes.

| HTTP route        | Message-layer action                                                                                   |
| ----------------- | ------------------------------------------------------------------------------------------------------ |
| `POST /append`    | One signed request or session.open control envelope; authenticate before durable adoption/core access. |
| `POST /subscribe` | One signed subscribe control; bounded long-poll, signed response batch/cursor. No SSE.                 |
| `POST /ack`       | One signed ack control; no core attention mutation.                                                    |
| `POST /pair`      | Enrollment fields/proofs for an already machine-opened local offer; no client-created offer.           |

The Remote-owned short-entry table forwards exactly `GET /read/<id>` in place to Colab's public
mount entry, without a Remote redirect. `/page/…` is a route of the
[TMT web app](#public-browser-routes) and `/p/<id>` redirects into it; neither is forwarded. IDs contain exactly 4–64 ASCII `[0-9A-Za-z_-]` characters; on `/read/<id>`, query,
`tmt-session`, extra segments and upgrades refuse. Thread targets and reader capabilities
stay in browser fragments, never server paths. Navigation permits absent Origin or the
exact door Origin; cross-origin Origin and cross-site fetch metadata receive generic HTML 403.
Shared Host/framing admission and mount reply/deadline bounds remain unchanged.

Short entries never resolve a cookie/session, forward device context or trigger object setup.
Only the existing forwarded-header allowlist reaches Colab, with Remote-computed Host and
`tmt-mount`. The response is whatever Colab's public entry returns: Remote adds no catalog or
page lookup, strips `Set-Cookie`, rejects `101`, forces `Cache-Control: no-store` and retains
its existing Referrer-Policy rule. No unauthenticated GET inventory is added. Unmounted,
unsafe, missing or unavailable Colab sockets give the generic refusal page with the existing
mount status, independent of ID existence. The cookie remains scoped to `Path=/r/<prefix>/x/`;
ordinary mounted APIs/assets/WebSockets and anonymous admission are unchanged. Adding a route
or extension to the static Remote-owned table requires a contract change; extensions cannot
register entries in that static table; declared `rootAppFamily` navigation is separate. Colab owns short-ID resolution and the browser's eventual app URL.

### Public browser routes

Browser assets live at the door root, disjoint from the route prefix, under the same Host, path and
framing rules. The door serves one TMT web app: GET/HEAD of exactly `/`, `/settings`, `/settings/`,
`/remote`, `/remote/`, `/remote/overview`, `/remote/members`, `/remote/my-devices`, `/remote/settings`,
`/digest`, `/digest/`, `/page`, `/page/`, `/page/<segments>`,
and root app families admitted from an extra module description below (each suffix segment
`[A-Za-z0-9_-]+`, at most 160 bytes after the family plus `/`) answer the same static
`shell.html`, whose only script is `/sdk/shell.js`. Roots require an explicit admitted
description, never a catch-all; `/sdk/*`, `/x/`, `/read/`, `/pair` and `/r/` keep their own handling,
and the document reads no cookie or session. Its policy is the pairing page policy below plus only
what the Colab route needs in the same document, `img-src 'self' data:`, `worker-src 'self'` and
`frame-src 'self'`, with `object-src 'none'`; it is no wider than Colab's mounted document policy.
With no mounted extension or with a mount advertising `pageRoute: true`,
GET and HEAD of `/p/<id>`, `/colab/p/<id>`, `/colab/pages/<id>` and `/colab/short/<id>` redirect directly to
`/page/<id>`. Both `/colab` and `/colab/` lead to `/page/`. Other admitted `/colab/<segments>`
paths keep their suffix under `/page/`. Each redirect answers 308 with an empty body and
the original query bytes. Fragments stay in the browser. The door never reads a page catalog.
While a mounted extension has no confirmed `pageRoute`, the door serves the shell
at `/colab` and its admitted descendants. Short links redirect to `/colab/p/<id>`
with the same query and fragment rules.
The short form `/p/<id>` also accepts a single letter, hyphen and digit 1–9. A
malformed `/p` path receives the generic HTML 404 page. App/`/p/<id>` queries: `key=value` split on `&`; unreserved keys except
`tmt-session`; values: unreserved, `+`, `*` or `%HH` (hex). Bad pairs/escapes/escaped keys: 400.
Remote never decodes; app/308 queries are byte-exact. The client router switches routes in that
one document: each route is a module mounted into the shared web shell, and Colab's module is
loaded only from the composed shell's `entry` (below), never without an owner session. The rail is
Home, Colab, Remote, Digest and other described modules in their composed order, with
TMT settings last, filled from the [composed shell](#module-descriptions-and-composed-shell) when the
browser holds an owner session; a module the answer does not describe stays listed, disabled, with
its reason. Design follows Colab's availability; the composed rail order places it
between Colab and Remote. Its root route imports only the explicitly described, mount-confined extra entry.
A missing entry stays link-only via the paired Colab alias. `/` is Home: it lists, per module,
the described Needs-you count, a waiting pairing offer from `/sdk/pair-offer`, and the modules'
described `home` cards; it reads nothing else. When exactly one primary module's description
carries a valid `homePage` (#6474), the Home rail item and `/` open that page instead, and Home is
current there; no claim, an invalid claim or more than one keeps this Home. The pairing offer stays
the shell's notification on every route. `/settings` and `/settings/` are TMT settings, its
sections listed in the module menu. Digest uses
[owner browser reads](#owner-browser-reads). Until a page has a browser read, the page says it is not in the browser yet, names the terminal command
that shows the same facts and shows no values. Home preferences remain a
separate consumer. Remote has two levels under one app route. `/remote/` (`/remote` names the same entry)
is My Remotes, the origin-local public registry. Its rows open the selected door's `/remote/overview`.
The current door's persistent tabs are `/remote/overview`, `/remote/members`,
`/remote/my-devices` and `/remote/settings`; no Remote ID appears in a path.
`remote-routes.ts` owns their browser route/menu declaration; native page admission mirrors the explicit
set. Reload, Back and Forward select the same tab without replacing its retained form/draft models.
The rail links to My Remotes and the current Remote.
The old `/remote/machine`, `/remote/devices` and `/remote/connect` views have no redirect or alias.
Overview reuses connection and admitted management observations for role, designation and capabilities,
and the composed shell's reported Needs-you count when available. Missing evidence remains unknown.
A designated readable browser is Admin; a readable non-designated pairing is Member. Labels add no
admission. Unconfirmed access does not assert a known role. Unreadable storage or transport
uncertainty never authorizes re-pairing.
Pairing is not an app route: `/remote/pair` stays its own document with its own policy (below),
so its fragment-erasing bootstrap runs before any other script. It shows the same rail, with no
router, and its links load the app's routes.

Only legacy `/pair` GET/HEAD requests return 308 with constant `Location: /remote/pair` and an
empty body; the query is discarded without reflection. Host and Origin checks and cross-site
`Sec-Fetch-Site` refusal precede the redirect; CSP, no-store and no-referrer remain. Only that
redirect path admits a discarded query; other target grammars are unchanged. Browsers retain a
fragment across the redirect, and the pairing bootstrap erases it before any subresource.
Other methods and `/pair/…` refuse. The reader entry `/read/`, prefixed protocol/mount routes,
`/sdk/*` and the `/x/` refusal keep their existing behavior.

`GET /remote/pair` serves the pairing page with `default-src 'none'; script-src 'self';
style-src 'self'; img-src data:; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'`.
The landing, pairing, settings and error pages share this policy and embed the shared TMT SVG favicon as data; images cannot make network requests.
`GET /sdk/pair.js` serves the synchronous fragment-erasing bootstrap, which then loads the SDK.
`GET /sdk/shell.js` is the same-origin entry that starts the TMT web app from the served SDK.
`GET /sdk/pair-offer` returns only the current unconfirmed offer's
`{profile, binding, machineId, windowId, offerId, address, serverChallenge}` descriptor with `no-store`; absent, expired, cancelled
or confirmed offers return the generic JSON 404. Cross-origin loads refuse. The code remains
exclusively in the captured fragment. Old `/pair/<descriptor>` paths refuse; no compatibility route
remains. Malformed pairing-page paths receive generic
HTML errors with their refusal status. These pages load only the embedded same-origin
`GET /sdk/pages.css` stylesheet, using the shared design tokens (the same `header` group as Colab's header) and system font
fallbacks without network fonts. Protocol refusals below `/r/` remain JSON. `GET /sdk/remote-v1.js` serves the device SDK as
`text/javascript; charset=utf-8` with `nosniff`; the path names the SDK interface version, not a
build, so it is not cached across upgrades. `POST /sdk/mount` takes exactly `{path}` from a page on
the door's own origin and answers `{machineId, windowId, address, extension, mount}`: this run's
identity and the mounted extension that contains `path`, including a valid enabled public short
entry in the same Remote-owned table, the primary `/page/…` app family, its `/colab` aliases, or an
admitted extra's declared root app family mapped to that extra's own extension, or null. It
scopes honest use, such as which extension a page certifies keys for, and is not a security
boundary: mounted extensions share one browser trust domain and only owner-installed extensions
mount. None of these routes reads the door cookie or grants authority.

Route action and envelope kind/operation must agree. Body is one UTF-8 JSON document, Content-Type
application/json, one Content-Length, no transfer encoding, at most one request/connection;
Connection: close. Header/body acquisition times out within five seconds; pairing max 16 KiB,
headers max 8 KiB. The four POST message-layer routes in the table are suffixes of the remote route prefix. Envelope
payload bounds come from core capabilities plus a fixed 8 KiB metadata budget; base64 wire bound is
exactly `4 * ceil(decodedLimit / 3) + 8192`. Subscribe bounds include at most 50
metadata/notification entries; full core bodies use a separate bounded result request, never an
unbounded batch. Core subprocess deadline is 15 seconds and advertised output cap is enforced;
failed write observation is uncertain.

Except for the bounded enrollment form on /pair, unsigned/unknown/revoked/expired requests receive
HTTP 404 with body `{}` and no machine key/inventory. Edge may verify the same Ed25519 envelope
before handing it to the message service; its authorization is still rechecked there. Other HTTP
outcomes only report delivery: 200 for signed response, 202 for adopted request, 400/413 for bounded
framing, 429 for edge rate refusal and 503 for unconfirmed transport. Never infer logical
acceptance/failure from HTTP alone.

An add-on's exact HTTP Origin must match the envelope/grant origin. Pending pairing checks the
proposed origin, then terminal confirmation pins it. A CLI has origin `cli` and no browser Origin.
Missing/null/additional origin or envelope mismatch cannot silently pass as add-on traffic. Real
MV3 acceptance must prove the selected fetch context supplies this Origin; change the reviewed
binding if browser evidence requires it. CORS names only that exact allowed origin,
methods/headers, no wildcard/credentials. Bounded OPTIONS has no core effect or authority; every
actual request still requires its proof/signature.

### User path

1. **Start.** `tmt remote start` runs the remote door and the routes of enabled extensions. It does
   not enroll, restart or reconfigure agents, and needs no `--channel` flag or separate MCP setup.
   Native-channel enrollment is a local driver concern.
2. **Connect.** `tmt remote open /` opens the local page and enrolls a new browser with the
   read-only default grant. Native opens carry a short-lived fragment only to the opener; printed
   and shared page links remain code-free. Manual `tmt remote pair` remains available for advanced
   use and explicit sending policy.
3. **Talk.** A device with a sending grant uses the ordinary Core dispatch path, without
   per-message approval. Automatic browser enrollment grants only the four read scopes.

Automatic validation is remote's job and never adds a user step. A design that needs another user
step goes to the owner before it enters this contract.

The four hard lines are: authenticated pairing; no arbitrary shell or command endpoint; no paste
into an enrolled pane; no automatic resend after an uncertain outcome. In addition, membership of an
extension resource (for example a shared colab page) never implies machine or agent access.

Three standing guarantees hold on every path. Unauthenticated protocol traffic gets one generic
refusal and learns no inventory. Every effect rechecks the persisted grant inside its write
transaction, so a revoke orders after an in-flight effect. The serve lease is inherited by
invocation children, so a restart cannot overlap an orphaned effect. Uncertainty or a timeout never
mints a new operation ID: recovery reads core by the same ID.

### Local message layer and threat model

The message layer owns signed envelopes, correlation, durable append/subscribe/ack semantics,
sessions, replay, trust grants, optional hold, uncertainty and audit. A binding moves those messages
and rejects unauthenticated traffic at its edge; HTTP status, a document ID or a WebSocket
connection never grants authority. Changing bindings must not change the signature, scope or
grant rules.

All listening and remote state belong to `extensions/tmt-remote`. The `transport::Transport`
driver port carries exact envelope/result bytes through `append`, `subscribe` and `ack`; it does
not execute core work or decide authority. The local `routes::Routes` driver receives the shared
`message::MessageService` from foreground composition. That service hands ordinary signed calls
to session admission and the existing operation/journal owners before returning its signed result
or an opaque closed refusal. Subscribe is a finite journal read; ack is the caller's explicit
checkpoint, never an implicit consequence of delivery or failure. No driver retries an uncertain
effect. Core never listens or stays resident.
Remote uses `$TMT_EXECUTABLE api` and documented ordinary JSON commands; it never opens core SQLite,
imports core behavior crates, calls host adapters or scrapes panes itself. The
[extension API](extension-api.md) owns core JSON resources, errors, limits, retention and
durable request/dispatch semantics.

Extensions are apps on remote. Colab is the first: it owns pages, Yjs state, epochs, its content
keys, page membership, renderer and bridge ledger, and consumes the
[extension channel API](#extension-channel-api). An extension does not ship its own door, device
sign-in or pairing.

This profile protects against unpaired clients, malicious pages/other origins reaching the door,
replay, scope expansion and accidental duplicate sends. Loopback, CORS and a route prefix are not
credentials. Same-user malware, a compromised browser/add-on, malicious selected executable and
compromised OS account are outside this profile. Non-extractability restricts key export; it is not
hardware isolation or protection from code that can invoke the key. `local-v1` does not encrypt
operation content. Browsers do not isolate cookies by port on loopback:
another local user's listener on `127.0.0.1` could receive the door session cookie when the owner's
browser requests it at a matching path. The cookie is scoped to the mount space under the machine's
unpredictable 80-bit route prefix (#1094, shortened in #1687), so such a listener must already know
the prefix. Local processes can read it directly from `POST /sdk/mount` or an active
`GET /sdk/pair-offer`, so it narrows only listeners that never query the door, not a local attacker
that does. Cross-origin web pages cannot read these Origin-gated responses or a redirect's
`Location`; the prefix is still not a credential. That cookie grants extension page and relay access only, until
stop, revocation or expiry of the last eligible session, never an operation or pairing action;
state-changing operations still need a fresh device signature.

### Bytes, IDs and the fixed M1 suite

Text is exact UTF-8, without normalization; reject unpaired Unicode surrogates in decoded strings
rather than replacing characters. `LP(x)` means four-byte unsigned big-endian byte length followed
by x. Lists are a four-byte count followed by their LP elements, in order. Integers in canonical
bytes use decimal ASCII, without sign/leading zeros; zero is `0`. Every specified concatenation ends
at its last field, with no separator or trailing newline. List order is bytewise ascending for
fields specified as sorted. Fingerprint bit indexes are most-significant-bit first.

JSON is UTF-8 without BOM, duplicate/unknown request members or non-finite numbers. JSON integer
fields are at most 2^53-1; sequences are decimal strings bounded by 2^64-1. Binary fields are
unpadded RFC 4648 base64url; reject invalid alphabet, padding, nonzero unused bits and incorrect
decoded lengths. Remote-generated UUIDs are canonical lowercase UUIDv4; referenced core identity
UUIDs are lowercase canonical hyphenated, non-nil UUIDs of any version or variant,
as the core public API accepts. Grant agent allowlists contain such core references.
Syntax validation does not establish identity existence or grant authority. Core request IDs
retain their `req_...` form. Clients tolerate additive response fields; incompatible required
fields or semantics need another protocol major. Unknown profiles/bindings fail closed.

The accepted [M1 crypto spike](https://github.com/wkh237/tmt/issues/597#issuecomment-5911199408)
selects the following fixed profile; there is no algorithm negotiation:

- **Ed25519:** ordinary signatures over canonical bytes, not Ed25519ph or a second whole-message
  prehash. Raw public keys are 32 bytes, signatures 64. Browser/SDK uses native WebCrypto; Chrome
  137 is the minimum. Probe actual key generation/sign/verify before pairing and fail clearly if
  unavailable.
- **Rust verification:** `ed25519-dalek = "=3.0.0"`, `VerifyingKey::from_bytes`, reject weak keys at
  enrollment, and `verify_strict` on every message. No `legacy_compatibility`, `hazmat` or batch
  verification. The spike records BSD-3-Clause/MSRV 1.85 and no independent audit covering this
  exact graph.
- **Hash/MAC:** SHA-256 and full 32-byte HMAC-SHA256. Native pins are `hmac = "=0.13.0"` and
  `sha2 = "=0.11.0"`, using constant-time `verify_slice`. WebCrypto uses HMAC with `hash:"SHA-256"`.
  No truncated tags or custom crypto. The spike records MIT/Apache-2.0/MSRV 1.85, not an
  exact-version audit.

Implementation must verify lockfile/platform/MSRV/advisory evidence. There is no WASM or
third-party JS signing library. Node conformance targets Node 24; browser persistence evidence
still requires actual MV3/IndexedDB tests.

### Device identity

A device is one key holder: a browser add-on, a browser page origin served by the Remote door,
or a CLI. Each device has exactly one Ed25519 device key, generated on the device. Extensions
never create a second owner-device identity.

A browser device generates `crypto.subtle.generateKey({name:"Ed25519"}, false, ["sign","verify"])`
and stores the private CryptoKey itself by IndexedDB structured clone in its own origin; it exports
only the public key. Never JSON-serialize, sync, export or transfer private material to page or
content scripts. Machine and CLI device keys use an OS-backed store or an owner-only 0600 key file
under remote's own subtree; no non-extractability/hardware claim is made for a software file. Use
OS CSPRNG/WebCrypto entropy, never a clock, UUID string or `Math.random` as key/code entropy. Fixed
seeds are test-only.

Device kinds are `addon` (exact installed `chrome-extension://<id>` origin), `browser` (the
door’s exact loopback origin) and `cli` (literal origin `cli`). Reject null, opaque and wildcard
origins. Origin is bound in enrollment and every envelope.
Signing never occurs in content scripts or in untrusted page content; an extension that renders
untrusted HTML does so in a sandboxed opaque-origin frame without access to device keys.

### Signed envelopes

Every paired message, including reads and controls, has this envelope:

```json
{
  "version": 1,
  "profile": "local-v1",
  "kind": "request",
  "id": "00000000-0000-4000-8000-000000000001",
  "correlationId": null,
  "machineId": "00000000-0000-4000-8000-000000000002",
  "windowId": "00000000-0000-4000-8000-000000000003",
  "clientId": "00000000-0000-4000-8000-000000000004",
  "sessionId": "00000000-0000-4000-8000-000000000005",
  "sequence": "1",
  "timestampMs": 1790770000000,
  "origin": "chrome-extension://example",
  "operation": "dispatch.create",
  "payload": "e30",
  "signature": "<base64url raw signature>"
}
```

Examples are illustrative, not valid credentials/vectors. `clientId` is the device ID. `windowId`
names the remote run that issued the session; it rotates on every start. `payload` is exact JSON
bytes encoded as base64url (`e30` is `{}`). Do not parse/reserialize the payload before hashing it.
Transport JSON formatting is not signed content. The decoded payload must pass its operation's
strict admission before effects.

Canonical signature input is the LP concatenation of: ASCII `tmt-message-v1`, decimal version,
profile, kind, id, correlationId (empty bytes when null), machineId, windowId, clientId, sessionId,
sequence, decimal timestampMs, origin, operation, and the **raw 32-byte SHA-256 of decoded
payload**. These fields bind logical operation, payload, audience and origin independently of
physical URL/method/document path. Unknown envelope fields are rejected. Moving the same envelope to
a different operation/path cannot reinterpret it; binding operation and signed operation must agree.

Kinds are `request`, `response` and `control`. Requests have null correlationId; responses correlate
to exactly one request/control ID. A response has its own UUID and the same client/machine audience;
the machine signs it with its pinned key. Response operation matches the correlated request/control
operation; its origin echoes the pinned client origin. Controls are `session.open`, `subscribe`, or
`ack`, with null correlationId. Application errors and held/accepted/final states are signed
response payloads, not HTTP states. Replies from agents remain core-owned; remote publishes their
correlated availability/results, never fabricates an agent signature.

Pairing is durable across session end, tab closure and serve restart until the owner removes the
device (or an explicit grant expiry is proved). The manual and automatic pairing pages first
try bounded session reopen with the stored identity. Success creates no grant or candidate:
manual entry shows `This browser is already paired.` and continues to `/remote/overview`, leaving the
manual offer and terminal untouched; automatic entry cancels its own fresh offer as before.
An absent record or a machine-signed revoked/expired grant permits new enrollment. A stored
machine-identity mismatch also permits the manual terminal-confirmed ceremony; the old record
is retained until the new grant commits. Automatic entry stops on mismatch and names the manual
`tmt remote pair` command. Unreadable storage, capacity and unconfirmed admission retain the stored
record and stop without enrolling. No replacement proof, envelope, receipt or grant-identity format is added.
Session limit/end and page-unavailable recovery never instruct a still-paired browser to pair again.

For a committed key, `session.open` is a signed control using `sessionId:"new"`, `sequence:"0"` and
payload `{clientNonce}` (random 128-bit lowercase hex). Its timestamp must be within 60 seconds of
machine time. Reusing that nonce within timestamp validity is refused. Return a machine-signed
response whose sessionId is the fresh session UUID and whose payload is
`{sessionId,serverTimeMs,grantRevision,expiresAtMs}`. `expiresAtMs` is the grant expiry, or null
when the grant has none; a session also ends when remote stops. Opening a session is silent and
never asks the owner to pair again. The client verifies the paired machine key before trusting it.
Each open adds an independent session for the device, bound to the same grant and revision;
opening never widens scope. The local per-device session limit defaults to off/unlimited.
Unlimited sessions remain bounded by the 60 s unattached expiry, 12 h idle expiry, signed rate-limited opens and the listener.
`tmt remote settings sessions-per-device <n>|off` sets a positive limit or disables it. An
absent `sessionsPerDevice` key in Remote's `settings.json` means unlimited; explicit null (`off`) means
unlimited. Both plain settings and JSON show the limit and its source (`default` or
`settings.json`); JSON uses null for unlimited. Serve reads the setting on each open, with no
restart. A settings file that cannot be read uses the unlimited default here, and it
[turns Remote off](#remote-on-and-off). The active limit ends the least
recently used sessions of that device until the new session fits; other devices are unaffected.
The session table is keyed by sessionId with clientId indexed. Migration preserves grants and
maps each former single-session row, including its counters, to one entry. Persisted rows never
restore live authority across a serve restart.

Normal messages also require a timestamp within 60 seconds of machine time. Normal client
sequences start at 1 and increase by exactly one, independently for each session. The signed
canonical envelope binds sessionId and its sequence together: changing sessionId invalidates the
signature, and an envelope signed for one session cannot be accepted in another. One request is
in flight per session. Under remote's authority lock, verify signature, audience, origin, live
grant, timestamp, scope and expected sequence; consume the sequence durably before any effect.
Concurrent duplicates have one winner. Invalid signatures do not advance it. A consumed sequence
stays consumed even if downstream work fails. Stale, replayed or reordered messages cause no
effect. Machine responses have an independent increasing session sequence starting at 1; clients
reject non-increasing live response sequences. The SDK serializes controls and requests; use
waitMs:0 when interactive work is queued, so a long-poll does not race a send. After a lost
response on a still-live session, the SDK may resynchronize before its next call with at most
two scope-free read-only `capabilities` probes: the next client sequence, then the unresolved
current sequence only after a verified `REMOTE_REPLAY` refusal. Each probe is newly signed;
never replay a captured envelope or send during recovery. If both probes are refused, the
session is unusable and recovery requires a new signed session and ID-based receipt recovery. A
lost recovery response also ends sequence recovery; never make a third guess. A retried logical
request gets a fresh response envelope around its original receipt payload, correlated to the
retry ID in the current session. The log cursor governs historical ordering, not a reused
live-session counter. On reconnect, old signed log entries are accepted only as historical data
for the subscribed audience, never as a fresh command; the new signed subscribe response binds
their ordered IDs/digests and cursor to the current control ID/session.

Lost sequence state may use the bounded read-only recovery above while the session is still
live. Lost session state or exhausted sequence recovery requires a new signed session and
ID-based receipt recovery. It never permits a captured-envelope replay or automatic new send.
Expiry/revoke/stop is checked again at the effect fence. Bindings cannot waive those checks
because an edge previously accepted a signature.

A `browser` device on the door's own origin may instead hold a door session: after one signed
`session.open` over the door, remote sets a 256-bit random token as an HttpOnly, SameSite=Strict
cookie scoped to `Path=/r/<prefix>/x/`, the mount space (Secure on HTTPS), stores only its
SHA-256 and binds it to the device, grant revision and remote run. Browsers cannot set
authorization headers on WebSocket construction, so credential tokens never move into query
strings. Tabs share one browser cookie (the most recently issued token); Remote retains every
live session's own token and at most one latest-token alias per device. When its carrier ends,
the latest token follows a surviving same-device session with a live grant, exact current
revision and unexpired lifetime: attached first, then most recently active, then session ID.
If no session qualifies, Remote deletes every device mapping. Issuing the next cookie retires
the previous alias;
a request carrying that superseded alias during the brief in-flight window may fail.
The cookie scopes the device context, while signed messages and
transports belong to individual sessions. The cookie is a carrier for the same authenticated
device context, not a second credential model: every request and upgrade rechecks grant,
revocation and expiry, and a state-changing operation still needs a fresh device signature over
its exact intent. Door sessions live only in the running remote and do not survive restart.
Revocation, grant expiry/revision change and stop end all device sessions and tokens.
`limits::SESSION_IDLE` is 12 hours without activity while a session has a live transport;
`limits::SESSION_UNATTACHED_IDLE` is a 60-second inactivity grace for every session without
a live transport, including one that previously attached. Last-transport close starts fresh
grace; traffic and authenticated requests count as activity. Reattaching within the grace
resumes the same session. Detached sessions still count against the per-device cap until expiry.
At the cap, an open evicts only the device's most idle session without a live transport;
an attached session is never a capacity victim. If no detached session can make room, the
fresh signed open receives `REMOTE_SESSION_LIMIT` with the active positive `limit` and
same-origin `settingsUrl`. Close another page or change the owner-configured session limit;
capacity is not transient connection health and does not widen itself. The default is off/unlimited.
A rejected fresh open uses the existing machine-signed correlated response envelope with
`sessionId:"new"` and response sequence `1`, and allocates no Session, cookie or durable
sequence row. The fresh nonce is remembered within the existing bounded replay window;
unauthenticated or replayed controls still receive the opaque 404. The SDK verifies the
signature, correlation and rejected-open envelope before exposing `RefusalError` and its
signed limit/settings action. A fresh `session.open` with a valid stored-key signature,
current window/timestamp/origin and nonce can also prove only its own retained grant:
disabled yields `REMOTE_DEVICE_REVOKED` (even if expired), otherwise expiry yields
`REMOTE_GRANT_EXPIRED`. Stored policy/key validity and current identity are rechecked before
disclosure. Terminal replies reserve the nonce and charge the authenticated Call budget,
but allocate no Session, cookie, journal or operation. Unknown/wrong-key, malformed,
stale/replayed, budget-exhausted and deleted/corrupt identities stay opaque 404; ordinary
operations still require a live grant and never use this proof seam. No tombstones or
migration are added. After restart only a new current-window open can obtain this proof;
a same-key re-pair has a new identity and inherits no terminal result.
Maintenance runs even without new requests: the door's existing 100 ms event loop runs session maintenance at most once per
`limits::SESSION_MAINTENANCE_INTERVAL` (one second). Request paths still check session expiry
themselves. Explicit end, revoke, grant expiry/revision change, eviction and stop remain immediate.
Maintenance prunes only
expired end notices from the persisted session rows. The two entries keep their live sessions in one store, so neither
removes a row of the other; the rows of an earlier run go when Remote starts.

The SDK's `transportUrl(session, mountedWebSocketUrl)` adds exactly `?tmt-session=<sessionId>`
to a mounted WebSocket URL. This value is a non-secret identifier, never a credential: Remote
requires a live cookie, checks that the identified live session belongs to that cookie's device
and current revision, and otherwise returns the generic 404 before forwarding. Only upgrade requests may carry it;
ordinary page URLs cannot carry it and it must never enter browser navigation/history. Remote
strips it before forwarding to the extension, never logs it and never places it in Location or
Referer. The SDK requires the door-matching WebSocket scheme (http → ws, https → wss) on the
current door's mount space, without other query parameters or fragments. Existing tunnels
without the parameter attach to the cookie's deterministic live carrier. An explicit identifier
remains pinned to that exact session and never follows a replacement.

Opening another session leaves existing sessions and tunnels live. The last upgraded transport
closing (including tab close or a dropped transport while backgrounded/asleep) starts the
session's reattach grace; other tabs stay live. A failed upgrade is not an established transport.
Ending closes remaining tunnels while held work survives the session end, bound to the device grant. Only stop, revoke,
and grant expiry/revision change cancel held work. Dispatching and uncertain work retain their
original operation IDs, frozen intent and recovery behavior. A limit eviction uses
`REMOTE_SESSION_EVICTED` with the active positive `limit` and optional `settingsUrl`; the door
omits the URL until #1769 adds the Remote settings page. The SDK exposes `RefusalError.limit`
and optional `settingsUrl`, also on send/operation refused states. Absent/null URLs mean
command-only guidance; when present, Colab shows the settings link plus `tmt remote settings
sessions-per-device <n>`. The SDK normalizes the URL and requires the door's origin. Session
idle expiry uses `REMOTE_SESSION_ENDED`. After verifying the device signature and current
grant, Remote can sign the distinct end reason for `limits::SESSION_END_NOTICE` (60 seconds);
afterward admission is the generic 404, also exposed by the SDK as `REMOTE_SESSION_ENDED`.
A real grant revision change uses `REMOTE_GRANT_CHANGED`; orderly serve shutdown uses
`REMOTE_SERVE_STOPPED`. Both close attached transports; the close itself carries no signed reason.
A still-reachable originating run can answer a verified request with its stored notice within the
same 60-second bound. A restarted run never answers the previous run's notice. An unreachable run,
expired notice, generic 404 or legacy `REMOTE_CLOSED` is unconfirmed, never proof of revocation.
Neither new code proves an effect was refused: retain its original identity and observe it after
re-admission without resending. Old SDK bundles treat these unknown signed codes as unconfirmed.
The served SDK's `reopenSession(previous, {retry:"bounded", signal})` performs only re-admission:
one coalesced series per previous verified Session, at most four opens within 20 seconds, each
attempt bounded to four seconds, with 250/500/1000 ms delays plus bounded jitter. The calling
connection owner controls cancellation, retrying another series and reattaching; the SDK owns no
second connection state machine. Same machine, origin, device identity and key pins are required;
no key, pairing or uncertain effect is recreated. Typed exhaustion is `unreachable`, `unconfirmed`
or `transient`. A verified session-limit refusal returns non-terminal `capacity`, is not
retried inside the series, and carries the verified `RefusalError` as `cause` with its limit
and optional settings action; identity/pin mismatch is `mismatch`, absent pairing is `unpaired`,
and unreadable storage is not absence. Verified fresh-open authority refusals return terminal
`revoked` or `expired`, detail `admission-refused`, with the verified `RefusalError` as `cause`;
neither is retried inside the series. The connection owner surfaces re-pair. An opaque 404
or unverifiable/unknown signed answer stays unconfirmed, never proof of revocation or expiry.
Cancellation cannot publish a Session. Previous SDK bundles leave an unknown expired code
unconfirmed, retaining any original operation ID.
An uncertain effect retains its original ID and is observed after admission, never resent.
Reopening is silent: the page sends another signed `session.open` from its stored device key,
with no owner step or new pairing. The caller reattaches its transport using the new session; no
send is retried.

### Durable log: append, subscribe and ack

Each paired client sees one machine-owned ordered stream of its admitted effect receipts and
correlated state notifications. Another client's IDs/cursors disclose nothing. The log is a remote
delivery journal over core resources, not a second conversation database or core attention queue.
Remote retains bounded held/uncertain payloads and immutable operation/request references; core
alone owns conversation history and retained finals. Final notifications can reference a core
request; `result` retrieves its current retained body through the public API. No permanent
final-body copy or new retention lease is created in remote.

`append(requestEnvelope)` authenticates every request. Effectful requests adopt the logical intent
and store its ID, client
ownership and frozen payload/digest atomically before returning acceptance. Under a hold-mode grant
this appends a held record and signed `held` response only; it does not call core. Receipts
distinguish journal acceptance, core acceptance, wake outcome and agent final. Failure before
durable adoption is a refusal, not a silent queue. Failure after adoption is recovered by ID; a
missing transport response is not proof that append failed.

Idempotency compares `(clientId,id)` and logical intent (operation and exact payload bytes). An
explicit retry uses a fresh signed envelope/sequence with the **same request ID and intent**.
Signature/session/time may change; logical intent may not. It returns the original receipt without a
new log entry or core effect. A cross-client collision or changed intent refuses. For
dispatch.create, envelope id equals input.operationId, the UI-frozen core operation UUID; the SDK
must not allocate a replacement ID. Other requests get fresh IDs. SDK persists the dispatch ID,
intent and exact serialized payload bytes before append. Identical request IDs do not guarantee
exactly-once agent processing, only the bounded journal/core dispatch behavior.

`subscribe(controlEnvelope)` takes payload `{cursor,limit,waitMs}`. Cursor is null initially or a
server-issued opaque token, scoped to client, machine and stream incarnation; never parse, order,
increment or transfer it. Limit is 1–50; waitMs is 0–25000. Catch up from the cursor, then wait
until one new entry or the bounded deadline. Return a signed response with ordered entries,
`nextCursor`, `reason:"changed"|"timeout"` and `hasMore:boolean`. Entries are `{cursor,envelope}`;
cursor is the position after that entry, and envelope is a machine-signed response/notification
correlated to the adopted request. Subscribers receive metadata and state, not duplicate client
payloads. The signed batch payload binds their exact bytes/order. Set nextCursor to the last
returned entry cursor, or to the input cursor on timeout; initially an empty stream returns its
beginning cursor. The fixed observational operations (`capabilities`, `agents.list`, `identities.status`,
`check`, `requests.show`, `result`, `dispatch.show`, `operation.show`, `remote.settings.show`,
`remote.devices.list`, `remote.members.list`, `remote.members.machines`, `remote.members.summary`,
`remote.management.operation`) return live signed results without adopting
the read ID, observed-read metadata or new ownership rows. `operation.show` is recovery observation:
stable or still-unresolved originals are pure reads; a definitive outcome learned for an unresolved
caller-owned original settles that original once, with its notification attributed to the observing
session. It never sends. A lost read reply requires a new signed
request, not journal recovery. Signature, freshness, session, scope, sequence and call-budget
fences still apply. Read-only Core observations revalidate the session and persisted grant before
and after the Core call, without holding the live-session or Store fence across that call.
Authority loss or session closure during the call refuses the result; recovery settlement still
uses its existing durable fence. State-changing Core effects retain their effect/revocation fence.
Response entries contain effect state/receipt references
rather than full final bodies. Release frozen payloads after confirmed core acceptance/cancellation;
keep only intent digests, ownership and immutable core references, without duplicate permanent
prompt history. After the initial beginning cursor is issued, a timeout has empty entries and an
unchanged nextCursor. Cursor expiry returns `REMOTE_CURSOR_EXPIRED`; recover with own operation
IDs/fresh snapshot, never resend work. Sessions change without deleting durable stream state. Core
`changes.cursor` is not exposed as this cursor.

`ack(controlEnvelope)` takes `{cursor}` and acknowledges only the successfully observed
client-stream prefix. It is monotonic/idempotent and cannot acknowledge another client's cursor. It
is a delivery checkpoint, not core X acknowledgment, task success, cancellation, deletion or
retention renewal. Controls and their responses do not create entries requiring another ack,
avoiding ack loops. No implicit acknowledgment on subscribe/read. Enforce ack at or before the last
successfully subscribed position; a client cannot skip unseen entries. Bound retained journal
entries to 24 hours and 1000 entries/client; acked prefixes may be compacted earlier. A full stream
drops its oldest entries to hold a new one and never refuses work or a read for entry capacity; a
cursor behind the dropped position returns `REMOTE_CURSOR_EXPIRED`, so recover with own operation
IDs. Expired journal metadata can require fresh own-state recovery; it does not alter core
prompt/final retention. Separate bounded operation/request ownership records survive journal
eviction for 30 days after their last state change. Limit these to 1000 operations/client. To admit
a new operation, drop records left by reads, finished records (accepted, cancelled, refused) past
that horizon and, over the limit, the oldest finished records. Held, dispatching and uncertain
records are live work: never evict one to admit another, and refuse new adoption only when every
record is live or the frozen-byte caps are reached. A send under a dropped ID is a new adoption
that asks core for that operation ID before it creates anything. After this recovery horizon, or
once dropped, an owned read returns REMOTE_STATE_UNAVAILABLE, never permission to resend.
Revoked/expired grants cannot use these records to regain access.

### Pairing

Pairing authorizes one local device. Only the owner-only native control path opens offers;
a browser cannot initiate or extend one. Manual pairing and native automatic opens share one
in-memory offer, enrollment MAC/possession proof, machine receipt and default read-only grant.
The descriptor carries profile/binding, machine/window/offer UUIDs, address and a random 128-bit
server challenge (32 lowercase hex characters). No private key is included in a URL, DOM or log.

#### Native automatic opens

`tmt remote open [short-target]` opens the local door (default `/remote/`). `open` and `pair`
start Remote in the background if it is not running, with the loopback entry only, and say so on
standard error. If Remote is turned off, they refuse. `launch` never starts it. Targets are the
[web app routes](#public-browser-routes), their legacy `/colab` aliases, `/p/<id>` or `/read/<id>`; query/fragment,
protocol/mount paths and external redirects refuse. Human output contains only the canonical
origin plus short target. `--json` alone returns the versioned result without opening. For this
Remote page opener, explicit `--open` overrides that JSON suppression; `--no-open` always wins.
The returned `opened` value reports the actual platform-opener outcome, not the requested flag.
Other flags/settings/environment checks use the shared opener policy below.

The extension-only `tmt remote launch <short-target>` seam is hidden from help, takes the same
short target and `--open`/`--no-open`, accepts no `--json`, and always emits JSON. Its machine output
does not itself suppress opening; an extension passes `--no-open` when its own flags/JSON/agent
policy suppresses it. The shared CI/agent/display/SSH/open-setting checks still apply unless
`--open` explicitly overrides them; a piped machine result alone is not a suppression reason.
No platform opener means no offer. Success is exactly
`{version:1,link,opened,state}`: `link` is the canonical short URL, `opened` is boolean, and `state`
is `opened`, `skipped`, `no-opener` or `failed`. Command failures use `{version:1,error:{code,message}}`
and a nonzero exit; usage/unknown-command errors remain ordinary CLI usage errors. A consumer
recognizes an unsupported command as version skew and falls back to its existing opener plus
user-only pairing hint, never a guessed launch URL. Colab passes no code or private state and adds
no Remote crate dependency; its caller integration belongs to #3868. Opener injection remains
available to tests without launching a host browser.

With no active manual offer, each actual native launch opens a fresh **60 s**, first-use-only offer.
It replaces only a previous automatic offer. If control refuses with `REMOTE_PAIRING_BUSY`, the
opener instead launches the canonical plain short link once, reporting the existing `opened` or
`failed` state. It neither replaces nor cancels the manual offer, even if the opener fails. An
unpaired browser reaches its ordinary not-paired entry and receives no grant; a paired browser
keeps its ordinary access. Other preparation errors do not trigger a plain-open fallback.
For an automatic offer, the private launch argument is `http://127.0.0.1:PORT/remote/pair#auto=CODE`; it never reaches public CLI output,
errors, JSON, extension callers or logs. The public descriptor adds only `automatic:true` and the
validated `target`, not the code. One hashed synchronous inline script captures the fragment and
replaces history before imports, styles or any subrequest. A fragment change in an existing
`/remote/pair` document repeats capture/erasure and cancels its previous attempt; CSP adds only that exact script hash,
with `no-referrer`, `no-store`, exact Host/Origin and frame protection unchanged. Continuation
replaces the same tab with the validated short target. No preflight or second browser launch.

An unpaired browser creates a non-extractable key and uses the existing enrollment proof. The
first valid browser submission atomically creates exactly the four read scopes, with no sending,
settings designation, policy choice or terminal confirmation. The code is erased immediately;
**even an exact automatic replay refuses**, with no lost-response enrollment retry. The page
plainly refuses a used/cancelled/expired link and directs the owner to reopen from the machine,
using the page's own open command when known, otherwise `tmt remote open`. Transport/storage/proof
failures add `tmt remote pair` as the fallback. Commands render as code. Every
auto-confirmed device remains visible in `devices` with `issuedAtMs` and exact `origin`; serve
logs that device ID, time and origin, never the code.

A stored browser first proves its existing signed session/machine pin, then cancels rather than
enrolling again. Cancellation uses the same enrollment fields/HMAC plus `cancel:true`, with a
signature over LP(`tmt-device-pair-cancel-v1`) || LP(enrollmentBytes) || LP(raw HMAC), distinct from
enrollment possession. It requires the exact Origin, current auto offer/code and a live paired
browser key; it returns 204 and erases the offer. Unknown, cancelled, expired or already used
offers return the same generic 404. A paired-browser cancellation never widens or creates a grant.
Expiry is the fallback for an unused offer; opener failure requests exact-offer cancellation;
stop/process exit erases it. No auto-offer persistence or detached retry job exists.

**Local-attacker boundary.** The launch URL can be read from argv by the same user on macOS;
on Linux without `hidepid`, other local users on the same host can read `/proc/<pid>/cmdline`,
and a newly launched browser can retain its URL argument. The code is useful only until first use
or 60 s: first use wins, including a local attacker who wins that race. This is not protection
against same-user malware, root, browser extensions or OS/browser crash/history capture before
script execution. `replaceState` removes the normal browser entry after execution, not every
possible forensic copy. The owned 0700 state directory/0600 control socket do not hide argv.
Cross-origin web pages cannot obtain/use the code; no code enters request URLs, Referer, TMT
output or TMT logs. A failed/missing first script grants no access.

#### Manual pairing

`tmt remote pair` keeps the explicit terminal ceremony. Replacing a manual offer explicitly
cancels the previous offer. The terminal prints the browser pairing link and the code for add-on
and CLI devices. Its link is `http://127.0.0.1:PORT/remote/pair#CODE`, with 26 ungrouped base32
characters. The same synchronous bootstrap erases the fragment before any subrequest and fetches
only the public current descriptor from `GET /sdk/pair-offer`.

The manual command always prints its pairing link. Browser opening defaults to on and uses Remote's own
`settings.json` `open` boolean (`tmt remote settings open on|off`). `--open` overrides the setting
and terminal, CI, agent and SSH/display checks. Only `--no-open`, `--json` and a missing platform opener
suppress an explicit open. Without `--open`, no stdout TTY, CI, a nonempty `TMT_AGENT` (agent-run command), SSH without a display and Linux
without a display (except WSL) suppress opening. Opener failures warn without ending pairing.
Owner confirmation still requires an interactive terminal or `--json`.

The code is **16 random bytes**, displayed as 26 uppercase RFC 4648 base32 characters grouped for
**copy/paste**, one use, ten-minute manual expiry (60 s for automatic offers). Decode after removing ASCII spaces/hyphens only,
rejecting invalid alphabet/nonzero unused bits. It is not a short numeric/word password: an observed
known-message HMAC allows offline guesses, and three attempts/expiry do not prevent that attack. The
high entropy is mandatory; do not describe this scheme as PAKE.

The device proposes its public key, kind, exact origin, proposed name and a random 128-bit
clientNonce. It does not propose agents, scopes, mode or expiry; manual owner confirmation sets
them, while automatic confirmation selects only the read-only default.
Names are 1–64 nonblank UTF-8 bytes without controls; origin is at most 128 bytes.

Enrollment bytes are LP(`tmt-device-pair-v1`), LP(profile), LP(machineId), LP(windowId),
LP(offerId), LP(decoded serverChallenge), LP(decoded clientNonce), LP(kind), LP(origin), LP(name)
and LP(raw public key). Submit those fields plus full base64url HMAC-SHA256(codeBytes,
enrollmentBytes), and an Ed25519 signature over LP(`tmt-device-pair-possession-v1`) ||
LP(enrollmentBytes) || LP(raw HMAC). Machine checks proof in constant time, strict key/possession
signature and live offer/challenge before pinning the candidate. The pair request may wait for
local confirmation only until the offer deadline; identical pending candidates coalesce, while a
competing candidate cannot replace the pinned one. Enrollment is the only unpaired message form; it
authorizes no core work.

In manual pairing, both sides show four words derived from SHA-256(LP(`tmt-local-key-fingerprint-v1`) || LP(raw public
key)): take the first 44 bits as four successive unsigned 11-bit indexes into the fixed English
BIP-39 2048-word list, in list order. Use the
[BIP-39 English list](https://github.com/bitcoin/bips/blob/master/bip-0039/english.txt); pin its
revision, bytes/digest and examples in the fixture slice. This is comparison text, not a recovery
mnemonic. The terminal shows kind, full origin, proposed name and the words, then asks the owner
to confirm the word match. New pairings default to read only with no expiry. Without `--talk`, a separate
sending choice follows a confirmed match and defaults to no; `--talk` shows the sending grant before
word confirmation and skips that second prompt. Bare JSON confirmation is read only. Owner-side
`--agents` and `--hold` require `--talk` and narrow its agent allowlist and sending mode. The final name
and expiry are chosen only through owner flags: `--name <text>` and
`--expires <duration|never>` (default `never`). Duration is a positive decimal integer without leading zeros, followed
by `s`, `m`, `h` or `d` (for example `1h`, `7d`), with checked arithmetic inside the existing
JavaScript-safe timestamp bound. Names use the existing 1–64-byte nonblank, control-free rule.
There are no new prompts: terminal and `--json` use these same flags. The existing private offer
marker is `ownerPolicyVersion:2`; the CLI refuses an older running serve with
`REMOTE_SERVE_OUTDATED` before exposing its offer, since version 1 cannot honor name/expiry.
When the candidate is shown,
the CLI resolves the duration to one absolute `expiresAtMs`; confirmation shows the chosen name
and lifetime, and JSON candidate/paired events echo the final `name` and `expiresAtMs` (null for
never). A name override also keeps `proposedName` in the candidate event. Issuance rechecks that
the deadline is still future and atomically signs/persists the exact name and expiry in the existing
grant/receipt. An expired choice refuses without a grant. Existing next-read/send grant checks
end access at expiry; no new timer, renewal or expiry mechanism is introduced. Automatic pairing
and omitted flags retain the proposed name and no expiry. Enrollment cannot request sending authority.

Enrollment JSON names are `profile`, `machineId`, `windowId`, `offerId`, `serverChallenge`,
`clientNonce`, `kind`, `origin`, `name`, `publicKey`, `mac` and `signature`; binary keys/proofs use
base64url, challenge/clientNonce use 32 lowercase hex characters. Reject unknown fields except the automatic cancellation form above.

After confirmation, atomically create one grant and consume the offer. Receipt JSON is
`{grant,machinePublicKey}` with the grant fields defined below. The response carries base64url
exact `receipt` bytes and `serverProof`. Define
`K_response = HMAC-SHA256(codeBytes, LP("tmt-device-pair-response-key-v1") || LP(enrollmentBytes))`.
`serverProof` is the full HMAC-SHA256(K_response, LP("tmt-device-pair-response-v1") || LP(exact
receipt JSON bytes)). The device derives this key and verifies the proof before pinning the machine
key or accepting the grant; it verifies matching machine/profile/device key/kind/origin and a
well-formed grant. For manual offers only, exact candidate retry is idempotent until the original offer deadline; preserve
only K_response, the candidate digest/proofs and exact receipt for that bounded lost-response
recovery. Verify matching candidate and possession on retry; never accept K_response as a reusable
enrollment token. Raw code is erased after confirmation; no grant exists before manual owner confirmation or
first valid submission to an owner-opened automatic offer.
Delete the recovery key at the original deadline. Three failed code MACs across admitted enrollment
and automatic-cancellation candidates share one offer limit; signature or live-key refusal alone
is not a code guess. This limit, expiry, owner refusal/no confirmation, stop or process exit
cancels pending pairing and erases its secret. No
grant or device private key is stored for a failed/cancelled offer; sanitized audit may record
failure only.

Lost key, changed add-on origin, revocation or expiry requires pairing again. No P-256 downgrade,
export-based backup, automatic key replacement, passkey renewal or remote grant extension.

### Members and machine associations

Remote stores people in the existing lease-owned `remote.db`, alongside individual
grants. `members(remote_id, member_id, role, display_name, sending_enabled, revision,
created_at_ms, revoked_at_ms)` has primary key `(remote_id, member_id)`;
`member_machines(remote_id, client_id, member_id, associated_at_ms)` has primary key
`(remote_id, client_id)` and foreign keys to that member and `grants.client_id`.
New IDs are canonical UUIDs; migration preserves each legacy `client_id` verbatim as its `member_id`.
`remote_id` is the verified native machine UUID, never an
alias, project name or provider uid. Role is exactly `owner|user`, sending is a
boolean, and effective policy changes advance the member revision.

Migration creates exactly one member per existing grant with `member_id=client_id`,
preserving names, sending state and all grant fields, native pins, receipts and
session counters. For a migrated disabled grant, `revokedAtMs` is initialized from
that grant's `issuedAtMs`: it is an approximate legacy baseline, not a recorded
revocation event time. Only the exact existing key-bound local browser designation
establishes an owner role; browser kind, names, emails and provider uids cannot do
so. Local machine owner authority remains the bootstrap. A role alone never
substitutes for current signed designation/grant authority.

The trusted confirmation path atomically stores the proved grant and its member. Replacing a
disabled grant requires a new confirmed ceremony. The replacement advances the grant revision
and creates a fresh member. Old member, session and receipt identities remain recorded and
cannot authorize the new pairing. Expiry alone does not authorize replacement.

Attaching another verified
machine is an explicit local owner or currently designated-owner-browser operation naming the target member,
candidate grant and their expected revisions. The IMMEDIATE writer transaction
rechecks local Remote identity, liveness and both revisions, and reserves its
immutable original outcome in the existing bounded management receipt journal.
Same-ID/different-intent refuses; an exact retry returns its original outcome
within the existing recovery window, without reapplying an association. Expired
outcomes retain reserved identity. Empty source members remain tombstones.
Association never widens scopes/agent allowlists, removes expiry, or clears hold;
a target with sending off removes talk from the candidate before associating it.

Sending-off removes talk on every associated grant and fences old talk-capable sessions and new
sends. Member revoke fences all associated grants and sessions in the same Store transaction.
New associations honor current member policy; individual grants remain narrower execution fences.

Each operation captures the client's current `member_id` when adopted. Effect
eligibility, original-ID adoption/recovery and owned history require that captured
member to equal the client's current association. The additive `operation_members`
migration appends a nullable operation column and backfills from existing machine
associations; unmapped rows remain fenced. Sending/policy revisions within the same
member preserve operation recovery. Re-pairing as a new member does not: old
uncertain/dispatching outcomes remain recorded unchanged and cannot be released,
observed or re-adopted by that new member.

The shared member roster/policy service and browser device management consume these
Store identities and writers; the signed management protocol is specified below. Member-wide
sending changes reuse post-commit session cleanup; machine-specific removal retains its grant semantics.

### Local members commands

`tmt remote members [--json] [--cursor <cursor>] [--limit <1-50>]` reads the local
person roster; `members machines <member-id|unique-name>` reads one bounded machine page.
Stable member IDs take precedence over exact display names; duplicate names refuse with
`REMOTE_MEMBER_AMBIGUOUS`. A machine operation requires an exact client ID. Names never
confer authority.

Person actions are `members rename <member-id|unique-name> <name>`,
`members sending <member-id|unique-name> on|off`, and
`members revoke <member-id|unique-name>`. Each accepts `--member-revision <revision>`.
Without it, a rerun resolves the current revision, which is still fenced at the effect; an
explicit stale revision refuses.
Exact-machine actions are `members rename-machine <client-id> <name>`,
`members remove-machine <client-id>`, `members designate <client-id>` and
`members undesignate`; these additionally accept `--grant-revision <revision>`.
Removal affects only that machine; its person becomes a tombstone only after the last
non-disabled machine is removed. Person rename and machine rename are separate.
Sending preserves recipient scopes, expiry, explicit hold and narrower per-machine policy.
Expired/revoked rows remain observable without becoming live authority. Designation still
requires a live local browser with the exact current/remembered door origin and key.

Terminal mutations use the owner-only private control socket while serving, or the
exclusive serve lease while stopped. One IMMEDIATE transaction rechecks the local Remote,
member association and captured member revision; machine effects also recheck grant revision,
and undesignate rechecks the captured designation. A conflict returns `REMOTE_MEMBER_CONFLICT`
without a write. Same-state rename/sending is committed no-change; already-revoked removal
reports no change. Sessions end after commit and Store release. Without a live observation
owner, activity is unknown.

This terminal path has no local-owner journal, original-ID recovery or schema migration;
`management_receipts` stays browser-only and historical bytes/IDs stay unchanged. After an
interrupted or unverifiable answer (`REMOTE_MEMBER_UNCONFIRMED`), re-read `members` and its
machine page before explicitly rerunning with the newly observed revisions. The command
never resends or falls back to another writer after a live request. Stale-revision reruns refuse.
The legacy `tmt remote devices` command is removed without an alias. Device management uses
`members` and its revision-fenced person and exact-machine actions. Browser `remote.devices.*`
operations and immutable receipts keep their existing shapes.

### Trust grants and remote lifecycle

Owner-local `members sending` and `members revoke` select a stable member ID or unique name;
`members remove-machine` requires an exact client ID. The local members contract above owns
selection, captured revision checks and effect ordering. Names never grant authority.

A grant makes one device a trusted source on one machine. Grant JSON names are `clientId`,
`machineId`, `profile`, `publicKey`, `kind`, `origin`, `name`, `agents`, `scopes`, `mode`,
`issuedAtMs`, `expiresAtMs`, `revision` and `disabled`. `agents` is the string `"all"` (every
current and future owner-local agent, the default) or a sorted unique list of at most 256 core
identity UUIDs. `mode` is `direct` (default) or `hold`. `expiresAtMs` is null (default, no expiry)
or the time limit the owner chose at pairing. `revision` is a positive integer; `disabled` is
false on issue. Names are presentation only; rename preserves UUID authority, and a retired
identity's same-name replacement inherits nothing. After pairing, authority may only be narrowed
or revoked, except an explicit local-owner or designated-browser talk toggle may add or remove
only `talk`, preserving the agent allowlist, mode, expiry and every other scope; designation alone
widens nothing.

Supported scopes are `agents.read`, `status.read`, `check.read`, `talk` and `results.read`. New
pairings default to the four read scopes; sending requires explicit owner confirmation or `--talk`.
Existing grant fields remain unchanged during member migration, with no automatic narrowing. Future core capabilities
do not silently become remotely callable; a new scope needs a revision of this contract.

`tmt remote serve` with human output starts a detached owner-device door; the modes, handoff and
stop semantics are the shared lifecycle in
[extension-serve-v1](extension-serve-v1.md). Foreground runs until Ctrl-C,
SIGTERM or `tmt remote stop`; accepted background serving has no idle or hard deadline.
Without `--port`, serve reuses its last successfully bound
IPv4-loopback port; on first use it selects an unused port. If the remembered port is busy, serve
refuses with `REMOTE_PORT_BUSY`, names the port, tells the owner to stop the process using it to
retain browser pairing, and offers `--port <n>` to choose a new origin explicitly. Human output is
an `error:` line and a separate `hint:` line; `--json` joins them as `error.message`.
`--port 0` explicitly selects a random unused port; an explicit nonzero busy port refuses without
fallback. The actual bound port is remembered for the next run, including after an explicit
selection. Human startup output puts the full door URL on its own line with no trailing punctuation.
Remote's side of the shared handoff: the launcher performs no core discovery or state
initialization, and Ready follows lease, listener, control and event admission with HTTP serving
starting only after Accept. The bounds are `limits::SERVE_STARTUP` (one absolute admission deadline),
`limits::SERVE_RECORD_BYTES` (one private record) and `limits::STOP_WAIT` (the launcher's cleanup
wait). The background worker admits and clears one private `remote/serve-error.json` only after
acquiring Serving, before runtime publication, and records fixed sanitized
version/phase/code/message on ordinary failure; it closes the file before releasing Serving. Duplicate
starts cannot clear it. Foreground preserves terminal errors and need not
create it. `status`/`stop` remain authoritative; run `serve --foreground` for terminal
troubleshooting. Launcher departure after handoff preserves held work; actual stop/restart cancels
pending holds through Approval. Frozen dispatching/unknown operation IDs remain recoverable and are
never resent. Lost output after Accept reports `REMOTE_READY_OUTPUT`; inspect `status` and use
`stop` before starting again.

Remote schema 6 replaces each existing 32-hex-character prefix once with 16 lowercase RFC 4648
base32 characters (`a-z2-7`, 80 random bits), then keeps it stable. Old links and cookie paths
stop working. Machine IDs, keys, origin-bound pairings, grants and the remembered port survive;
browsers reopen their sessions under the current path without pairing again. An origin change
requires browser pairing at the new origin. Neither address nor route prefix is a credential.
Shutdown closes the door and cancels pending pairing and held operations. Held work survives
transport close, session idle expiry and eviction. After approval, any later session of the same
device can recover the result by operation ID. The existing per-device hold bound
(`budgets::HELDS`, 16) still applies, so held work cannot pile up past it when sessions end. The
approve prompt is unchanged: the owner is not told which tab. Approval publishes machine-signed
metadata to the device's shared journal even when no session is live; its cursor orders
historical envelopes, which do not open sessions. Revoke disables a device before
acknowledgment. No request/effect not yet fenced may succeed afterward. Already committed core
work is not undone; report it accurately. Restart issues a new window and session namespace;
grants survive. Unconfirmed held work is cancelled; dispatching/uncertain work recovers its
original operation, never becomes falsely unsent.

#### Remote settings browser authority

**[#1769](https://github.com/tmt-ninja/tmt/issues/1769) implementation: native/SDK and the shared-presentation settings page.** This section owns authority; the fixed management protocol
below specifies the native/SDK implementation. The local CLI remains the scripting management path.

A paired channel owner-device is not automatically a settings administrator. Loopback, Host,
Origin, a route prefix, door cookie, display name or client-supplied owner flag cannot establish
administrative authority. A page or package cannot choose this policy, and Colab's device context
and content membership remain unchanged.

The machine owner may designate one already-paired `browser` device on the door's own origin,
using an optional choice inside the existing owner-only terminal pairing confirmation or later
owner-only local management. This exercises existing local authority; it is not a second pairing
or sign-in ceremony. No device is designated by default, on first pairing or on session open.
HTTP/SDK clients cannot directly create, remove, transfer or restore a designation.

Remote persists the designation in its owner-only state, bound to the machine, device UUID and
paired public key, not to a name or IP address. It survives a serve restart, but never restores a
Session: the browser must open a newly verified Session under its current live grant. Revoke,
re-pair or key change ends the designation; local replacement must clear the old designation
before issuing a replacement grant, and a new grant never inherits it. Expired or
disabled grants cannot exercise it. Rename retains the designated identity while the existing
grant-revision change ends old sessions. Local removal/replacement of the designation immediately
fences subsequent effects. Tabs using the same designated device key share that identity, not a
separate per-tab administrator role.

Browser management uses the existing signed-envelope admission: pinned machine/key/origin,
live Session and grant revision, timestamp, sequence/replay checks and bounded input. A cookie
admits only the page/transport. Every administrative mutation rechecks the current designation and grant at the
effect fence; a cached capability or earlier authenticated read grants no authority. Local
designation removal, grant authority loss and browser effects share the ordering fence: if removal
wins, no later effect commits; if an effect already committed, report that outcome accurately.

Non-designated browsers may read Remote settings and their own member/machines, and
rename their own person. Other settings, device or member mutations require the current
designated owner browser and otherwise refuse before effects, with zero writes or held intents. Unpaired, revoked,
expired and extension-only principals receive no management inventory. The UI explains read-only
access and the local CLI path; it cannot promise pending approval. The local CLI remains usable
when no browser is designated. Existing default agent scopes, `direct`/`hold` modes, pairing expiry
and approvals are unchanged.

The management surface is typed and Remote-only: effective `open` and `sessions-per-device`
settings with their sources, bounded paired-device/session-count/activity metadata, and designated
browser actions to change those settings, rename or remove paired devices, including all others while keeping the caller. Reads expose no keys,
cookies, session tokens or core inventory. Settings use the CLI's existing store, validation and
locking; absent/default and explicit `off` are unlimited; explicit positive limits remain available. Device
mutations reuse Remote's grant-revision, session cleanup and device-event behavior. Explicit
trusted UI actions authorize writes; presentation state does not. A self-talk change or revoke can
end the caller Session after a committed effect; lost acknowledgment must not be reported as no effect.
Freeze each mutation's identity/input and recover unknown outcomes read-only without automatic
resend or a replacement operation ID.

Browser management changes Core settings only through the one closed exception in
[Core settings](#core-settings). It never changes any other core setting, provider settings, drivers, extension installs or
argv, and never approves, rejects, cancels or releases held operations. `tmt remote approve` and
held-operation cancellation remain terminal-only. There is no generic config/command endpoint,
and designation alone cannot widen agent or extension authority; explicit device talk or
member sending changes use the existing member-policy writer. Typed wire/SDK payloads, refusals and mutation recovery
must be specified with the implementation before any such operation is advertised as supported.

Implementation acceptance must prove same-loopback browsers with different keys cannot impersonate
the designated browser, designation is local-only and never automatic, non-designated administrative writes cause
no effects or holds, and revoke/re-pair/key change, expiry, restart, rename and concurrent removal
obey the lifecycle and effect fence above. The actual settings/device page separately requires
product native/browser acceptance, UX review and publication evidence; a shared presentation
package or current-page adoption cannot satisfy those requirements.

#### Remote management protocol

The #1769 implementation adds the following fixed operations on the existing signed
`POST /append` request channel. The settings/device page uses the shared browser presentation and Remote host metrics;
presentation carries no authority.
Every read and effect retains ordinary live-grant admission. Only a `browser` grant pinned to the
door's exact origin may use these cases. Agent scopes and direct/hold mode confer no management
write capability. Unsupported operations, including `remote.management.recover`, remain refused.

Management payloads are at most 1024 decoded UTF-8 bytes, strict JSON objects without unknown
fields. Mutation `operationId` is a canonical UUIDv4 equal to the signed envelope ID. Read
requests use a fresh envelope ID; original-operation lookup never adopts or executes a mutation.

| Operation                              | Exact input                                                                                                      | Result                                                                 |
| -------------------------------------- | ---------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------- |
| `remote.settings.show` | `{}` | Settings view below |
| `remote.devices.list`                  | `{cursor:null\|string,limit:integer}`                                                                            | Device page below; limit 1–50                                          |
| `remote.settings.set`                  | `{operationId,setting:"open",value:boolean}` or `{operationId,setting:"sessions-per-device",value:string\|null}` | Management outcome below                                               |
| `remote.devices.rename`                | `{operationId,clientId,name}`                                                                                    | Management outcome; existing 1–64-byte nonblank/control-free name rule |
| `remote.devices.talk`                  | `{operationId,clientId,enabled:boolean}`                                                                         | Management outcome; changes only the talk scope                        |
| `remote.devices.remove-others.preview` | `{}`                                                                                                             | `{count:integer,fingerprint:string}`; designated browser only          |
| `remote.devices.remove-others`         | `{operationId,fingerprint}`                                                                                      | Management outcome; keeper is the authenticated caller                 |
| `remote.devices.revoke`                | `{operationId,clientId}`                                                                                         | Management outcome                                                     |
| `remote.management.operation`          | `{operationId}`                                                                                                  | Only the caller's original management outcome, with a live grant       |

The member operations use the same channel, input bound, journal and exact-door browser
admission; they add no agent scope. The local owner and the exact currently designated owner
browser receive the full roster. Other admitted browsers receive only their current member
and its machines; an owner role label on another machine is insufficient for administration.
The retained `remote.devices.list` follows the same administrator/self visibility rule.

| Operation                 | Exact input                                                      | Result                                             |
| ------------------------- | ---------------------------------------------------------------- | -------------------------------------------------- |
| `remote.members.summary`  | `{}`                                                             | Recorded row facts; nullable when unauthorized     |
| `remote.members.list`     | `{cursor:null\|string,limit:integer}`                            | Member roster; limit 1–50                          |
| `remote.members.machines` | `{memberId,cursor:null\|string,limit:integer}`                   | Machine page; limit 1–50                           |
| `remote.members.rename`   | `{operationId,remoteId,memberId,memberRevision,name}`            | Member outcome; Admin any member, Member self only |
| `remote.members.sending`  | `{operationId,remoteId,memberId,memberRevision,enabled:boolean}` | Member outcome; Admin only                         |
| `remote.members.revoke`   | `{operationId,remoteId,memberId,memberRevision}`                 | Member outcome; Admin only                         |
| `remote.name.set`         | `{operationId,remoteId,name}`                                    | Remote-name outcome; Admin only                    |

`remote.members.summary` is an owner-browser management read only, on the existing signed
path, with no new authority, transport or ceremony. It returns exactly
`{remoteId,memberCount:null|integer,lastActiveAtMs:null|integer}` for the current Remote;
no Remote selector is accepted. Only the exact currently designated owner browser receives
these facts; other admitted browsers receive both nullable fields as null. The private
local-owner control adapter does not expose this operation. `memberCount` counts non-revoked
people, including the owner, once regardless of associated machine count. `lastActiveAtMs`
is the latest durable accepted authenticated use across any associated machine of the current
Remote, including historical use by now-revoked machines. Null means not recorded or not authorized, not
zero people or never used. Neither field establishes presence or online status.
Session counts, active probes and provider calls
do not contribute. Current grant, Remote and designation disclosure boundaries are rechecked
before returning the signed result. Summary reads do not adopt an original management ID.

`remoteId` is the current Remote UUID; existing member/client IDs remain opaque, including
legacy IDs. `memberRevision` is a positive JSON-safe integer and must match the target at the
effect fence. Names use the existing 1–64-byte nonblank/control-free rule. Person, machine,
Remote-wide and browser-local catalog names are separate: renaming one never renames another.

A member roster is exactly `{remoteId,administrator:boolean,displayName:null|string,
members:[personObservation],nextCursor:null|string}`.
A person is exactly `{remoteId,memberId,role:"owner"|"user",displayName,sendingEnabled:boolean,
revision,createdAtMs,revokedAtMs:null|integer}`.

#### Per-person accepted-use observation

A roster `personObservation` has exactly the `person` fields plus
`lastUsedAtMs:null|integer`. It is the maximum durable `device_last_use.used_at_ms`
through that person's current `member_machines` associations, considering only use
at or after each association's `associated_at_ms`. Historical use by a now-revoked
machine remains eligible while its association is retained. No eligible observation
means null, never zero or a presence claim. Reassociation does not transfer the
previous person's use. This read does not sample Sessions, track new activity or
call a provider. The immutable `person` shape in mutation results and retained
original receipts is unchanged. Administrator/self visibility and page bounds
apply equally to this timestamp.

The administrator can inspect revoked members;
a user must still have a live current member. A machine page is exactly
`{remoteId,memberId,machines:[machine],nextCursor:null|string}`. A machine is exactly
`{clientId,name,kind:"browser"|"addon"|"cli",revision,revoked:boolean,expiresAtMs:null|integer,
sendingScope:boolean,delivery:"direct"|"hold",recipientAccess:"all"|"restricted",grantLive:boolean,
lastUsedAtMs:null|integer,thisBrowser:boolean,liveSessionCount:null|integer,lastActivityAtMs:null|integer}`.
Sending, delivery and recipient policy are independent of role. `grantLive` is local grant
eligibility, never network reachability. Activity is a disposable Session observation; when
that owner is unavailable, both activity fields are null, not an invented zero/online verdict.
Durable `lastUsedAtMs` retains its existing meaning. No keys, origins, agents, Session identifiers
or provider identifiers are exposed.

Member and machine pages apply SQL limit plus one lookahead before materialization, without
nested unbounded arrays. Their 54-character base64url cursor contains SHA-256 of the Remote,
caller, visibility scope, view and target, followed by the row position; it grants no authority
or snapshot lease. Authority and current machine association/revision are rechecked before
returning observations. The private owner-only control socket accepts `members.list` and
`members.machines` with the same inputs/projections, using the serving Store. Typed local
`members.read`, `members.mutate` and `members.machine.mutate` additionally serve the
[terminal members path](#local-members-commands); none is a browser journal adapter.

Member effects return the ordinary outcome union with committed `result:{member:person}`;
Remote name returns `result:{remote:{remoteId,displayName}}`. Both retain `sessionEnded`.
Member rename preserves machine identity and Sessions. Sending/revoke reuse the M1 policy
writer and post-commit Session/device cleanup. Each effect checks current actor key, origin,
grant, designation/role and target revision in the same immediate transaction as the effect
and immutable receipt. Only validation before writes can settle a refusal; a writer or receipt
failure rolls back SQL authority and leaves the original unknown. Remote-name file publication
uses the settings first-touch boundary below. `REMOTE_MEMBER_OWNER_REQUIRED` refuses insufficient
administrative/self-service authority; `REMOTE_MEMBER_CONFLICT` refuses a stale or revoked target.
These are typed pre-effect refusals, never permission to automatically retry a mutation.

A settings value is exactly `{open:boolean,source:"default"|"settings.json",
sessionsPerDevice:string|null,sessionsPerDeviceSource:"default"|"settings.json",warning:string|null}`.
The cap uses a canonical positive decimal string checked against the native target's `usize`
range, without JavaScript rounding; default is null (off/unlimited). This wire encoding
does not change the JSON file or CLI's numeric representation, validation or supported values.
Warning is null or `settings.json could not be read; defaults apply`. Malformed/unreadable fallback
reports default effective values and sources with that warning. A save does not evict current
Sessions; the existing Session opener applies the cap on the next open.

The empty-input settings view is exactly
`{settings,capabilities:{settingsWrite:boolean,devicesWrite:boolean},readOnlyReason:null|"local_cli_required"}`. Both write capabilities represent the current server
admission, never authorization for a later effect. With no current designation they are false and
the reason is `local_cli_required`.

A device summary is exactly
`{clientId,name,kind,issuedAtMs,expiresAtMs,revision,revoked,talkEnabled}`, where kind is `browser`,
`addon` or `cli`, expiry is null or a JSON-safe millisecond integer and revision is positive and
JSON-safe; `talkEnabled` is the configured scope bit, not proof of live authority.
A list row adds exactly `{thisBrowser:boolean,liveSessionCount:integer,
lastActivityAtMs:null|integer,lastUsedAtMs:null|integer}`. The page is `{devices:[row],nextCursor:null|string}`. Store performs
revoked-row exclusion, UUID-keyset ordering and SQL limit+one-lookahead before materializing rows. Its 98-character
base64url cursor encodes only caller UUID and last UUID, is checked against the admitted caller,
and grants no authority. It is not a snapshot lease; concurrent grant changes may affect later
pages. The Session owner counts only live current-revision Sessions for the bounded page. Latest
activity is observed machine wall time minus the smallest monotonic idle duration; no live Session
means count zero and null activity. These are disposable observations, not persisted presence.
`lastUsedAtMs` is separate durable machine wall-clock metadata: the latest accepted authenticated
session open or sequence consumption, stored in that transaction and retained across restart.
Earlier rows have null until observed (`Not recorded`); no creation-time fallback or online claim.
The member machine projection includes this nullable JSON-safe timestamp and retains revoked
rows as observations. Browser device inventory omits revoked rows; internal tombstones and
revocation replay remain intact.

Bulk preview covers every non-disabled device except the keeper, across page boundaries, up to
1,000 targets. Its fingerprint is lowercase-hex SHA-256 of compact UTF-8 JSON `[keeper,[[id,revision],...]]`, with targets sorted by ID;
it is an inventory comparison, not authority. The effect rechecks live designation and the exact
snapshot inside the same immediate transaction as all revocations and the immutable receipt.
Changed inventory yields `REMOTE_DEVICE_LIST_CHANGED` without mutation; above the bound yields
`REMOTE_DEVICE_REMOVAL_LIMIT`, never a partial batch. Keeper authority is unchanged; target
sessions end after commit. A non-designated browser
can read its own inventory and sees its exact local `tmt remote members designate <client-id>` command;
it cannot designate itself or execute removal. Re-pair short-circuit preserves the existing
designation because the device identity stays unchanged.

Browser device rows contain no keys, key fingerprints, cookies, Session identifiers, origins, agent grants or Core inventory.

A management outcome is one of:

- `{operationId,state:"committed",result:{settings}|{device:summary}|{removed:integer}|{member:person}|{remote:{remoteId,displayName}},sessionEnded:boolean}`;
- `{operationId,state:"refused",reason:<typed Remote refusal code>}`;
- `{operationId,state:"unknown",reason:"effect_outcome_unconfirmed"}`.

A setting result contains settings; individual device mutations contain the target summary.
Bulk removal contains only the removed count (0–1,000) and `sessionEnded:false`.
`sessionEnded` means the caller's old Session lost authority through a revision/revoke change,
not proof that a physical TCP socket has closed. Rename preserves the revision, live Sessions,
cookies and held work, and returns false; exact-repeat talk toggles do likewise, and revoked
grants cannot be enabled.
Repeated local revoke preserves the existing revoked revision. Device effects and
committed receipts share one immediate SQLite transaction; post-commit cleanup/events reuse the
existing device and Session owners after releasing live/Store locks. A cleanup, signing or transport
failure cannot remove that receipt or turn committed work into no effect.

Typed signed errors retain `{error:{code,message,limit?,retryAfterMs?,settingsUrl?,scope?}}` admission
conventions. A missing sending scope returns signed `REMOTE_SCOPE_DENIED` with `scope:"talk"`
and an optional same-origin `settingsUrl`, unlike a recipient allowlist refusal.
`REMOTE_MANAGEMENT_READ_ONLY` refuses non-designated legacy administrative effects before intent adoption,
with no setting/device effects or management holds; ordinary sequence/budget/audit accounting remains.
`REMOTE_MANAGEMENT_UNAVAILABLE` means an original receipt is missing,
other-device, member-fenced or outside its deadline, never proof of no effect. `REMOTE_SETTINGS_UNAVAILABLE` is
used only for a proved failure before the settings-file first-touch boundary. Existing input,
rate, live-session, intent-conflict, device-not-found/revoked and state-unavailable codes retain
relevant meanings. Read refusals are SDK `RefusalError`; mutation signed refusals are refused
outcomes. Unknown transport, timeout or unverifiable acknowledgment raises `ClientError` with
original operationId. A verified generic state, ownership or response-publication failure is
phase-ambiguous after publication: the SDK raises `ClientError("outcome_unconfirmed")`, retaining
that original ID and unknown outcome. `REMOTE_STATE_UNAVAILABLE`, `REMOTE_MANAGEMENT_UNAVAILABLE`,
and generic closed/ended/core failures cannot prove that the mutation had no effect. Ordinary
reads retain `RefusalError`; agent operation behavior is unchanged. Only explicit input, scope,
rate, intent conflict, management read-only/capacity, member owner-required/conflict,
device-list-changed/removal-limit, device not-found/revoked and proved
settings-before-touch refusal codes establish a pre-effect management refusal. A post-publication HTTP 404 alone is unknown, not a signed zero-effect
refusal. A prior ended Session that prevented publication is a refused unsent attempt.

Store persists exact intent digest, original caller UUID, grant revision, immutable adoption time,
30-day deadline and outcome. Every newly adopted management row binds `actorMemberId` inside its
existing JSON wrapper, while unchanged historical rows are readable only when the current
member ID equals their legacy client ID; otherwise reads return `REMOTE_MANAGEMENT_UNAVAILABLE`.
Management and agent operation IDs cannot collide. Identical
retained intent returns only its existing outcome; changed operation/input/caller conflicts.
No lookup renews the deadline. Expired identity rows remain replay tombstones; capacity is bounded
at 1000 per caller and 4000 installation-wide, refusing new adoption rather than evicting an
unknown ID into eligibility. These are cumulative retained-identity limits, not a rolling
30-day allowance. The 30-day horizon
only bounds outcome availability: expiry does not physically delete identity/receipt rows or
make their IDs eligible again. `REMOTE_MANAGEMENT_CAPACITY` is a signed pre-effect refusal with
no adoption/effect. Existing live original-ID reads remain available at capacity. Show the local
`tmt remote settings` / `tmt remote members` path without retrying, resetting the database or
allocating replacement IDs; preserve any previous unknown outcome. Compaction/reclamation is
a deferred improvement.

Settings adoption and file publication are not one transaction. Persist the original unknown
receipt first, then recheck current Session/grant/key/revision/designation at the effect fence.
Lock order is live Session, Store immediate transaction, then settings.lock; no settings-lock
holder acquires live/Store. The shared settings writer marks uncertainty before the first
`Layout::file` creation or truncation. Only durable writer success and receipt settlement report
committed. A later file write/sync or receipt failure retains unknown. Crash, pending adoption and
settlement failure never authorize another setter; current values cannot establish that original
operation's outcome. Explicit original-ID lookup is read-only.

Local owner commands `tmt remote members designate <client-id>` and
`tmt remote members undesignate` select/remove the persisted machine/device/key designation
through the existing control socket or stopped serve lock. Designation validates a live browser
and exact current/remembered door origin. It is never automatic or remotely callable. Revoke or
same-key re-pair clears it; rename retains identity and live Sessions. The
optional pairing-confirmation choice is not implemented; later local designation
is available without another browser ceremony.

The SDK `management(session)` exposes the verified caller `clientId` and `settings`, `devices`, `previewRemoveOthers`, `removeOthers`, `set`, `rename`, `talk`, `revoke` and
`operation(originalId)` over the same serialized verified channel as agent operations. It opens
nothing and never resends a mutation or creates a replacement mutation ID after unknown outcome.
Freeze the original input/ID independently of subsequent form editing.

After self-rename, the same live Session can read its original receipt by ID, without replay. After
a lost self-revoke acknowledgment, make one read-only fresh-admission attempt with the same paired identity and the current trusted door
descriptor. If admitted, read the original operation. If refused, show loss of current access
separately from an accurate unknown outcome and the local `tmt remote members` confirmation path;
do not assert committed revoke, mint an ID, resend or offer a mutation retry. Transport error,
stale/unavailable descriptor and malformed/unverified response remain unknown/unconfirmed, not
proof of permanent grant loss or committed revoke. Expiry, local revoke, re-pair and key change
retain existing refusal semantics. Designation loss with a still-live grant permits only ordinary
own-receipt reading. No historical/revoked-key admission, capture-based capability, new nonce
framework, agent/held-work recovery exception or general recovery route exists.

#### Core settings

Two fixed operations on the same signed `POST /append` channel show Core's settings and change a
closed list of them. They add no scope, grant, ceremony or generic config or command endpoint.

| Operation            | Exact input                                         | Result                |
| -------------------- | --------------------------------------------------- | --------------------- |
| `core.settings.show` | `{}`                                                | Core settings view    |
| `core.settings.set`  | `{key,seen:scalar,value:scalar\|null}`              | Core settings outcome |

**Who.** Both need a live Session of a `browser` grant for the loopback door's exact origin;
another device gets `REMOTE_SCOPE_DENIED`. A change also needs the current designated owner browser
and otherwise refuses with `REMOTE_MANAGEMENT_READ_ONLY`. The designation, the live grant and the
Session are checked again in the fence that holds while Core writes. Which entry a request came in
through is decided by the listener that accepted it: the network entry has its own Sessions and no
application operations, so the designated key is refused there. Host, Origin, headers and cookies
decide nothing. A loopback connection is not proof of a person at this machine: a browser behind the
owner's own SSH tunnel also arrives there, which is allowed. The guarantee is that only the browser
that the owner chose as owner browser can change a setting.

**What.** Remote owns the closed list; Core's catalog cannot extend it:
`notes.compactionReminder`, `notifications.replyBatchWindowMs`, `notifications.typingQuietMs`,
`preambleMode`, `preambleEvery`, `pasteEnterDelayMs`, `ui.paneBadge` and `exchange.retentionDays`.
Any other key refuses with `REMOTE_SCOPE_DENIED` before Core is asked. All other settings are shown only.

A scalar is `true`, `false`, a whole number from 0 to 2^53-1, or a string of 1 to 64 UTF-8 bytes
without control characters. `seen` is the value that the person saw. `value:null` means back to the
default. The payload bound is the management bound of 1024 bytes.

**How.** Inside the fence Remote reads `tmt config ls --json`, compares `seen` with the value it
lists, runs `tmt config set --json --global -- <key> <value>` or
`tmt config rm --json --global -- <key>`, and reads the list again, all under one Core call deadline.
Core's own writer validates and publishes; Remote never opens the settings file. The audit row holds
the operation and the digest of the signed intent, not the key or the value.

The view is exactly `{groups,writable:[key],readOnlyReason:null|"local_cli_required"}`. `groups` is the
settings payload of [Owner browser reads](#owner-browser-reads). `writable` is the part of the closed
list that this Core lists; for a browser that is not designated it is empty and the reason is
`local_cli_required`. It describes the present and authorizes no later effect.

An outcome is one of:

- `{state:"saved",groups}`: Core wrote it; `groups` is what holds now;
- `{state:"stale",groups}`: the value was no longer the one in `seen`; nothing was written;
- `{state:"refused",reason:"invalid_value"|"core_refused"|"core_unavailable"}`: nothing was written.
  Core's message stays on the machine, because it can name a local path;
- `{state:"unknown"}`: the write may have happened.

There is no held intent and no stored receipt. After `unknown`, or when no answer arrives, the client
reads `core.settings.show` and shows what holds; it never sends the change again by itself.

#### Remote settings page

The Remote-owned management tabs use the existing page CSP, origin checks and no-store policy.
`/sdk/settings-v1.js` imports `/sdk/remote-v1.js`; it does not embed another signer/channel implementation.
Settings consolidates Browser opening, Session limit per device, the origin-local catalog name
(labelled Name in this browser) and the admitted current browser/device name (labelled with that scope).
A Remote-wide name has no browser setter here. Catalog naming reuses the existing
browser-local CAS/import controller; device naming retains signed designated-browser admission.
My devices shows the admitted bounded device page; Settings shows the current browser form.
The same forms move without cloning controls or resetting drafts/original outcomes. People uses the member service for person names and
policies; its labels and observed activity grant no authority. A current browser missing from that admitted page is
not invented. Effective values, sources, warnings and write capabilities come from admitted
server reads. Shared checked CSS/static presentation supplies no authority or management outcomes.
Remote owns the tab/frame composition and listbox controls.

Enable sending and Revoke require an inline consequence and a second deliberate press against the
current admitted target; cancellation creates no intent or operation ID. This is presentation,
not authority. Changing a choice only edits a draft until Save.

An untouched unset/default cap remains unset; explicit off is unlimited and custom positive caps
remain decimal text. The default option describes the missing key and does not invent a reset
setter. Existing CLI setters do not remove keys. A custom 8 is explicit configuration, distinct
from an unset default. Ordinary, effect and recovery refreshes retain the current device-page cursor.
Device-name forms remain bounded to that page; navigation is refused with the unsent name focused
until it is saved or explicitly restored to the admitted name, so navigation cannot discard a draft.
Form drafts survive asynchronous outcomes and read refreshes. Non-designated
browsers retain visible values and persistent local-CLI read-only guidance with disabled mutation
controls. Read-only accessibility descriptions follow admitted editability on every render/refresh;
editable forms and device-name inputs do not reference hidden read-only guidance. Independent
session-limit help remains associated in both roles. Unknown or capacity outcomes disable further mutation submission without discarding
original input/ID or unsent draft text; no mutation retry/reset/replacement-ID action exists.

The page keeps current access separate from committed/refused/unknown outcome. Explicit
original-outcome reading and ended/grant-changed read refreshes use one
[bounded live-grant re-admission series](#signed-envelopes), then only the original lookup or repeated
read; no mutation is resent. Verified revoked/expired fresh-open proof shows current access loss;
opaque 404, unverifiable replies and other bounded reasons remain unconfirmed. Capacity shows the
existing capacity action. Verified access loss stops further refresh admission until reload/re-pair.
Both reopen modes bind to the existing paired identity/public trust pins and reject re-pair/key
replacement before network access. The stored machine pin must be a 32-byte Uint8Array equal in
every byte to the prior verified Session pin. Invalid/replaced pins or identity are refused before
network access: one-shot `reopenSession(previousSession)` throws `REMOTE_SESSION_ENDED`; the bounded
series ends as `mismatch`. For the one-shot call and its callers, an HTTP admission refusal rechecks
the descriptor without a second admission;
changed/unavailable/malformed descriptors and transport/unverified replies remain unconfirmed.
A one-shot refusal against the unchanged trusted descriptor shows current access loss; it proves
neither the original mutation committed nor permanent grant loss. No captured key is persisted as
a recovery capability. No-argument reopen behavior and ordinary agent operations stay unchanged.

#### Browser entry

Human `serve` output links to the same-origin `/` browser entry. JSON readiness, status and SDK
`address` retain the protocol `/r/<prefix>` base; navigating there still gets the generic refusal.
The entry validates this origin's saved browser record through the existing SDK owner. Absent
local data means Not paired; inaccessible or malformed data means Pairing unreadable. Complete
identity/origin/address/key-pin validation and the existing non-extractable key consistency check
precede any network request. Stored key presence alone never establishes live authority.

Each page open automatically checks once: read the current descriptor, open one verified
`session.open`, then observe `capabilities` through that Session's serialized signed lane. These
reads are not journaled. Check again is manual and reuses the current verified Session; an ended
session can be reopened only by that explicit check. An expired Session is silently reopened once
within the manual check; an ended capabilities response is not a pairing refusal. No polling,
automatic re-pair, grant renewal,
work dispatch or recovery resend occurs. Connected means this check verified current access,
never settings-administrator designation; open an app from its link in this browser.

A different machine keeps the saved pairing unchanged. Only a specifically verified signed
refusal reports Not accepted. Opaque404, transport, stale/malformed descriptor or unverifiable
response stays unconfirmed, without inferring revocation or another permanent cause; a public
descriptor cannot replace the saved machine pin. A descriptor-only recheck after opaque404 never
retries admission. Page lifetime fences prevent new requests after departure, including signing
continuations; per-check fences prevent late painting. Departure cannot undo an already sent
request. Details contains the short machine ID, viewer-local checked time, protocol address,
trust pin and pairing-versus-administration note. Owner pairing retains fragment erasure,
fingerprint comparison and terminal confirmation.

#### Local object ledger backup

`tmt remote backup objects --output FILE --json` writes a consistent SQLite copy of the
existing `remote/objects.db`. It uses local Core storage discovery and requires no network
or pairing. The command reads through SQLite online backup in bounded page batches without
stopping a serving door or taking its writer connection. When stopped it holds the existing
serve lease. It never initializes or migrates the source. A missing or unsafe ledger is an error.

The copy contains the complete attachment ledger, including upload and retention records.
It excludes payload files, Remote pairings, grants and machine keys. The caller backs up the
extension's payload tree separately. The snapshot covers only this database.

Use a fresh file in an owned 0700 directory. Missing parent directories are created privately.
The command reserves `FILE.part` at 0600, checks SQLite integrity, reads the schema version
and count from the copy, syncs it, publishes without replacement and syncs the directory.
An existing destination or partial file is refused. On failure the command removes its own
partial file. A failure syncing the directory after publication can leave the complete file.

Success writes exactly one JSON object and exits 0. For example,

```json
{"path":"/private/backup/remote/objects.db","bytes":32768,"objects":2,"schemaVersion":1}
```

`path` is absolute, `bytes` is the file length, `objects` counts committed objects in open
namespaces across extensions, and `schemaVersion` is SQLite's `user_version`. A backup
failure exits nonzero with `{"error":{"code":"REMOTE_BACKUP_FAILED","message":"…"}}`.
Discovery retains its existing errors. Diagnostics omit object contents.

#### Local CLI discovery

Local extensions such as Colab discover or supervise Remote through these public CLI JSON
interfaces, never by reading Remote's private state. Discovery does not pair devices or grant
access. `origin` and `path` have no trailing slash; mounted Colab URLs are
`origin + path + "/x/colab/…"`.

`tmt remote status --json` is read-only. It emits exactly one of these documents and exits 0:

```text
{"running":true,"origin":"http://127.0.0.1:<port>","path":"/r/k7qxm4tz2pbwn6rh"}
```

```text
{"running":false,"lastPort":49152}
```

The running form of this plain status alone has two optional keys: `origins` while a network
entry is open, and `sharing` where a hosted sharing service is set up. That is `connected`,
`trying` or `refused`, for the [line to that service](../extensions/tmt-colab/contracts/share-service-v1.md#whether-the-mac-answers).
It names no address and no secret. Only a build with the tag `colabshare` holds that line; released
builds do not have it yet, open no connection, and never have `sharing`.

`lastPort` is the remembered nonzero integer port, or `null` if none has been recorded. It is
advisory, not a live address. Live `origin` and `path` come only from the running serve through its
owner-only control socket. Stopped inspection creates nothing and does not initialize or migrate
state. Unsafe or unreadable state, an unavailable lifecycle lease, and failure to reach or read a
live serve return the standard `{"error":{"code":"REMOTE_…","message":"…"}}` document with a
nonzero exit. A running serve that predates `status` or `stop` (alpha.1 answered
`REMOTE_INPUT_INVALID` "Unknown control operation."; later serves answer
`REMOTE_CONTROL_UNSUPPORTED`) yields `REMOTE_SERVE_OUTDATED` from either command: it must be
stopped by hand (Ctrl-C in its terminal) and started again, since `stop` cannot reach it.

`tmt remote status --machine --json` selects an optional root-local observation; `--machine`
requires `--json`. It sends exactly `{"op":"status","machine":true}` through the same owner-only
control request, instead of the ordinary exact `{"op":"status"}`. A running supporting serve
returns exactly:

```text
{"running":true,"origin":"http://127.0.0.1:<port>","path":"/r/k7qxm4tz2pbwn6rh","machineId":"<canonical non-nil UUIDv4>"}
```

All four values come from that connected serving owner; `machineId` is the immutable machine
already captured for this run. Discovery does not open or initialize Store, read a machine key,
create a pairing offer or acquire an HTTP descriptor/Session. Ordinary parsing remains exactly
three keys; the opt-in parser requires exactly four, with the same origin/path validation and
canonical lowercase non-nil UUIDv4/variant validation for `machineId`. Partial, malformed or extra
fields fail closed. Stopped/absent inspection remains exactly the two-key document above, without
`machineId` even when stored state remembers one; legacy state is not migrated.

`tmt remote status --objects --json` selects a separate optional running-only observation;
`--objects` requires `--json` and cannot be combined with `--machine`. It sends exactly
`{"op":"status","objects":true}` to the same control owner and returns exactly:

```text
{"running":true,"origin":"http://127.0.0.1:<port>","path":"/r/k7qxm4tz2pbwn6rh","objectChannels":[{"extension":"<installed Local name>","state":"ready"}]}
```

`objectChannels` contains only static Local declarations, with no credentials, paths or backend
identities. Each entry has exactly `extension` and `state`; `state` is `ready` while the current
channel has not ended, or `starting` while its setup is in progress. An `unavailable` entry also
has exactly `reason`, one of `storage`, `setup`, `channel-ended` or `capacity`. Names must be valid
extension IDs and unique. This is a best-effort observation, not authority or a promise that the
next request succeeds; status never activates or retries a channel. The ordinary and machine
projections remain unchanged. Stopped inspection keeps the two-key stopped shape, without
`objectChannels`. Unsupported optional requests preserve their original error code/message;
malformed or silent replies are errors, never proof of stopped or healthy storage.

An old command rejects `--machine` before state work. Against an old live serve, the optional
projection preserves the standard nonzero error document and its original unsupported code/message:
`REMOTE_CONTROL_UNSUPPORTED`, or the exact legacy `REMOTE_INPUT_INVALID` / "Unknown control operation."
It does not rewrite that optional refusal to stop/restart, installation or repair advice.
Other connected peer errors stay errors; malformed/silent replies and unsafe/unavailable state
never imply stopped or a machine ID. No preceding ordinary status or second acquisition is required.

This observation uses the invoking executable and inherited core-root context, and grants no
routing or management authority. A consumer may omit its whole optional machine/identity hint
when unsupported, stopped, timed out or unavailable; it must not prevent creation, backfill
historical absence or infer another identity from labels/current agents. A creation hint is not
an atomic identity-directory/grant proof: use-time routing still requires both stored IDs to match
the authenticated current machine and a unique admitted agent under the current live grant.
The first supporting release is recorded after delivery, not inferred from an installed receipt
or a guessed minimum; a selected new CLI does not prove an old loaded door supports this projection.

#### Remote on and off

`tmt remote off` refuses every door of this data root until `tmt remote on`. The choice is the
boolean `enabled` in Remote's `settings.json`. A missing file or key means on, for a new
installation and after an upgrade: off exists only when a person chose it. On starts nothing.

- **One decision.** Serve asks one admission function before it binds, for the loopback and the
  `network-https` binding, in the foreground, in the background and as a child of Colab. A refusal is
  `REMOTE_OFF`. No option, environment variable, hook, clock, extension or upgrade passes it.
  `open` and `pair` give the same refusal.
- **Fails closed.** A file that is not a JSON object, whose type, owner or permission refuses every
  read, or whose `enabled` is not a boolean, means off: `REMOTE_SETTINGS_DAMAGED`. Only `on` and `off` may replace such a file; every other settings write
  refuses, because it would drop the choice. Another invalid value does not change on or off.
- **Busy is not damaged.** While the settings are locked or an error can pass by itself, a new door
  refuses with `REMOTE_SETTINGS_UNAVAILABLE`, and `off` returns the error because it recorded nothing.
- **Running door.** `off` records the choice and then stops the door like `tmt remote stop`. A door
  also reads the setting every second. When Remote is no longer on, it stops listening and ends by
  the ordinary shutdown within 5 seconds. A setting that is only unavailable is read again; the door
  ends when that lasts for 10 seconds. Only a Core call whose cleanup is still running can take longer.
  Pairings and grants are kept.
- **On needs a person.** `on` asks for confirmation on an interactive terminal and has no `--json`.
  `off` works from anywhere. `off --json` returns `{"access":"off","stopped":<bool>}`.
- **State.** `settings --json` has `access`: `on`, `off`, `damaged` or `unavailable`. Human `status` names it too;
  the status documents do not change.
- **Upgrade.** An upgrade never writes this setting. A file that was already damaged turns Remote off
  with the new version, and the refusal says so. A restart that would be refused leaves the running
  door alone (`unconfirmed`, `candidate`).

Limits: this stops automatic and accidental starts. It is no boundary against a process of the same
user, which can delete the file; a deleted file means on. After a downgrade, a build that does not know
the key opens doors again. It keeps the key, so off holds after the next upgrade.

`tmt remote stop --json` asks the running serve to shut down through its owner-only control
socket, then waits up to 40 seconds after acknowledgment for the lifecycle lease to be released
and the control socket removed. It uses the same shutdown flag as SIGTERM: listeners, active
sessions, tunnels and pending work close; stored pairings and grants remain. It emits exactly
`{"stopped":true}` after confirmation, or `{"running":false}` if no serve was running, and exits 0.
An unsafe/unresponsive control socket, a held lease without a reachable serve, or unconfirmed
shutdown returns the standard Remote error document and exits nonzero. Stop never identifies or
signals a process by PID and never starts or migrates stopped state. A concurrent successor may
make shutdown unconfirmed; stop does not send another request to shut down that successor.

`tmt remote restart --json --no-open` performs one background-only restart. Its fixed result
is `{outcome,reason,networkOrigin?}`: `restarted` or `not-running` with `reason:null`; `deferred` with
`busy`, `foreground` or `legacy`; or `unconfirmed` with `candidate`, `startup` or `unknown`.
Expected lifecycle refusals exit 0 with that typed result; malformed or lost replies are never
restart success. Ordinary status stays unchanged. An absent/stopped owner starts nothing.

The replacement checks Core capabilities, read-only schema/key/endpoint prerequisites and the
trusted mount registrations before cutoff. The owner-only control snapshot supplies this run's
background mode, window, origin, route and mount policy: persisted home, lease, machine route
and bound port remain authoritative, but do not record a live generation or background mode.
Foreground, unknown-mode and legacy owners are left running, including Colab-supervised doors.

Under the held serve lease, Remote briefly checks the existing offer, live-session, Store and
object-upload owners and sets the existing stop flag in the same control operation. An active
pairing offer, interactive preview/confirmation, pending held approval or observed in-flight
transfer defers without stopping or changing that work. Live-session effects, pending uploads
and committed reads use their existing activity/accounting/transfer-holder state. The shared
channel budget must have no outstanding admitted requests or callbacks, including a read
awaiting disclosure; registered page interests are long-lived and do not defer restart.
Unavailable observations cannot admit a restart.
There is no new admission fence: work arriving in the narrow check-to-stop race can be interrupted
as by ordinary stop. Normal pairing/approval cancellation remains unchanged.

A restart keeps the network entry of the run it replaces, with the same listener, origin, TLS mode and
proxy peers, and names its origin in `networkOrigin` and in the human result, also after an upgrade.
The snapshot carries this binding, with the paths of a certificate and key and never their content; a
launcher that does not know it stops nothing. A device that waits for its four words and work in
a session of that entry also defer the restart; a session that is only open does not, on either entry.
Nothing else opens the entry again: after `stop`, `off` or a
reboot Remote starts with the loopback entry only, and `stop`, `off` and the next start print the whole
`tmt remote serve` command. That record of the last binding serves this message only:
a write or a read of it that fails ends no start, and one that `serve` would not take as its options, or that is longer
than 2048 bytes, counts as none. `stop` and a reboot keep it; `off` prints the command and then
removes it, so that a person who turned Remote off is not told at every later start. `off --json` prints and removes nothing.

After confirmed lease/socket cleanup, one replacement worker starts on the exact old endpoint,
with the same home/key/grants and trusted mounts, and a fresh window/sessions/cookies. There is
no port fallback, retry, PID signalling, successor stop or rollback promise after cutoff. Stop
and startup retain their existing 40-second and 35-second bounds and existing bounded cleanup.
A lost acknowledgment gets one read-only status observation; inspect status before a manual
retry, since a missing reply cannot prove that no effect occurred.

Core captures one pre-upgrade running observation through the verified existing executable.
Only actual replacement of a previously observed running Remote calls the captured replacement
with exactly `restart --json --no-open`, outside the installation lock with the captured Core
executable and secret-stripped environment. Initial installs, no-ops and stopped doors have no
restart outcome or hint. Success reports `Remote upgraded and restarted in the background.`, with the origin of a kept network entry;
deferred/failed/unknown outcomes retain the existing manual restart hints. In a whole `tmt upgrade`,
that one restart runs after every other planned extension is activated, also when one of them failed,
and Remote's progress row stays open until it returns. A parent human upgrade
prints terminal-only `Upgrading Remote…` before applying a pending Remote replacement; its JSON
child remains silent. Colab attachment and fresh-session re-admission retain their existing owners.

A supervising extension can start `tmt remote serve --json` as its child. Serve emits one readiness
line on stdout after binding the door and control socket and recording the bound port:

```text
{"profile":"local-v1","binding":"loopback-http","state":"ready","address":"http://127.0.0.1:<port>/r/k7qxm4tz2pbwn6rh","machineId":"<uuid>","windowId":"<uuid>","startupCoreCalls":2}
```

Door readiness does not imply Local object-channel readiness; observe the optional running
`status --objects --json` projection separately. The stable fields a supervisor reads are
`state:"ready"` and `address`. This descriptor has no
separate `origin` or `path` fields: `address` is their concatenation, with no trailing slash.
`machineId` is the stable machine UUID and `windowId` is the UUID for this serve run. The other
fields identify the local profile, binding and two startup core calls. A startup failure emits the
standard error document and exits nonzero, including when the remembered port is busy. Serve remains
in the foreground. The supervisor stops only the child it started; attaching through status does not
give it ownership of an existing serve. Only the owner-controlled native open path or explicit
`tmt remote pair` may open pairing; the existing owner-only mount socket and grant rules apply
to both attach and supervised-start use.

### Operations

Payloads use the existing API envelope. Remote admits operation-specific bounded input and
applies its published public Core mapping after narrowing supported operations and authority.

| Logical operation                                                                               | Scope and public core mapping                                                                                                                                                                                                                             |
| ----------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `capabilities`                                                                                  | Signed paired discovery of supported subset, fixed suite and core bounds.                                                                                                                                                                                 |
| `agents.list`                                                                                   | `agents.read`; `tmt ls --json` projected to permitted UUID/name/presence, delivery status and optional runtime/activity evidence below, without pane address/cwd/process/profile.                                                                         |
| `squads.summary`                                                                                | Native-only one-way metadata, gated by `agents.read` and filtered by the `agents.list` canonical UUID allowlist; never a Core final, agent message or talk grant.                                                                                         |
| `identities.status`                                                                             | `status.read`; input restricted to permitted UUIDs. Self-report is not readiness or completion.                                                                                                                                                           |
| `check`                                                                                         | `check.read`; one permitted agent, the bounded capture `tmt check --capture-only --json` returns locally. Read-only; it never writes to a pane.                                                                                                                          |
| `dispatch.create`                                                                               | `talk`; one permitted direct recipient, core originator per Identity attribution (below) plus remote provenance (below). `direct` grants dispatch after admission; `hold` grants hold for local approval. |
| `dispatch.show`, `operation.show`                                                               | `talk`; only journal-owned operation IDs; core immutable receipt or remote held state.                                                                                                                                                                    |
| `requests.show`, `result`                                                                       | `results.read`; any request the local `tmt result` can read, through the public API or `tmt result --json`.                                                                                                                                               |
| `requests.sendNow`                                                                              | `talk`; the owner's own browser only, for a request this device sent ([Send now](#send-now)). Core runs `requests.sendNow` for the person.                                                                                                                |
| `terminalSends.list`, `terminalSends.answer`                                                    | `talk`; the owner's own browser only ([Terminal sends](#terminal-sends)). Core runs the same operations; the answer names this device as where it was given.                                                                                               |
| `references.resolve`, `rooms.roster`                                   | Unsupported in v1; later projections need explicit scoped admission.                                                                                                                                                                                      |
| `notes.read`, `rooms.write`, `rooms.retire`                                                     | Unsupported in v1.                                                                                                                                                                                                                                        |
| `identityHooks.*`, `skills.install`, `skills.remove`                                            | Never remotely callable; JSON consent cannot manufacture local lifecycle/install authority.                                                                                                                                                               |
| Core message reply/answer, X acknowledgment, core/provider config, pair, run/resume, approvals, installation | Never remotely callable, except the person's terminal-send answer above. Result/log ack does not reply or acknowledge core work.                                                                                                                                                                          |
| any other command, argv or shell                                                                | Never; there is no generic command endpoint.                                                                                                                                                                                                              |

`agents.list`, `check`, `operation.show` and `result` are adapter helpers over ordinary public JSON
commands, not new core API operations. SDK `api(op,input)` cannot reach local management/argv
through an invented operation. The [planned Remote settings/device surface](#remote-settings-browser-authority)
is a typed Remote-only boundary, not permission to invoke core management. Until implemented, it
is not part of the supported subset above. The proposed read-only `delivery` projection belongs to core's
public `ls`/API JSON: `channel` (enrolled native channel ready), `paste` (ordinary paste
delivery), `not_ready` (enrolled but not ready, with core's local recovery hint) or `not_running`.
Remote forwards it unchanged and never infers it from panes; until core publishes that projection,
`agents.list` reports presence only. This projection is advisory, not an input-readiness lease;
the [public dispatch readiness and input-safety contract](extension-api.md#dispatch-readiness-and-input-safety)
owns the shipped guarantees and limits. Diagnostic `check` capture and presence never prove
safe input.

For `check`, Remote passes the admitted canonical agent UUID directly to
`tmt check --capture-only --json [--lines N] -- <uuid>` in one bounded Core call.
Core selects that UUID's recorded binding without a name lookup or fallback to a
UUID-shaped display name. An unknown or retired UUID refuses before capture;
`NAME_NOT_FOUND` maps to `REMOTE_AGENT_NOT_FOUND`, and `IDENTITY_CHANGED` maps to
`REMOTE_AGENT_STALE`. Names grant no authority: renaming the same UUID does not
redirect the capture to a same-name successor. The call retains the Core-call
deadline, cancellation and output limits; it never flushes Digest input or retries
capture. Remote's generated minimum-CLI declaration requires the published Core
support for UUID-only capture. Remote provides no compatibility fallback for an
unsupported Core.

Optional row `person: true` forwards Core's [list person mark](identity-status-v1.md#list-person-mark);
the key is absent, never false or null, on every other row. The row stays in the list, under the same
grant filtering as any other, so that a client can name the person; a client offering agents to ask
leaves marked rows out. The mark changes no permission. A client from before it ignores the key, and
a list without it, from an older owner, marks nobody.

Optional `runningDriver` uses Core's [List runtime driver](identity-status-v1.md#list-runtime-driver)
provenance. Remote forwards only nonempty strings of at most 32 bytes in `[a-z0-9-]`; otherwise
it omits the key, never null. The SDK recognizes exactly `claude` and `codex`; unknown values
become an absent property without failing the list. Recognizing a new driver requires an additive
SDK release. Remembered `driver` is never a fallback; this field grants no dispatch authority.

Optional row `activity` forwards only Core's public [`ls --json` session.activity](extension-api.md):
`{state:"working"|"idle"|"unknown"|"ended",sinceMs:number|null}`. Omit the key, never null,
when absent or malformed: the state must be one of those four and `sinceMs` must be null or a
non-negative JavaScript-safe integer. Neither `lastActivityMs`, `providers` nor other session data
is disclosed; top-level Core `activity` is not a fallback. Each row also carries `observedAtMs`,
the owner's integer-millisecond wall clock sampled once when the Core list read returns.
Compare `sinceMs` with that owner time, never the viewer's clock; viewers clamp negative elapsed
values to zero. SDK `RemoteAgent` keeps both fields optional for older owners and independently
omits malformed values without failing the list. The same `agents.read` grant filters rows before projection; there is no extra Core call,
admission rule or limit increase. Activity grants no delivery, readiness, completion or dispatch authority.

Helper payloads are `agents.list:{}`, `check:{agentId,lines?}`, `operation.show:{operationId}` and
`result:{requestId}`. A client's `dispatch.create` payload is exactly
`{version:1,operation:"dispatch.create",originator:"anonymous", input:{operationId,recipientIds:[agentId],message,kind:"request"}}`.
Signed envelope operation and core operation must agree, and envelope id must equal
input.operationId. Other supported core reads use their documented `{version,operation,input}`
envelope. Discovery returns `{version:1,profile:"local-v1",binding,operations,limits}` with only the
admitted operation subset and effective byte/rate bounds.

A remote device is never a local identity: a caller that selects an `identity` or any originator but
`"originator":"anonymous"` is refused, and the signed client payload is always the anonymous form.
Remote freezes the grant's device name in `remoteDevice` on the Core dispatch input.
Core retains the submitted message separately and renders a `[remote: <device name>]`
attribution line for delivery. The name is for display only and never selects an identity.
The core originator is set by the serve, not
the caller: see **Identity attribution** below.

**Identity attribution.** Only a `browser` grant from this door's origin, the owner's own paired browser, is
attributed; `cli` and add-on grants stay anonymous and never ask core, because a `cli` device may be an agent on another
machine. Once such a send is admitted the serve asks core for the person at this machine (`user.identity`, [extension API](extension-api.md#the-persons-identity))
and freezes the core payload with `"identity":"<identityId>"` in place of `"originator":"anonymous"`,
exactly one of the two. That makes core record the message as the person's own and keeps Digest from
holding it. The journal holds the frozen form: a held send replays exactly what was frozen, a retry
of a known operation ID asks core nothing, and a changed `user.name` takes effect on the next new
send.

A refusal of the person's name never blocks or retries the send: it is frozen anonymous. The send
result then carries the optional field `identity`, defined here once and present only when there is
something to say:

- `{"state":"anonymous","reason":"USER_NAME_UNAVAILABLE"|"USER_NAME_INVALID"|"USER_NAME_TAKEN","message":<core's message>}`
  when `user.identity` refused the name. The message is core's own and names `tmt config set user.name <name>`.
  Any other `user.identity` failure freezes anonymous and says nothing.
- `{"state":"person","name":<name>,"renamedFrom":<name>}` when core resolved the person under a
  `-user` name because an agent holds the plain one.

The field is about the freeze that created the operation: a later observation or a retry of an
operation that was already frozen carries it only if the stored receipt does. A plain success has no
`identity` field. Clients ignore its absence, parse it strictly when present (exact keys, `message`
and names non-empty text of at most 512 bytes), and treat a malformed one as an unverifiable reply.
How often a surface shows it is the surface's rule, not this contract's.

The wire-independent client boundary is `@tmt/remote-client`. The shipped browser entry exports
`operations(session, {timeoutMs?})`, accepting the existing verified `Session` and opening nothing.
Its `RemoteOperations` interface has `listAgents():Promise<RemoteAgent[]>`,
`send({operationId,agentId,message}):Promise<SendState>`, read-only
`operation(operationId):Promise<SendState>` and `result(requestId):Promise<ResultState>`.
`RemoteAgent` contains `id`, `name`, `presence`, optional core-owned `delivery` forwarded unchanged,
optional `person` (`true`), `runningDriver` (`claude` | `codex`), `activity` and `observedAtMs` (see above for provenance/decoding).
Send/operation use SendState; result uses ResultState as defined below. No
selection/URL/title/note fields are reformatted: they are already inside the caller's frozen
message. The caller owns durable operation IDs and intent; the SDK stores no dispatch bytes in
IndexedDB. Explicit identical re-sends rebuild the same payload bytes.

Verified pre-effect refusals on send/operation return
`{state:"refused",operationId,reason}`, with the signed code `REMOTE_SCOPE_DENIED`,
`REMOTE_INPUT_INVALID`, `REMOTE_RATE_LIMITED`, `REMOTE_INTENT_CONFLICT`, `REMOTE_CLOSED`,
`REMOTE_SESSION_ENDED` or `REMOTE_SESSION_EVICTED`; a rejected fresh open exposes
`REMOTE_SESSION_LIMIT` with its signed limit/settings action, or `REMOTE_DEVICE_REVOKED` /
`REMOTE_GRANT_EXPIRED` as the authenticated retained-grant proof above. The expiry code is
not pre-effect evidence for an original operation.
The generic pre-admission HTTP 404 maps to `REMOTE_SESSION_ENDED`; this is a session-ended
signal, not a signed response. The exported `RemoteRefusalCode` union contains those codes
plus `REMOTE_INPUT_TOO_LARGE`, `REMOTE_STATE_UNAVAILABLE` and `REMOTE_CORE_UNAVAILABLE`.
These other signed refusals on send/operation, and all refusals on listAgents/result, throw
exported `RefusalError {code:RemoteRefusalCode,retryAfterMs?,limit?,settingsUrl?}`. Its message is sanitized and at
most 256 UTF-8 bytes; retryAfterMs is an integer from 0 to 60000. An unavailable core/state error
never turns an adopted uncertain send into refused; the server's signed SendState owns that
classification. Callers branch on error class and code, never raw server messages.

Unknown outcomes throw exported `ClientError {code:ClientErrorCode,message,operationId?}`,
where `ClientErrorCode` is `transport_failure`, `timeout`, `unverifiable_response` or
`sequence_unavailable`. Send/operation retain the original `operationId`. Recover an unknown
outcome through read-only `operation(originalId)` on the existing session using the bounded
capabilities probes above. Signed refusals also leave sequence consumption ambiguous;
the next call first synchronizes with the same bounded probes, then performs the caller's call.
Exhausted recovery reports `sequence_unavailable`: this session can no longer be used, so the
caller reopens and then observes the original ID. Session-ended refusals
also require a caller-owned reopen; reopening adds a session and leaves other live tunnels intact. No implicit
send from recovery, automatic dispatch retry or replacement operation ID is permitted.

### Dispatch, hold and uncertainty

A new talk freezes one remote request/core operation UUID, permitted agent UUID and exact final
message before append. SDK persists them first. No edit under an existing operation ID.

Under a `direct` grant, a trusted device's admitted request goes straight to core: after
authentication, grant/scope/sequence checks and durable adoption, remote durably marks it
`dispatching` and calls existing `dispatch.create`. Remote adds no readiness or typing inference of
its own: core owns idempotency, acceptance, the one-shot advisory wake and its ordinary delivery
protections, including native-channel delivery, never pasting into an enrolled pane and the `!`
transport protection. The [public dispatch contract](extension-api.md#dispatch-readiness-and-input-safety)
states those protections and the legacy-pane/typing limits; remote never reads pane buffers to
infer readiness. The earlier [readiness issue](https://github.com/tmt-ninja/tmt/issues/600) does not
gate this path or reinstate mandatory hold.

Under a `hold` grant, append stores ownership, exact core envelope/hash and `held` state before
returning `{state:"held",operationId}`. **There is no core requestId yet.** Approval is only local
`tmt remote approve <operationId>`: show frozen bytes, source/current name/UUID, require explicit
confirmation, recheck grant and recipient, and durably mark `dispatching` before the exact core
call. No client can approve itself. Refusal/cancellation is a correlated operation response, not an
agent final.

Append core's accepted response with request IDs under the original correlationId. Agent completion
is read through core and published under that same correlation as metadata
`{operationId,requestId,resultState:"pending"|"replied"|"unavailable"}` without a message body; the
explicit result read supplies the body. No terminal-output completion fallback.

Core/transport timeout, process crash, lost reply or uncertain wake retains the same frozen
intent/operation ID and reports `uncertain`, not a new send. Recover through authorized
`dispatch.show`. A definitive `DISPATCH_NOT_FOUND` after confirming the owned child stopped allows
retry of the **same** intent/ID after authority revalidation; never retry a claimed wake or replace
an uncertain operation with a new ID. Log adoption/replay likewise returns its original acceptance.
Core-final expiry is `unavailable`, not failed processing or permission to resend. Reads never renew
retention or acknowledge attention.

Signed response payloads discriminate `{state:"held",operationId}`,
`{state:"accepted",operationId,requestId}`, `{state:"uncertain",operationId, requestId?}`, and
`{state:"refused"|"cancelled",operationId,reason?}`. `result` returns `{state:"pending",requestId}`,
`{state:"replied",requestId, message}` (including an empty final), or
`{state:"unavailable",requestId,reason?}`. Pending/not-retained/expired distinction follows the
public core observation; never assert why a body is unavailable without evidence. Optional reason is
a sanitized string of at most 256 UTF-8 bytes; never expose raw process output.

For `results.read` in the owner's own browser, each `result` additionally carries
`requestMessage:string|null`: the full `requests.show` `prompt.message` when Core reports
`prompt.status:"retained"`, otherwise `null` (including a missing request). Other callers omit the
field and keep their existing result shape. Remote checks that the retained message is a string
whose UTF-8 byte length equals Core's `prompt.messageBytes`; invalid evidence refuses the projection.
Core owns and enforces the dispatch message bound at storage. Remote preserves the exact text and
uses the existing whole-response byte cap, as for reply text; a cap failure follows the existing
refusal/unavailable path and never truncates. The existing permit revalidation before and after
Core observation applies before this owner-only text is published. SDK `ResultState` adds optional
`requestMessage?:string|null` and rejects any other field value type.

A pending `result`, and `requests.show`, also carry Core's `messageState` when it reports one:
`{state, reason:{code,text}, latestMs, remainingMs, canSendNow}` exactly as
[Message state](request-response-v1.md#message-state) defines it, projected to exactly those keys (an additive Core field is not forwarded, and a malformed state is omitted). `canSendNow` is display only: the
owner's own browser sees Core's answer, every other grant sees `false`, and a `requests.sendNow`
from it is refused regardless.

### Send now

`requests.sendNow` `{requestId}` asks that a message the person sent be typed now instead of
waiting out the Digest hold. Only the owner's own paired browser may call it, and only for a request
this device sent; anything else is `REMOTE_SCOPE_DENIED` and Core is never asked. Remote carries the
ask: it resolves the person through `user.identity`, calls Core's `requests.sendNow` as that identity
and reads `requests.show` back. Core alone decides whether it may be sent and does the typing.

The reply is `{state, requestId, reason?, reasonText?, messageState?}`. `reasonText` is Core's own
sentence for `reason` (the table in [Send now](request-response-v1.md#send-now)),
forwarded as it is when it is one plain line of at most 256 bytes and left out otherwise, so no client
keeps a table of codes. It travels with Core's codes only (a refusal, or `DELIVERY_UNCERTAIN`), never
with a failure on this side, and `REMOTE_SCOPE_DENIED` has none. `state` is:

- `sent`: Core typed it. `already`: it had reached the agent, and nothing was typed again.
- `refused`: nothing was typed; `reason` is Core's code (`SEND_NOW_*`, `DELIVERY_AWAITING_APPROVAL`,
  `DELIVERY_CHANNEL_UNAVAILABLE`, `PANE_IN_MODE`).
- `unconfirmed`: it may have been typed: `DELIVERY_UNCERTAIN`, or the call to Core failed on this
  side after the person was resolved (a timeout, an interruption, an I/O failure or an unreadable
  answer: `REMOTE_CORE_UNAVAILABLE`, `REMOTE_CORE_UNCERTAIN`, `REMOTE_IO`). Read `result` before
  asking again; Remote never retries.
- `unavailable`: nothing was typed: the person could not be resolved, or Core answered with some
  other error.

No journal row is kept; a repeat is answered from Core's own state, and the audit row
(`requests.sendNow`, the request as its resource) is written with the call's fence.

### Terminal sends

`terminalSends.list` `{}` and `terminalSends.answer` `{sendId, allow}` let the person answer a
line an agent asked to type into a member's terminal from a paired phone or browser
([Terminal sends](extension-api.md#terminal-sends)). Only the owner's own paired browser with the
`talk` scope may call either; any other grant, an extension principal or a link holder gets
`REMOTE_SCOPE_DENIED`, and Core is never asked. `capabilities` lists both only for that grant.
Remote forwards the list unchanged. For an answer it adds `via`, this device's name, so the card
shows where it was answered; an input with any other field is refused before Core is asked. Core
answers each send once and rechecks its expiry, the terminal and the member that owns it before
typing. A repeat, including a retry after an unknown outcome, is `TERMINAL_SEND_NOT_OPEN`; read the
list or `requests.show` for what happened. No journal row is kept, and the audit row
(`terminalSends.answer`, the send as its resource) is written with the call's fence.
`terminal.command.run` and `forms.answer` stay unadmitted.

### Browser use and audit

The trusted UI that sends (the add-on shell, or an extension's trusted parent chrome on the door)
owns recipient selection, final message formatting and exact preview. It shows all characters, with
a separate escaped view for hidden controls; the SDK signs those same frozen bytes without adding
text after preview. Agent/content changes explicitly create new intent. Render replies and check
captures as inert plain text, not HTML. Core preserves stored message and applies its public
size/`!` transport protection; explain that adaptation, do not silently rewrite the reviewed
message. Refuse credentialed URLs rather than secretly dropping fields from the preview.

Effect signing is allowed only from trusted UI after an explicit gesture. An existing paired key
may sign bounded `session.open` re-admission without another gesture, from the same trusted
same-origin chrome; this cannot authorize an effect or widen a grant. The explicit gesture may authorize bounded
own-state/reply observation while its UI remains active; closing observation never cancels
recipient work. The add-on has no externally_connectable, page-message signing, external message
handler, remote scripts, content-script credentials or broad page scraping. Shell permissions are
activeTab, scripting and contextMenus. Popup capture and browser contextMenus.onClicked are the only
entry points. Background hands transient capture and frozen intent to the popup through
extension-owned IndexedDB; page messages cannot initiate that handoff. Exact door host permission is
added for real SDK integration. Worker restart loads CryptoKey and frozen IDs from IndexedDB,
creates a new session and recovers operation state before any explicit retry. Never automatically
resend.

One narrow exception to the gesture rule is `tmt-ext-cert-v1`: the browser SDK may certify an
extension key without a gesture, for example on an extension's first use. The SDK takes the
extension name from the door's mount mapping for the calling page, never from a caller argument or a
visible path segment, so a page certifies keys only for its own extension. It runs only in
same-origin trusted extension code: `/sdk/remote-v1.js` loads only into trusted extension chrome,
and sandboxed opaque-origin renderer frames never load it or reach the device key. The SDK signs a
new certificate on every call, using the same device key and the current `issuedAtMs`; certificates
are not cached. Each certificate carries `issuedAtMs`, and verifiers enforce their own freshness
policy. The certificate exception never authorizes operations; paired-key `session.open` re-admission
follows the bounded same-origin rule above.

Remote keeps files only in its own subtree of the data root reported by `tmt api` operation
`storage.root`, with owner-only directories, 0600 secret/state files, no-follow bounded
regular-file admission and durable atomic state replacement. Never rewrite core DB/config or
provider settings. Local append-only audit records time, device/request/operation IDs, resource
UUIDs, digest, grant revision, decision and sanitized code before effects and outcome afterward.
Audit metadata never confers authority.
Never log code, MAC, signature, private key, session token, message/reply, check capture, URL/title
or reply receipts. It is not tamper-proof against the OS user or secure erasure. Audit failure
before effect refuses; after an effect it preserves partial/uncertain recovery.

Default budgets: 120 authenticated calls/device/minute, 20 new sends/device/minute, 16 outstanding
held intents/device, and 60 approvals/recipient/minute. Send counters persist across restart.
Unauthenticated edge traffic is globally bounded to 20 attempts/minute and 32 concurrent
connections. With `--tls direct`, one peer (an IPv4 address or an IPv6 /64) holds at most 8 of those connections
and makes at most 5 of those attempts. With `--tls proxy` every peer has the address of the proxy, so the proxy must
limit slow, idle and repeated connections itself. Rate/quota refusal is explicit and creates no hidden queue. Bound storage/counters;
cannot-write/over-capacity fails closed before effects.

Message errors are signed `{error:{code,message},operationId?}` responses after authentication.
`REMOTE_INPUT_INVALID`, `REMOTE_SCOPE_DENIED`, `REMOTE_REPLAY`, `REMOTE_INTENT_CONFLICT`,
`REMOTE_CLOSED`, `REMOTE_GRANT_CHANGED`, `REMOTE_SERVE_STOPPED`, `REMOTE_GRANT_EXPIRED`,
`REMOTE_INPUT_TOO_LARGE`,
`REMOTE_RATE_LIMITED` (optional retryAfterMs),
`REMOTE_CURSOR_EXPIRED`, `REMOTE_CORE_UNAVAILABLE` and `REMOTE_STATE_UNAVAILABLE` have the rules
above. Unsupported operation/profile/binding is REMOTE_INPUT_INVALID. Preserve permitted core
resource/errors, not a conflicting exchange engine. Pre-auth rejection is generic and cannot
authorize retries or reveal grants.

### Provisioning on start and pair

`tmt remote start` mounts every enabled extension and prepares its relay namespaces and owner-machine
bridge, and pairing a device makes it known to every mounted extension through the device context.
No extension adds its own sign-in, pairing, bridge enrollment or machine grant step. An extension
asks for an extension key certificate silently on first use.

### Current implementation and migration

Implemented today: a loopback door with human background startup and foreground JSON compatibility,
pure `local-v1` canonical envelope framing,
`tmt-device-pair-v1` enrollment and possession builders, pairing-code text decoding, four-word
fingerprints over the pinned list (bitcoin/bips `ce1862ac` `bip-0039/english.txt`, SHA-256
`2f5eed53a4727b4bf8880d8f3f199efc90e58503646d9ff8eff3a2ed3b24dbda`, committed as
`extensions/tmt-remote/assets/bip39-english.txt`), strict Ed25519/HMAC
verification and `K_response`/`serverProof` derivation in Rust, and the matching TypeScript
builders. Their fixtures
are regenerated from the independent oracle (#1039); the superseded M1 enrollment vectors are
removed and envelope bytes are unchanged. The pairing ceremony is implemented through
`tmt remote pair` and `/remote/pair`: one offer per run, the owner's terminal confirmation, the default
grant and the receipt with `serverProof` (#1039). Door sessions (`session.open` on `/append`, the
mount-space cookie and the device context it carries to mounts) and local `tmt remote members`
reads and revision-fenced effects are implemented. Local rename and level-triggered device events over mounted
extension sockets are implemented (#1100). The device SDK in `remote-client` (non-extractable WebCrypto device
key, pairing client with `serverProof` verification, `session.open` client and `tmt-ext-cert-v1`
certification) and the Rust and Python certificate vectors are implemented, as are the remote-served
pairing page, `/sdk/remote-v1.js` and `/sdk/mount` (#1039).

Colab's working loopback door, sign-in and sync transport code relocates into `tmt-remote` as the
local door, device sign-in and relay where it meets this contract, rather than being rewritten. The
relocated door and `/r/<prefix>/x/<extension>/` route mounting are implemented (#1039), with only
colab allowlisted. Colab serves only its owner-only socket and has no door of its own; an owner
session's device context reaches it through the mount (#1039).

Core recognizes Remote through the shared native installer. Installation does
not start `serve`, pair a device, grant operation authority or change
`<dataRoot>/remote/` state. Archive publication remains separately gated.

### Conformance and acceptance

Later fixtures pin canonical envelope/enrollment bytes and SHA-256 digests, Ed25519 public/signature
encodings, full MACs, four-word indexes/list digest, extension key certificates, stream cursors and
expected refusals with source/version provenance. Consume independent
[RFC 8032](https://www.rfc-editor.org/rfc/rfc8032#section-7.1) and
[RFC 4231](https://www.rfc-editor.org/rfc/rfc4231#section-4) vectors. Use a third implementation to
establish application canonical-byte expectations, never the product itself. Native/browser build
canonical bytes independently; Chrome non-extractable key signs → Rust verifies and fixture-native
key signs → Chrome verifies. Compare exact deterministic signatures/MACs too.

Use valid positive controls and single-condition negatives: changed logical op/
payload/audience/origin/time/sequence, changed decoded-payload whitespace, wrong/weak/noncanonical
key, out-of-range scalar, malformed base64url/lengths, bad MAC/challenge, three attempts, no
terminal confirmation, expired or revoked grant, stop, cross-device IDs/cursors and altered retry
intent. A `direct` grant reaches core exactly once per operation ID; a `hold` grant has no core
mutation or pane input before approval; an allowlisted grant refuses other agents; a grant with a
time limit refuses after it and one without never expires on its own. Delivery to an enrolled pane
is covered by core's no-paste tests, not re-implemented here. Test duplicate append, subscription
catch-up/reconnect, ack idempotency/isolation, cursor expiry/capacity, concurrent revoke/dispatch,
crash before/after core acceptance, no repeated wake and no automatic new ID. Extension tests cover
route isolation by prefix, device-context forwarding, admission-hook refusal before durable relay
state, revocation closing live subscriptions and a non-owner principal refused every operation.

Real MV3 Chrome 137 and current stable prove generate/store/reload/sign across worker suspension,
private export/wrap denial, public export, exact Origin, no-gesture/page-message refusal, exact
preview and inert/empty final rendering. Shell stubs are UI evidence only, not crypto/server
acceptance. Isolated real core/remote binaries, HOME/XDG/keys/browser profile, private tmux and
deterministic mock agents prove the integrated flow. Docker uses network none/internal loopback; no
host CLI fallback, real model/account/relay/credentials. Forced exit/timeout/assertion failure must
stop/reap listener/child/tmux/socket/buffers; run lifecycle acceptance twice and retain evidence on
cleanup failure.

## Extension channel API

Remote owns device context, certificates, events, mounting and the local object channel.

**Device context.** On loopback, a request or upgrade from a paired owner device reaches the extension with
authenticated device context `{deviceId,kind,origin,name,publicKey,owner:true,grantRevision}`.
Remote forwards the grant’s raw 32-byte Ed25519 device key as canonical unpadded base64url.
A request without an owner-device session arrives without device context.
Extensions learn the current principal from the forwarded device context on each request
(`tmt-device-context` on the local door). A page that needs the principal asks its own extension
backend, as Colab does through `/api/session`; the browser SDK does not expose the principal.
Extensions also receive the device events defined below (for example to drop a device's extension
key or rotate page epochs). An extension that needs
its own keys generates them on the device and asks the device key to certify them: the device signs
LP(`tmt-ext-cert-v1`) || LP(extension) || LP(purpose) || LP(raw extension public key) || LP(decimal
issuedAtMs), where extension is its mounted name (a lowercase ASCII letter, then lowercase letters,
digits or hyphens, at most 32 bytes) and purpose is `sign` or `enc`. The certificate binds an
extension key to a device; it grants no remote authority by itself, and extension cryptography stays
owned by the extension. The extension verifies it against the `publicKey` of a device context with
the matching `deviceId`.
Revocation does not change the mathematical validity of a retained certificate signature;
the certificate grants no live authority. A revoked grant loses its forwarded owner-device
context and cannot reopen a door session. Extensions learn revocation from the durable
`device.revoked` tombstones below and own their device-bound key cleanup and revision handling.

**Device events (local).** Remote delivers one channel to each mounted extension using ordinary
HTTP/1.1 `POST /.tmt/remote/device-events` on that extension's existing owner-only
`<dataRoot>/<extension>/door.sock`. This path is extension-local, outside its browser routes.
Mounts refuse the entire `/.tmt` subtree, including
`<prefix>/x/<extension>/.tmt/remote/device-events`, with 404 before forwarding. The callback carries
`tmt-device-event: 1`, `Content-Type: application/json`, one `Content-Length`, `Connection: close`
and the usual remote-set `tmt-mount`. Browser request headers never forward `tmt-device-event`;
extensions trust a callback only on the owner-only socket with that exact remote-only header and
reserved path. The header alone is not authority on a browser-facing transport. Remote validates
the socket and its directory's ownership, private permissions and no-symlink rule exactly as for
route mounting. No browser route, device session, signature, credential or new listener is added.

The body is exactly one strict UTF-8 JSON object, with no duplicate or unknown fields:

- `{"type":"device.revoked","deviceId":"<device UUID>","grantRevision":N}`.
- `{"type":"device.renamed","deviceId":"<device UUID>","grantRevision":N,"name":"<current name>"}`.

`deviceId` is the grant's `clientId`, a canonical lowercase UUIDv4. `grantRevision` is the positive
JSON integer grant revision (at most 2^53-1). Names follow the existing 1–64 nonblank UTF-8 byte,
no-control rule. Extensions reject unknown types, extra or missing fields and invalid values;
`name` is present only for `device.renamed`. These events convey device state, never agent work
or extension membership authority.

Delivery is level-triggered from durable grants, without a journal or cursor. Each sweep sends a
revoked tombstone for every disabled grant and the current name for every other grant, including
the initial name at revision 1. Intermediate renames may coalesce. Tombstones are retained, so a
revocation while an extension or remote is stopped is replayed on recovery. Remote starts with a
full sweep and repeats successful sweeps every five seconds, also covering a restarted extension
at the same socket. A committed revoke or changed rename wakes the worker immediately. Each
request has a one-second total connect/write/reply-head deadline; a joined worker performs socket
I/O outside the grant lock and local mutation acknowledgment.

Only a valid 2xx response acknowledges an event. Every other status, missing or unsafe socket,
connection failure, timeout or malformed response retries current durable state with bounded
backoff (1, 2, 4, 8, 16, then at most 30 seconds); a committed mutation wakes that wait too.
An extension acknowledges only after applying or durably recording the event. Lost replies and
successful periodic replay can duplicate events. Extension consumers therefore apply revisions
idempotently per `deviceId`: an equal revision causes no repeated authority effects; a name
snapshot may update presentation at the same revision. An older authority event never undoes a
newer one. A revoke at revision N wins over any rename at a lower revision.
Consumers retain the applied revision with device-bound state; they must not rotate epochs again
for a replayed revoke. Delivery is asynchronous: remote revokes authority and ends sessions before
acknowledging the local command, while extension cleanup may still be awaiting recovery. A rename
of a revoked device refuses, so its tombstone cannot become a name event.

`tmt remote members rename-machine <clientId> <name>` changes presentation only, preserving the device ID,
key, authority revision, Sessions, cookies and held work. A changed name wakes the device-event
worker without ending transports; repeating the current name is a no-op. Both rename and revoke
work through serve's control socket when running, or directly under the serve lock when stopped.

**Route mounting.** The door mounts each enabled, owner-installed extension under
`/r/<prefix>/x/<extension>/`, inside the machine's route prefix, forwarding HTTP requests, static
assets and WebSocket upgrades to the extension process over an owner-only local socket in the
extension's data subtree, together with the device context. Remote owns Host, Origin and CSRF
admission, framing and connection/body limits. A request to a non-public mount route or a door
`-/` route (one that may carry the mount-space cookie) is 403 unless its `Sec-Fetch-Site` is
absent, `same-origin`, or `none` on a GET without an upgrade; `same-site`, `cross-site` and
repeated values refuse. The extension owns its responses, content security
policy and headers. All mounted extensions share one browser origin and therefore one browser trust
domain; mounting is limited to owner-installed extensions, and untrusted content renders only in
sandboxed opaque-origin frames. There is no mount space at the door root: `/x/` answers 404 without
a redirect; only the explicit public short entries below forward at the door root.
Page URLs contain the prefix, so a mounted reply keeps
the door's `Referrer-Policy: no-referrer` unless it narrows it to `same-origin`; any other policy is
dropped. The door is loopback-only. Upgraded
WebSocket tunnels do not use the door's edge connections, so open pages cannot starve remote
operations, pairing or page loads. Each mounted extension has its own tunnel cap and idle bound: a
tunnel with no bytes in either direction for the idle bound is closed, and an upgrade beyond the cap
is refused with HTTP 503 and `Retry-After` before it reaches the extension. An extension keeps one
WebSocket per page and reconnects after an idle close or a refusal.

On a mounted WebSocket upgrade, the door forwards the client's `Sec-WebSocket-Protocol` value
unchanged, including every offered subprotocol in its original order, and returns the extension's
selected `Sec-WebSocket-Protocol` value in its `101` response unchanged. These values may carry
extension-issued bearer tokens; the door never logs, audits or persists them. On every mounted
request, including upgrades, client-supplied `tmt-device-context`, `tmt-device-event`, `tmt-mount` and `tmt-origin`
headers are stripped. Only the door sets these headers: `tmt-mount` identifies the actual mount,
`tmt-device-context` requires an authenticated owner-device session on loopback, `tmt-device-event`
is reserved for the local callback above, and `tmt-origin` is the origin of an object-channel tunnel, below.

Design uses Colab's existing mounted path `/r/<prefix>/x/colab/design/…`, forwarded
as `/design/…` to the same admitted Colab socket. There is no `/x/design/` extension
alias, additional public-reader entry or new socket. Root Design app documents use
the same static shell/pair bootstrap as Colab; content remains behind the existing
mounted owner context and Colab admission. Cookie scope, pairing, session framing,
forwarded-header filtering and CSP are unchanged.

### Local connection diagnostics

The running door keeps the last 50 Colab tunnel observations in memory. An established
upgrade reports elapsed admission and upgrade times. A close reports the observed transport
outcome, the first observed Close frame's side and numeric code when present, and ages of
observed extension Ping and browser Pong frames. The observer never affects forwarding and
never retains close reason text, application payloads, URLs, identifiers or credentials.

The trusted Colab tab keeps up to 50 recent fixed-category drop and recovery observations.
A dropped connection records one event. A local recovery close records the client side
and its known category, including offline; a socket event alone leaves the initiating side
unknown. The numeric code is present only when a CloseEvent supplied it. The door's
Close-frame observation remains the source for which endpoint sent a frame first.
Once a recovered view has had a chance to paint, the tab schedules one best-effort report
in a later task. It reports the current window through a bounded JSON POST to `/r/<prefix>/x/-/diagnostics`
on its own loopback origin. The door requires the exact Origin and a current owner-device
session, accepts at most 8 KiB and 50 typed events, and replaces the previous tab report on
success (204 with no body). Reporting does not extend the session’s idle lifetime. There is no
HTTP read route or persistence. Unobserved causes stay unknown.

`tmt remote diagnostics --since 30m --json` reads both windows through the owner-only control
socket, with `{"op":"diagnostics","sinceMs":1800000}`. It returns `door` and `tab` arrays and
the requested `sinceMs`, with only observations in that interval. The positive window is
bounded to 24 hours. The export neither starts serve nor opens storage.

### Module descriptions and composed shell

`-` is reserved and can never be an extension or mount name. The door handles
`GET /r/<prefix>/x/-/shell` before extension lookup; it is not forwarded. It requires
an existing live owner-device session, rechecked after composition, and uses the existing
mount-space cookie. Missing or ended authority receives the generic 404. Display data grants
no page, operation or sending access.

On demand, Remote asks each enabled extension on its admitted owner-only mount socket:
`GET /.tmt/remote/describe`, with `tmt-describe: 1` and
`tmt-describe-features: modules, home, page`, the actual `tmt-mount`, the door's
`Host`, no body and `Connection: close`. Browser traffic cannot reach the `/.tmt` subtree
or supply the callback marker. A callback has one second for connect/write/read and a
16 KiB body cap; only HTTP 200 with `application/json` is admitted.

The entire UTF-8 JSON object must match version 1; unknown or duplicate fields, missing
required fields, explicit null optionals, invalid strings or exceeded bounds refuse the
whole answer. Its fields are:

- `version: 1`.
- `rail: {label, icon, path, order}`: label 1–16 Unicode scalars; order 0–999.
- `menu`: up to 24 `{id, label, path, group?, count?}` items; label 1–40 scalars,
  group 1–24; count is `{value, kind}` with integer value 0–9999 and kind
  `needs-you` or `plain`.
- `settings`: up to 16 `{id, label, path}` items, label 1–40 scalars.
- Optional `needsYou`: integer 0–9999, equal to the module's own in-app Needs-you
  number. Absent means unknown and shows no badge; explicit null is refused.
- Optional `home`: up to eight `{id, title, path}` items, title 1–40 scalars.
- Optional `pageRoute` is a boolean. Only send it when the door requests `page`.
  True advertises the `/page` route. It grants no access and stays out of the shell response.
- Optional `homePage`: one path, under the same path rules, to the page the module offers as Home
  (#6474). Remote resolves it under the module's own mount, so it never leaves that mount. An
  extension includes it only when the request's `tmt-describe-features` contain `home`, since an
  older Remote refuses the whole answer for an unknown field. A module that sends it claims
  Home; the browser opens it only when exactly one module claims Home.
- Optional `modules`: at most one extra `{id, rail, menu, settings, entry?, rootAppFamily?}`. It uses
  the same field rules and bounds as the primary, including link-only fallback for
  an invalid entry. It has no `version`, `needsYou`, `home` or `homePage`. An invalid extra or
  explicit null refuses the entire answer; the combined body retains the 16 KiB cap.
  An extension includes this field only when the request's `tmt-describe-features`
  comma-separated tokens contain `modules`; otherwise it returns the exact old
  primary-only answer, so older Remote versions continue to admit it. Older
  extensions may ignore the header and return their unchanged primary-only answer.
  This compatibility promise covers primary-only descriptions. An older Remote rejects
  the whole description (including its primary rail) when an extra carries
  `rootAppFamily`; these module descriptions require Remote with
  root-family support. No new feature token or compatibility mapping is used.
- Optional `entry`: the path of the module's web app script, ending in `.js`. An entry that is not
  a valid path or not a script is dropped and the rest of the description stands; the app then
  offers the module's link instead of mounting it.

IDs match `[a-z0-9-]{1,32}` and are unique within their list. Labels contain no controls
or bidi controls and are text, never markup. Icons are names from `house`, `file-text`,
`monitor-smartphone`, `users`, `chart-column`, `search`, `settings`, `box`, `palette`; an unknown
lowercase alphanumeric/hyphen name falls back to `box`, never an SVG or URL. Paths match
`^/[A-Za-z0-9._~/-]{0,255}$` with no `..` segment or `//`, query, fragment, URL or
escape. The door resolves paths inside that module's own mount, never another module,
with one declared navigation exception: an extra's optional `rootAppFamily` is one
absolute segment `/[a-z0-9-]{1,32}`, without a trailing slash. It cannot claim the door's
reserved roots (`page`, `colab`, `remote`, `digest`, `settings`, `sdk`, `x`, `r`, `read`,
`pair`, `p`, `join`); `/__` and other nonmatching segments are invalid too. Invalid claims
refuse the whole description. If multiple live descriptions claim the same family,
none receives that root: their extra navigation stays mounted and the composed claim
is omitted. An admitted extra's rail, menu or settings path in its own family resolves
at the door root, with the suffix grammar and bound above. Other navigation stays
mounted. Every script `entry` remains inside the same extension's primary mount;
this exception grants no script, session or content authority. Fixed door routes always
take precedence over a declared family, including routes added later.

Root-page admission and `/sdk/mount` derive ownership from the same bounded local
describe snapshot, cache age and socket-incarnation fence as composition, with no
separate registry or persistence. A cold lookup waits at most the existing 300 ms
composition bound, then fails closed if no admitted claim is available. Missing,
expired or conflicting claims never guess an extension. These display-only callbacks
carry neither a browser cookie nor device context; the composed shell endpoint still
requires its live owner-device session. Root GET/HEAD returns only the static shell,
under the same CSP and Origin policy. Pairing, cookie scope and mounted content
admission remain unchanged.

The composed answer is `{version:1, modules:[{extension, module?, rail, menu, settings,
needsYou?, home?, homePage?, entry?, rootAppFamily?}], machineName?, role?}`.
The optional `machineName` is the configured Remote display name, with the shared
same nonblank, control-free, 64 UTF-8 byte bound. The network entry always sends it: without a
configured name it is the first label of the public origin's host. The optional `role` is the admitted
browser's current member role (`owner` or `user`), read at the session recheck.
Unknown fields are omitted individually. Both are display data confined to the
admitted shell answer. Public pairing and bootstrap responses carry neither field.
The primary has no `module` field; an extra has the
same `extension` and `module` equal to its `id`. The pair is unique. Remote adds
its own primary and sorts by rail order, extension name, then primary before extra.
Only the declared navigation exception above leaves the same extension mount. Extras share their extension's
one callback, cache age and socket-incarnation fence; removal or expiry removes
both. Primary-only module composition stays byte-identical. Extension-wide consumers
(Needs-you, Home cards, search transport and primary Colab discovery) select the primary,
never an extra. An extra root route loads only its described extra's script, confined using
that extension's primary mount, without a primary-script fallback.
After the existing authority checks, every due callback starts in parallel; composition
waits within one 300 ms deadline, not one wait per extension. This budget covers module
composition, not authority checks, which retain the blocking behavior of mounted routes. A successful answer is fresh for five seconds; a last good
answer remains usable for at most 30 seconds. Missing, unsafe, slow, malformed or
unknown-version answers never renew it. There is at most one in-flight callback per
extension; late results are cache-only, fenced to the socket incarnation. No retries,
poller or persisted cache exist; serve stop joins the finite workers. The browser shell renders
labels as text and resolves nothing itself; root navigation follows the
[public browser routes](#public-browser-routes). Remote displays extension-supplied card text,
including local page titles, as opaque display strings. It never parses, derives, stores or
forwards them beyond the owner-device shell answer. A module returns titles only for content its
owner can already read, and omits the title otherwise.

**Relay.** A mounted extension can serve its own namespaces behind its WebSocket. Remote splices
bytes, and the extension owns admission and content.

**Operations and agent status.** Extensions send agent work only through
[Operations](#operations) with the device context of the user who acted, a caller-frozen operation
ID and exact bytes. Comments, sync, replay and rendered content never dispatch. An extension ledger
maps onto the operation receipts and `operation.show` found/not-found recovery; results are
readable only for operations its device owns. Agent delivery status comes from `agents.list`.

Only paired owner devices can call local operations. A request to a mounted extension without an
owner-device session carries no device context. The extension authenticates it (for example by
link-key possession or a member device signature) and attributes it as `{principal,owner:false}`.
That principal can use only the routes and namespaces the extension admits and receives no
operation scopes.

**Members' own agents.** A non-owner member may ask agents only on their own machine, never the
owner's. The member's browser holds a device paired with the member's own machine, and the ask
travels as an ordinary operation from that device to that machine under that machine's own grant.
The owner's machine never executes it, and page membership adds no operation scope anywhere. The
extension records the ask and the reply in the shared resource, attributed to the asking member and
to the answering agent and machine. Everyone who can see that resource sees them, like comments.
Visibility is the extension's rule, not a remote grant.

### Owner browser reads

Four owner-session, read-only door GETs give the browser Core's settings, and Digest web its limit history, usage, and savings with their interval simulation. They reuse the
public JSON the terminal already reads; they add no grant, scope, pairing rule, write or push
channel, and dispatch stays unreachable from them. They are siblings of the composed shell's
`GET <prefix>/x/-/shell` and share its admission:

| Route                             | Reads (fixed argv through the supplied `tmt`, no generic command endpoint)        |
| --------------------------------- | --------------------------------------------------------------------------------- |
| `GET <prefix>/x/-/limits`         | `ops limits --json`                                                               |
| `GET <prefix>/x/-/config`         | `config ls --json`                                                                |
| `GET <prefix>/x/-/digest/<range>` | `digest usage report --since <range> --json`, with `<range>` `24h`, `7d` or `30d` |
| `GET <prefix>/x/-/digest/savings/<range>/<interval>` | `digest decisions --report --since <range> --recompute <interval> --json`, the same ranges, `<interval>` `2m`, `5m`, `10m` or `15m`; never `--flush-count` |

The range and interval are path segments because the edge target grammar admits no query string beyond its two
fixed forms; any other path, a bare `/digest` or `/digest/savings`, a savings range without an interval, an unknown range or interval, another method or an upgrade is the
generic 404 (a query string is refused by the edge before any session check). A
`Sec-Fetch-Site` other than absent, `same-origin` or `none` is 403 (Route mounting). A request
needs a live owner-device session (the mount-space cookie); the
same device and grant revision are rechecked after the read and a changed or ended session gets the
generic 404, never the data. Replies carry the door's security headers (`no-store`, `nosniff`).
Remote reaches Ops and Digest through the public CLI only, with no crate or state-file dependency.

Every answer is HTTP 200 with one JSON document:

```
{"version":1,"state":"ok","observedAtMs":<ms>, ...payload}
{"version":1,"state":"unavailable","observedAtMs":<ms>,"reason":<reason>}
```

`reason` is one of `not_installed` (the extension command is absent: a fixed argv exits with
`USAGE_ERROR`; an Ops without `limits` is also absent), `core_unavailable` (spawn, interruption or I/O failure), `timeout`, `read_failed`
(non-zero exit, output that is not one JSON document, an unexpected `version` or, for Digest, a
report for another range, and for the simulation `members` that is not an array, `total` that is not an
object, or a `recompute` whose `intervalMs` is not the route's or that is not `estimate: true`), `too_large` and, for limits only, `not_sampled` (the board has kept no samples). An unavailable read is never an empty list and never
sample data; each reason is one empty state in the web app, and a client treats an unknown reason as
a generic unavailable. `observedAtMs` is the owner's clock when the read finished.

**Settings payload** (`state:"ok"`): `groups[]` of Core's
[settings catalog](extension-api.md#settings-catalog), in its order and words, for the
owner's settings page. Each group keeps `id`, `title` and `advanced`. Each setting keeps the
members that describe it and its value for every folder: `key`, `title`, `summary`, `applies`,
`caution`, `kind`, `choices`, `unit`, `minimum`, `maximum`, `default`, `defaultLabel`, `value`,
`valueLabel`, `changed`, `inactive`, `reason`, `command` and `filePath`. The door drops every
other member, so the file paths and a folder's own value stay on the machine. `invalid: true`
stands for Core's `problem`, whose text names a local path. The read changes nothing. A Core
without the catalog is `not_installed`.

The payload also has `writable` and `readOnlyReason`, the two members of the
[Core settings view](#core-settings), for the Session that asks: the keys that its browser may change
now, or an empty list and `local_cli_required`. Both only describe the present and authorize nothing:
`core.settings.set` checks everything again. The door computes them after each read with the same
check as `core.settings.show`, outside the part that requests share, so a withdrawn choice shows at
the next read. With them the settings page opens without a signed call.

**Limits payload** (`state:"ok"`): `limitHistory[]`, the weekly-limit samples the board keeps in its local cache,
as printed by `tmt ops limits --json` (a read-only command; it needs no Core and never writes): `provider` (a driver
ID), an optional `account` (`{key,label}` as Core names it in `rateLimits.account`, present only for an account
Core named; a client groups by `key`, never shows it, and ignores an entry whose `account` is malformed),
`windowMinutes` (10080) and `points`, oldest first, each `[observedAtMs, percentLeft, resetsAtMs]` with the
percentage rounded to two decimals; the reset time rides with every point because the kept 8 days can span two
windows. The cache has at most 8 drivers, at most 8 entries per driver (an account is an entry; the plain driver
counts as one) and 10-minute buckets, and the board samples only while it is open, so
history has gaps and a machine whose board never ran has none: that answer is `not_sampled`, never an empty list.
The short window is not served.

**Digest payload** (`state:"ok"`): `{since, report}` where `report` is the
[usage report document](../extensions/tmt-digest/contracts/usage-v1.md) unchanged. Digest keeps the
document's contents (names, UUIDs, token counts and content-free exchange metadata). The web app
derives a shorter window from the `24h` hourly `series`; there is no 5-minute read and no turn count.

**Simulation payload** (`state:"ok"`): `{since, interval, report}` where `report` is the
[delivery report](../extensions/tmt-digest/contracts/digest-v1.md#delivery-report) recomputed with
`interval` and the configured flush count, unchanged. Per member and in total it gives what was
measured: the messages delivered, the deliveries that took them, the measured and upper-bound saved
wake-ups, Core's wake-up turns, the delays and the estimated avoided cost, with each figure's own null and
reason. Beside them, each member's and the total's `recomputed` figures and the document's
`recompute` (`estimate: true`, with its notes) are an estimate, and the client labels them so: they
batch the window's measured arrivals at that interval without Core's readiness wait, so a recomputed
delay is a lower bound and compares intervals rather than predicting them. The report holds member
names, UUIDs, counts, times, settings and cost estimates, never message text. It prices from
Digest's cached or built-in table and never fetches or writes it, so a read from the browser causes
no network request and no write. Each member's `commands.set` and `commands.restore` are text the owner copies to a terminal; the door
runs no setting command and offers no write. The interval set is closed, so no request chooses an
argument.

**Bounds.** The door never schedules a read. One request at a time runs a given route; concurrent
requests wait for it (at most 12 seconds in total, then `timeout`), and a finished answer, ok or
unavailable, answers every request for the next 5 seconds, so any number of tabs cost at most one read
per route per 5 seconds. The settings answer is not kept: only requests that overlap share it, so a page that
is loaded again after a change shows the change. Nothing runs between requests and nothing is persisted. Each subprocess
captures at most 2 MiB of stdout; an answer is at most 256 KiB (settings), 512 KiB (limits) or 1 MiB (Digest) and a larger
one is `too_large`; each simulation shares the Digest cap, and each range and interval
pair is its own route. The browser refreshes Digest usage and the simulation it shows
every 60 seconds while the route is visible, backing off after failures. The SDK owns that timer
and stops it with the route; the door has none.

**Vectors.** [`owner-reads-v1.json`](owner-reads-v1.json) holds, per case, what the public commands
print and the exact answer, the reasons, the strings that must appear nowhere in an answer, the
paths that are no read (the generic 404) and the bounds. The Remote tests run every case through the
door's reader, check that no listed path is a read, and compare the reason set and the bounds with
the code.

### Local HTTP object reads (#6970)

A Local mounted extension may negotiate object-carrier version 5 for ciphertext GETs. It has the
version-2 object methods and adds `objects.mint-read`. A complete, generation-correlated
`unsupported-version` refusal permits a fresh ordinary local negotiation within the original
setup deadline. An I/O or malformed negotiation failure is unavailable, not legacy capability
absence. Frame and chunk bounds are unchanged.

`objects.mint-read` is observational, mounted-origin-only and uses the same exact immutable
object identity as reads. Input is `{object:{namespace,opaqueKey,policyInput,payloadSha256,payloadBytes}}`.
Acquire and Disclose carry the same input, and Disclose announces `{class:"minted-read"}`.
A successful result is `{result:"minted-read",id,proof}` with independently generated UUIDv4
values. Neither is persisted and neither grants a different origin access. The authority owner
binds the minted handle to the admitted reference, verified revision, epoch and live principal.
The Remote lease pins the committed object receipt to the handle and limits its lifetime to
at most 30 seconds. Failure uses the ordinary observational result codes.

Colab uses a single mint for an exact document-current or message attachment selector on a
mounted Local page. Negotiated batches remain limited to current document images. Only the
explicit `http-unavailable` result from the Colab carrier selects the object-channel range
path. A mint refusal, a failed GET or failed verification ends the read.

The browser uses a same-origin GET under the exact mounted extension's `objects/read/<id>`
route and sends `tmt-object-proof: <proof>`. Remote validates the two-part handle, expiry,
established origin/generation and session binding, and confirms the extension's current
reference fence before any metadata or bytes. The private extension check validates the
handle and proof from Remote without forwarding them back to the browser. The same scope
can reuse the permit until expiry while all authority fences continue to pass. During a response,
Remote checks the current origin before each bounded write and refreshes the extension fence
before disclosing another bounded window of bytes. Authority loss, unavailable checks, or an
expired handle stops delivery. Before the first byte, a check that could not finish is not a
refusal: Remote asks again every 50 ms, holding no lock or store lease, until it has an answer
or the GET's bound ends (15 s, or the handle's expiry if sooner). A refusal at any point answers
404. A read that never settles answers 503 with `no-store` and no body or reason; an unknown
handle or a wrong proof is always 404. The extension answers its check with 204, 404 for a
refusal, or 503 when it could not finish. A new GET, resumed range or conditional request
requires the same checks. No HTTP response supplies a naked path, object storage identifier, policy or key.

The response provides `application/octet-stream`, a strong quoted ciphertext digest ETag
and single-range support. A valid satisfiable range gets 206; an invalid, multiple or
unsatisfiable range gets 416. An exact matching If-None-Match can receive 304; a nonmatching
If-Range uses a full response. Conditions are applied only after authorization. The object
bytes are immutable; cache policy is private and revalidates. No credential or capability
appears in references, logs, telemetry or referrers. These capabilities publish no data-plane
authority for hosted storage.

### Object channel frames

**Status:** Remote ships the wire schema, Unix carrier, callback executor and lease-bound backend below.
The static production registry enables only Colab; no other extension declares objects, and no route, SDK setting
or user action enables them. Serve may open an empty ledger, but without a Colab adapter's current admission every
object operation is refused before a ledger effect. Transport-only negative fixtures do not establish Colab routed
acceptance: #1852 still requires Colab's upload/read proof on shipped binaries. Serve attempts each Local declaration
before door readiness. Failed startup setup and subsequent Local channel-loss events enter the same joined
reactivation queue without a browser demand. Failed recovery attempts back off from 1 s to a maximum of 30 s,
with the existing per-attempt deadline and capacity fences; success clears the timer, and shutdown stops and joins
recovery. Retries do not replay object operations or produce repeated warnings. Subsequently, a validated Local
websocket upgrade with an absent or ended channel joins one bounded reactivation attempt; healthy channels are unchanged.
Failure forwards the upgrade without an origin, preserving page sync; an extension that needs objects on such a
connection may reconnect after the 1 s cool-down, and each new upgrade joins a fresh bounded attempt. Assets and
status never trigger setup. New generations inherit no old origins; no object operation is replayed. On an opened
channel it answers `config` after current `acquire` and `disclose`
admissions, for a local-extension origin (the owner's limits) and for a mounted origin that stands (the reduced browser
limits, whether or not an owner session is bound). It also answers observational original-ID `status` and bounded raw-byte
`read` after fresh acquire and disclose admissions, with an exact current-context, metadata, cancellation and absolute
request-budget fence before disclosure. Original lookup is scoped by installed extension, caller transfer ID and actual
owner device, local extension or non-owner connection origin; a non-owner reconnect has a new scope. Status never adopts
or repairs an original. The service also answers `begin`, `part`, `commit` and `discard` through the existing local
backend algorithm after fresh acquire and effect admissions, then disclose admission for successful results. Later
upload callbacks use the scoped original's frozen input, and staging work clips its budget to the original expiry,
without renewal. A connection-scoped upload cannot be recovered after reconnect; its retained row stays charged and
bounded by staging expiry and quotas. A mounted request whose origin does not stand is answered `denied` without a
callback before an effect; loss after invoking a mutation is `unknown`. Requests, results
and admission replies carry no principal, role, permit, retry or scope: `method`, the result tag and the callback
identifiers are correlation only. An admit `context` states the owner device and grant revision as Remote established
them, for the extension's own decision; a browser or caller never selects it, and nothing in a context, identifier,
digest or origin grants authority or proves who may use a value.

**Legacy object framing.** A version-1 or version-2 frame is a 4-byte big-endian length (2 to 65,536) and that many bytes of one strict UTF-8 JSON object
without duplicate member names (compared after decoding escapes), unknown or missing members, trailing bytes, nesting
deeper than 8, or any number that is not an unsigned integer of at most 2^53-1 without sign, fraction or exponent.
Counters are canonical decimal strings spanning `u64`. UUIDs are lowercase version 4. Bytes are unpadded base64url
(canonical: no padding, standard alphabet or nonzero trailing bits), digests 64 lowercase hex digits, and every value
re-encodes to the same text. Structure faults (unknown or missing member, wrong JSON type, unknown `kind`, `method`,
origin kind, context kind, disclosure class or result tag) and value faults (a spelling, range or association outside its grammar) are distinct
classes. Encoding applies the same checks, in the canonical member order shown.

**Sync frames.** On carrier versions 3 and 4 a frame whose `kind` starts with `sync-` is a sync request, result or
interest notice. The same admission rules apply, with a body of at most 397,312 bytes. Every variant tag (`kind`, `method`,
`shape`, `mode`, `result`, `notice`) is exactly its string; a number or any other spelling is a structure fault. A variant
without members, such as the `changed` notice, carries no member other than its tag. Nullable members are always present.

**Legacy carrier handshake.** Remote opens the channel on an extension's owner-only `door.sock` with one HTTP/1.1 request and the
extension answers with one reply; nothing else is sent before the reply. This is not RFC 6455 and not the extension's
browser routes.

```http
GET /.tmt/remote/object-channel-v1 HTTP/1.1
Host: <the exact admitted mount host>
Connection: Upgrade
Upgrade: tmt-object-channel-v1
Content-Length: 0
tmt-mount: <the exact selected mount>
tmt-object-channel: <1 or 2>
tmt-object-generation: <lowercase UUIDv4 Remote just generated>
```

The acceptor requires this method, this exact path (a query is a different path), `HTTP/1.1`, and exactly these seven
fields, each once in any letter case and in any order, with these values; any other field (a cookie, `Transfer-Encoding`,
a `Sec-WebSocket-*` field, a device context, an origin), a repeat, a missing field, a nonzero length or bytes after the
head is refused. A head is at most 8 KiB and 32 fields. The reply is `HTTP/1.1 101 Switching Protocols` with exactly
`Connection: Upgrade`, `Upgrade: tmt-object-channel-v1` and the same `tmt-object-generation`, and no body; the initiator
refuses any other status, field or generation. Remote first offers version 2; only a failure before a complete reply
head permits exactly one fresh connection offering version 1, within the same absolute setup budget. No complete
reply head (including a refused status or 101) permits fallback. A failed second attempt returns the existing failure;
no downgrade is cached between connections. Acceptors admit either version and otherwise retain silent refusal. Every later frame names
that generation, and a frame of another generation ends the channel. The extension reads the head within 2 s and writes
the reply within 1 s, both clipped by the setup bound the caller holds.
An acceptor whose router already read the head, through the blank line and within the router's own bound, to dispatch
on its path applies the same checks to those bytes and writes the same reply, and bytes the router read after the head
are refused as pipelined. `Host` and `tmt-mount` are the same values the door sets on every request it sends that
extension on its owner-only socket: `Host` is the admitted door host, as in the device-events callback, and `tmt-mount`
is the actual mount name. The acceptor takes both from what the door already gives it, never from the request being
validated, so both ends compare equal values.

**Frame waits.** A frame is complete 2 s after its first prefix byte, with no renewal for partial progress; the length is
checked before any allocation. Waiting for a frame to begin has no bound of its own and ends on a byte, the end of the
stream, a stop request or the caller's deadline. A frame is written within 1 s. A partial prefix or body, an end of the
stream inside a frame, a stalled write or an invalid frame ends the channel; none is retried.

**Direction and correlation.** The extension sends requests and admissions; Remote sends results, admits and origin
states. Each end applies every frame, sent or received, to one ledger before it is sent or queued. Request and callback
identifiers are strictly increasing per issuer against a remembered high-water mark, so none is reused. At most 8
requests and 8 callbacks are outstanding per channel (32 and 32 per installation, counted by the caller's shared budget
and returned when a channel ends). A request has at most one callback outstanding and ends only with its result when none
is. An admit must name an outstanding request with the same method and transfer; an admission must name the outstanding
callback and its request; a result must repeat the request's method and transfer. A frame the local end may not send, or that the
ledger refuses, is returned to the caller with nothing written and the channel stays usable. A received frame the ledger
refuses ends the channel, so a duplicate, stale, mismatched or out-of-order frame never satisfies a successor.

**Bus.** One thread reads while callers wait, and reading a frame spawns no thread. Received frames wait in a queue of at most 8
frames and 524,288 bytes; reading pauses while it is full, and the peer's own write bound ends a peer that outruns it.
Frames received before a fault are delivered before it is reported. The first fault is kept and every later call reports
it. Closing, or dropping, shuts the socket down, wakes every waiter and joins the thread.

**Origins.** Remote sets `tmt-origin: <originId>` only on a WebSocket upgrade to an extension that declares objects and has
an active channel, exactly once, as one lowercase canonical UUIDv4 it just generated, and never on any other request. A
connection without the header never gets object work: the extension denies it and the browser reconnects. An origin is
Pending while Remote forwards the upgrade, is established only after the owner session is attached, the browser has its
`101` and the tunnel runs, and ends at the first close: a close that wins is never followed by `established`. Every
upgrade is a new origin, so a reconnect, including within the session's reload grace, gets a new id, and no object work
carries across origins. An origin belongs to one channel generation; ending or replacing the channel ends all its origins
and a successor starts with none. `originId` is not a capability: only the extension, on the private bus, can name it, and
Remote's registry, not any frame, is authoritative when a request arrives and when its result is about to leave. Origin
state frames are lifecycle notices written in order by one sender, with a bounded backlog (an `established` and a `closed`
per tunnel); a write that fails or stalls, or a backlog past its bound, ends the channel and with it every origin, so a
late `closed` is safe and nothing relies on one. Closing an origin never waits on a socket or on the session owner.

**Mounted origins stand only while Remote says so.** A request naming a mounted origin is answered `denied`, with no
callback, unless that origin is established on this channel generation in Remote's registry and, when an owner session was
attached to its upgrade, the session owner confirms that same session is still live with the same device and grant
revision (not ended, idle-expired, revoked or replaced); an unknown, pending, closed, other-extension or other-generation
origin, or a session owner that cannot answer within its short bound, denies. The `acquire` and `disclose` callbacks name
`owner-session` (with that device and grant revision) or `mounted`, never what the browser or the extension chose. The
origin is checked before `acquire`, again before `disclose`, and once more before the result leaves, so an origin that
closed or a session that ended meanwhile discloses nothing. Every mounted origin sees the reduced limits.

**Admission outcomes.** Remote asks the extension afresh for every request and remembers no decision for a later one.
Before an effect, `deny` is answered `denied` and an `unavailable` decision `unavailable`; neither, and no missing
answer, is ever treated as an allow. After a mutating backend call is invoked, lost authority, cancellation, a spent
budget or disclose deny/unavailable is bare `unknown` under the normal write bound, and the channel keeps serving.
There is no rollback, charge release or retry. Mutating backend invalid, conflict and capacity errors pass through
as their wire classes, without claiming storage is unchanged; missing, unavailable, cancellation and deadline are
conservatively `unknown` (not-found is read-only). Original-ID status observes the retained outcome. A request whose own 30 s is spent before a callback is sent, whether it waited in the queue or used its time
between the two admissions, is answered with bare `unavailable` under the normal write bound without that callback,
and the channel keeps serving. Config and observations share this rule: no late data; a spent pre-admission result write
also falls back to bare `unavailable`. A frame write failing after admission ends the channel. Only a callback
that was sent and is left unanswered past 5 s, or past the request's remaining time, ends the channel and sends no result,
because a result is refused while a callback is outstanding. A request is read by one dispatcher that never waits for a
decision, so decisions are delivered while workers wait for them.

**Request** `{"version":1,"kind":"request","generation":<uuid>,"requestId":<counter>,"origin":<origin>,"method":<method>,"input":<input>}`,
with `origin` either `{"kind":"local-extension"}` or `{"kind":"mounted","originId":<uuid>}`.

| `method`          | `input` members, in order                                                                   |
| ----------------- | ------------------------------------------------------------------------------------------- |
| `objects.config`  | `namespace`, `policyInput`                                                                  |
| `objects.begin`   | `transferId`, `namespace`, `opaqueKey`, `policyInput`, `payloadSha256`, `payloadBytes`      |
| `objects.part`    | `transferId`, `index`, `bytes`                                                              |
| `objects.commit`  | `transferId`                                                                                |
| `objects.status`  | `transferId`, `namespace`, `policyInput`                                                    |
| `objects.read`    | `namespace`, `opaqueKey`, `policyInput`, `payloadSha256`, `payloadBytes`, `offset`, `count` |
| `objects.discard` | `transferId`                                                                                |

`namespace` and `opaqueKey` are 32 bytes (43 characters). `policyInput` is opaque, at most 2,048 decoded bytes (the
bound of the backend's policy binding). `payloadBytes` is at most 12,582,912. `bytes` of a part is 1 to 32,768 decoded
bytes. `index` is any `u32`: it does not depend on the transport ceiling of 32,768 or on a smaller backend part size
(3,071 or u32 max are valid; 2^32 is not), and the backend alone enforces part order, full parts and the final
remainder. `count` is 1 to 32,768, and `offset` is below `payloadBytes` (an empty payload reads from 0).

Version 1 supports exactly the seven calls above, with unchanged bytes. Version 2 also supports:

| Method                     | Input members                                         |
| -------------------------- | ----------------------------------------------------- |
| `objects.remove-namespace` | `namespace`                                           |
| `objects.usage`            | `scope`: `extension`, or `namespace` plus `namespace` |

Both calls require a local-extension origin. A mounted origin is denied before callback, effect
or disclosure.
Callers check the negotiated link's support before any of them; an unsupported call is never written on an older version. A link without the call
link reports: "Restart Remote serve to enable this (tmt remote stop && tmt remote serve); if it still
fails, upgrade Remote." Support comes only from the negotiated link, never an installed receipt or CLI.
Removal is idempotent for unknown or already removed namespaces. It commits the existing namespace fence, drains
in-flight work and retains deleted original identities; a loss after invocation is `unknown`, without replay or rollback.
Usage is the existing ledger projection for the selected namespace or this extension, never the installation; its charge is rounded payload plus retained records and fences, plus the fixed tree base once if any namespace exists
for extension scope, not “bytes stored”; cleanup-pending bytes stay charged until removal is confirmed.
**Result** `{"version":1,"kind":"result","generation":<uuid>,"requestId":<counter>,"method":<method>[,"transferId":<uuid>],"ok":{...}|"error":{...}}`
has exactly one of `ok` and `error`. `transferId` repeats the original transfer on every result and error of `begin`,
`part`, `commit`, `status` and `discard`, and is absent for `config`, `read`, `remove-namespace` and `usage`. `ok` carries a `result` tag:

| `result`    | Further members                                                                                               | Answers                      |
| ----------- | ------------------------------------------------------------------------------------------------------------- | ---------------------------- |
| `config`    | `projection` (`browser` or `local`), `backend`, `capabilities`, `limits`                                      | `config`                     |
| `pending`   | `nextIndex`, `received`, and `expiresAtMs` only for `status`                                                  | `begin`, `status`            |
| `progress`  | `nextIndex`, `received`                                                                                       | `part`                       |
| `committed` | `opaqueKey`, `payloadSha256`, `payloadBytes`                                                                  | `begin`, `commit`, `status`  |
| `state`     | `state`: `expired`, `discarded`, `unavailable`, `unknown`, `notObserved` (`discard` answers only `discarded`) | `begin`, `status`, `discard` |
| `read`      | `offset`, `totalBytes`, `bytes` (0 to 32,768 decoded bytes, within `totalBytes`)                              | `read`                       |
| `removed`   | none                                                                                                          | `remove-namespace` |
| `usage`     | `chargedBytes` (0 to 2^53-1), `entries`, `activeUploads`, `retainedIdentities` (each a `u32`)                 | `usage`                      |

A pending `status` answer carries the actual stored expiry; a pending `begin` answer has none and never invents one.
`config` shows the server-selected backend (`{"id","source":"default","editable":false}`), its three boolean
`capabilities` (`immutableCreate`, `chunkedRead`, `recoverByOriginalId`) and `limits`: `payloadBytes` and `chunkBytes`
(the backend's canonical part size, never clamped to the transport) for `browser`, plus `namespaceBytes`,
`extensionBytes` and `installationBytes` for `local`. An empty generic read or payload is valid and is unrelated to a
consumer's own envelope or authority.

`error` is `{"code":<code>}` with `denied`, `unavailable`, `invalid`, `conflict`, `capacity`, `not-found` or `unknown`,
and a `limit` member exactly for `capacity`: `namespace-bytes`, `extension-bytes`, `installation-bytes`,
`namespace-entries`, `extension-entries`, `installation-entries`, `active-intents`, `retained-extension`,
`retained-installation` or `requests`. `not-found` answers only `read`; `unknown` only `begin`, `part`, `commit`, `discard`,
`remove-namespace`, where an effect may have happened. No error carries message text or proves
that a possibly published effect did not happen.

**Admit** `{"version":1,"kind":"admit","generation":<uuid>,"callbackId":<counter>,"requestId":<counter>,"boundary":<boundary>,"context":<context>,"operation":<operation>}`
asks the extension to decide at one boundary of one request; `requestId` is the request's own counter. `boundary` is
`acquire` (before work starts), `effect` (before a durable change; only `begin`, `part`, `commit`, `discard`, `remove-namespace` have one)
or `disclose` (before a result leaves). `context` states how the request actually arrived, as the service established it
and never as a browser selected it: `{"kind":"owner-session","originId":<uuid>,"deviceId":<uuid>,"grantRevision":<n>}`
(`grantRevision` 1 to 2^53-1), `{"kind":"mounted","originId":<uuid>}` or `{"kind":"local-extension"}`. `operation` is
`{"method":<method>,"input":<input>[,"disclosure":<disclosure>]}`, and `disclosure` is present exactly at `disclose`.

For `config`, `begin`, `status` and `read` the admit `input` is the request input. For `part` it is
`{"transferId","index","length","retained"}` with `length` 1 to 32,768, and for `commit` and `discard`
`{"transferId","retained"}`; `retained` is what the transfer froze, `{"namespace","opaqueKey","policyInput","payloadSha256","payloadBytes"}`.
For `remove-namespace` and `usage`, admit input repeats the request input. Their disclose classes
are `removed` (with no further fields) and `usage` (the same four projection fields as the result).
No callback carries the bytes of a part or of a read: a `bytes` member is an unknown member.

A `disclosure` names the exact class of result about to be disclosed, with the values but never the bytes. Its `class`
decides its members and the methods that may produce it, the same association as the result tags above:

| `class`    | Members                                                  | Result it announces | Methods                      |
| ---------- | -------------------------------------------------------- | ------------------- | ---------------------------- |
| `config`   | `projection`                                             | `config`            | `config`                     |
| `status`   | `nextIndex`, `received`, `expiresAtMs` only for `status` | `pending`           | `begin`, `status`            |
| `progress` | `nextIndex`, `received`                                  | `progress`          | `part`                       |
| `receipt`  | `opaqueKey`, `payloadSha256`, `payloadBytes`             | `committed`         | `begin`, `commit`, `status`  |
| `terminal` | `state`                                                  | `state`             | `begin`, `status`, `discard` |
| `bytes`    | `offset`, `length` (0 to 32,768)                         | `read`              | `read`                       |

`discard` discloses only `terminal` with `discarded`. A disclosure never turns an unknown, expired or unavailable state
into permission to retry or into proof that no earlier effect happened.

**Admission** `{"version":1,"kind":"admission","generation":<uuid>,"callbackId":<counter>,"requestId":<counter>,"decision":<decision>}`
answers one admit. `decision` is `allow`, `deny` or `unavailable`, and nothing else: the reply has no permit, principal,
role, target or scope member, and `unavailable` is neither permission nor a statement that no effect happened.

**Origin state** `{"version":1,"kind":"origin-state","generation":<uuid>,"originId":<uuid>,"state":<state>}` announces that
an origin is `established` or `closed`.

### Browser remote registry

The browser SDK's `remoteRegistry` stores public references with
`{version:1,entries:[{name,kind,url,project}]}` fields, with `kind:"local"` and `project:null`. It has at most
16 references and 8 KiB of UTF-8 JSON. This origin's `tmt-remote` IndexedDB `device` store
keeps the public catalog under `remotes-v1`, separately from the existing opaque device key
and pairing under `device`; no database version change or key migration occurs. Add, rename,
remove and confirmed import replace only that public entry. Removing a reference neither
signs out nor revokes access. Site-data clearing removes both; changing a pairing preserves
references. Registry validation, storage and concurrent-edit failures use the existing
`REMOTE_SELECTOR_INVALID`, `_UNAVAILABLE` and `_CONFLICT` family, not signed access evidence.

Local Open validates the destination and the whole public handoff before navigation to that
origin's `/remote/overview` entry; the stored public reference is unchanged.
The fragment carries `tmt-remotes` (base64url compact catalog JSON in the field order above)
and optional `tmt-page` (base64url compact `{spaceId,pageId}` JSON in that order, using Colab's ID
grammar). All values count within the 8 KiB encoded-fragment bound. Unknown, duplicate or
invalid members refuse the whole packet; no truncation or partial import occurs. The receiver
strips the entire fragment before admission and confirms imports before storing anything. The
page hint grants no access and is not consumed by this landing page; Colab resolves navigation
after its own admission. No keys, grants, sessions, credentials,
drafts, original operation IDs or reader seeds are carried.

A duplicate canonical target is already added; a colliding name offers a new name or Skip,
without overwriting the existing reference. Landing rows use only this origin's existing
verified observation for current access. Unprobed foreign rows show `◌ Not checked` (mark and
word), meaning unknown, never offline or access, and offer Open without probes or manufactured
last-seen/default status.
