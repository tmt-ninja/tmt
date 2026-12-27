# Colab model vectors

The [colab-v1 contract](../colab-v1.md) owns byte definitions and full L1 gates.
All seeds and secrets here are public test fixtures, never runtime inputs.

`shell-v1.json` contains hand-authored closed shell values and detached actions,
shared by the native shell validator and browser fold validator. Expected results
cover item order, complete replacement, summary attribution and reading references;
they establish no target access or signature authority.

`work-v2.json` contains closed work values (a page's direct sub-pages and summary; a dashboard has none) and
detached actions with their results, shared by the native work validator, the isolated decoder and
the browser fold validator. The generator is an independent model of the contract rules, not either
implementation. Cases cover the list actions (attach, move and detach, with and without `before`),
the sub-page, text and byte bounds at their exact edges and summary attribution, and version 1
task-era values as migration input: what is accepted, the sub-pages a reader projects, and the
version 2 value every action and `work.migrate` stores. The link rules are admission rules of the
write owner and appear in none; a refused task-era action shows the old actions are gone.

`blocks-v1.json` contains closed `blocks` values of a structured page (#6004): the valid documents and,
for every rule, a value that breaks only that rule (shapes, tree and parent rules, every type's props,
text and marks, table cells, limits at their exact edges). The native schema (`pageschema`) and
the browser fold validator both run it. `blocks-reference.py` is an independent model of the rules,
not either implementation: `python3 blocks-reference.py` checks the file, `--write` regenerates it
after review.

`blocks-page-v1.json` (written by the same script) holds the page around the blocks: which metadata a page of
blocks may carry (work, attachments, fromTemplate, a state, convertedAt, and an `html` holding the frozen legacy
source of a converted page; a reverted page's emptied `blocks` root) and refuse (a template, a layout, convertedAt anywhere else). Each case is a content document run through the isolated decoder and through the
browser fold's Worker. `block-attachments-v1.json` (written by the same script) holds the attachment rules of a batch on a page of blocks: which
references it may add and which descriptors it may remove, run by the Go `pageschema` and the browser's
`admitAttachments`. `blocks-html-v1.json` holds pages of blocks with the HTML export renders for them; the
Go `RenderBlocksHTML` and the browser's `renderBlocks` must both match it byte for byte.

`sections-v1.json` holds structured pages' `blocks` with the counted sections they make (#6619,
#6687): nesting by level, counted and uncounted headings, `off` and a retired `done` that counts
nothing (#6997), to-dos, waiting questions (a case's `waiting` lists the question blocks still
unanswered, #6997), blocked callouts, pull request links (decided by the fold alone, `unchecked` when their
facts would change the answer), deleted and card blocks, the 256-byte title cut and the 64-section
bound. The open page's `liveSections` runs every case.

`block-text-merge-v1.json` holds hand-derived cases of the three-way text merge of one block
(`diff` hunks, `merges` with overlap `remote`, `mergesBoth` with overlap `both`), and
`block-text-merge-generated-v1.json` 500 seeded random triples merged under both modes. The Go
merge (`pageschema`) and `textMerge` in `@tmt/colab-client` run both.

`page-change-v1.json` holds the rules of [ordered changes](../colab-v1.md#a-change) (#8101): `over` moves two
changes of one text over each other, `pages` makes changes of one page in their stored order, with composed
input, emoji, two tabs of one device, table cells and the trash. The inputs are written by hand. The Go rules
fill in the results (`TMT_BLESS_VECTORS=1 go test ./internal/pageschema -run WriteExpected`), which are
reviewed by reading them. The browser's `page-change.ts` runs the same cases: it must move its own changes to
the same place and reach `result` from `applied`.

`template-marks-v1.json` contains the two template marks of a page's content metadata
(`template` and `fromTemplate`, #5066) with their expected verdicts, shared by the native
validator and the browser fold validator. The cases pin the name grammar and its 40-character
edge, the six reserved built-in names, the 200-byte description in ASCII and multibyte text, the
trimmed-line rule (white space and the byte order mark at either end), control characters, the
exact member sets, and the page revision token (version prefix, 64 lowercase hex digits). Uniqueness of a name in a space
is not a property of one value and appears in none.

`attachment-reference.py` independently frames descriptors, freezes
strict selectors/creation-publication records and seals asset envelopes with
Python cryptography over public RFC8032 fixture keys. Namespace and page-revision
known answers include empty, own-only and paired-checkpoint/tail positions; these
positions prove byte parity, not membership or reference authority.
`attachment-v1.json` is shared by Go model and browser
client/Worker tests, with exact canonical bytes, independent raw/envelope hashes,
source/context/signature substitutions and descriptor/list bounds. The client
differential gate executes the same codec/crypto cases in all three engines.
Run the oracle without `--write` to verify frozen bytes; deliberate regeneration
uses a throwaway virtualenv. Reference/history authority and live object callbacks
are subsequent #1853 slices, not established by these byte fixtures.

`attachment-fence-reference.py` (stdlib only) independently frames the message-attachment
fence; `attachment-fence-v1.json` is consumed by the Go model and browser
`messageFence`. Run it without `--write` to verify the frozen bytes.

`ed25519-829.jsonl` retains all 148 cases from #829's
`evidence/ed25519-differential-vectors.json`; each line is an unchanged case value,
including nine accepted positives and mixed-order controls.
`encoding-829.jsonl` retains the ten signed `cases` and five pairing `macCases`
from #829's `evidence/encoding-vectors.json`. Their historical header/cut/chain
schemas do not cover colab-v1 namespace changes and must not be used as current
wire admission. Go verifies their exact signatures/MACs and primitive framing.
Source evidence is read-only under `spikes/829-colab-crypto/` in the #829 worktree;
[the accepted report](https://github.com/wkh237/tmt/issues/829#issuecomment-5933403999)
records provenance and bounded conclusions.

`model-reference.py` independently implements RFC5869 and LP framing with Python
stdlib; Python cryptography supplies AES-GCM and Ed25519. It imports no Go or
browser implementation. `model-v1.json` freezes the new namespace header and cut,
management digest, ciphertext and envelope hash. Python
is needed only for deliberate regeneration/checking; ordinary Go tests need no
Python dependency. A different Python/OpenSSL crypto implementation provides
independent known answers, not proof of universal curve/renderer behavior.
Browser interoperability and the three-engine
missing-engine failure gate remain later L1 work.

`keys.jsonl` retains #829 device/owner/link/RFC9180 recipient public keys and
[RFC8032 test 1](https://www.rfc-editor.org/rfc/rfc8032#section-7.1) /
[RFC7748 section 6.1](https://www.rfc-editor.org/rfc/rfc7748#section-6.1) key KATs.

`authority-reference.py` independently computes RFC9180 Base AES256GCM wraps,
owner signatures, chain digests and purpose-separated link keys. Its frozen
`authority-v1.json` uses #829 public recipient/ephemeral fixtures with the actual
owner signer bound into the header. Ephemeral fixture secrets are generator-only;
the runtime seal API always generates fresh ephemeral keys. The owner statement
bytes also cover the strict owner-statement codec and hash-chain admission;
applying verified transitions remains a runtime caller responsibility.

The same independent generator freezes `owner-member-v1.json`: valid owner-signed
removal and role-change statements targeting the pinned owner are rejected, with
accepted peer-target controls isolating the owner-binding rule from signature and
payload admission. Go and browser verifiers consume these exact envelopes.

`unarchive-v1.json`, generated by the same independent Python authority oracle, freezes
owner-signed archive/restore/deletion histories and their per-revision writable cuts. Browser
admission consumes the valid restores, repeated archive/restore,
active-page restore refusals and terminal-deletion refusals. Seeds are public fixture inputs;
`TestArchiveHistoriesMatchCommittedVector` (`pagemodel`) reads every case, while live socket and transaction tests establish
readmission, receipt replay and atomic retention behavior. Run `authority-reference.py` to
check, or `--write` for deliberate regeneration after reviewing the oracle.

The authority oracle also freezes strict `page.history` payload/statement cases,
obsolete `page.scripts` rejection and a wrong-owner signature control. An absent
history statement defaults to `shared` in caller policy, not by accepting a
missing payload mode. `forwardWrap` covers epoch 63 at current epoch 64 and
membership revision 2 with the existing epoch-key wrap grammar. `historyJoin`
carries an owner-signed member addition and 576 existing wrap envelopes, serialized
as compact JSON strings in sorted unique 512/64-entry lists for nine pages at
the 64-most-recent-epochs cap. Atomic join delivery, global list admission, the
history default and epoch cap remain caller policy; the model only parses and
authenticates existing values. No aggregate join wire grammar is introduced.

`authority-v1.json` `sealedHistoryCases` contains independently owner-signed epoch
seals/revocations and encrypted receipts. Native fold and browser admission consume
the same sealed positive, unsealed refusal, beyond-cut, tail-hash and checkpoint
controls. The vectors use the actual derived management principal; they establish
read-bound parity, not a live routed backend or current caller entitlement.

`authority-v1.json` `linkDevice` and `linkHostedDevice` freeze a link's seed-derived device for
each transport (the door, and the hosted cloud log): its ID, signing public key, and the exact
link-issuer chain (fixed 0 to 2^53-1 validity window) with its digest. The two share no ID or key.
The TypeScript client reproduces these bytes and the Go model verifies them.

`authority-v1.json` `linkRulesToken` freezes the link's cloud admission token
(`HKDF(linkSeed, LP("tmt-colab-link-rules-token-v1", space, linkId))`, unpadded base64url); the
Go model and the TypeScript client both reproduce it.

`bridge-own-v1.json` freezes owner-signed membership logs (`bridge.add`, `device.revoke`) and
sealed own/content envelopes of bridge streams, each case marked `admit` or `reject`. The browser test
`test/bridge-own.test.ts` replays every case; no Go test reads the file. It has no Python reference and
nothing regenerates it: the removed Rust fixture wrote the frozen bytes.

`fold-v1.json` freezes the owner fold (colab-v1, "Owner fold"): an owner-signed
log (`member.add`, `bridge.add` and, per case, a `device.revoke` of the signer or of the covered
device), the signer's and the covered device's owner-member chains, and catch-up frames (an anchor
frame, then a fold frame), each case marked `admit` or `reject`. The browser test
`test/fold-own.test.ts` replays every frame through `Admission` and `Objects`. The Go
model test (`pagemodel/fold_test.go`) replays the part
the model decides: each fold's header and covered device, the anchor check and whether the signer's
`device.revoke` lists the fold.
Like the bridge vector it has no Python reference, and nothing regenerates it.

`link-author-v1.json` freezes owner-signed membership logs (`page.share`, `link.add`,
`link.remove`), link-issued device chains (valid, forged, citing another statement, below the
`link.add` revision, and the member/link issuer-kind swaps) and sealed own/content envelopes of
those devices, each case marked `admit` or `reject`. `test/link-author.test.ts` replays every case through the
browser `Admission` and `Objects`; `TestLinkAuthorsMatchCommittedVector` (`pages/page`) runs them through the
Go page reader and names the step that refuses each rejected one. Like the bridge vector it has no Python
reference, and nothing regenerates it.

`management-key-v1.json` is generated by the same authority oracle. It freezes
space-bound, purpose-separated local management member ID and Ed25519/X25519
public derivation, plus exact remote-owned `tmt-ext-cert-v1` bytes/signature for
colab registration. All seeds in this fixture are public test inputs; production
Keyring exposes only the derived public binding and admitted signing operations.

`own-v1.json` freezes Yjs 13.6.32 update-v1 bytes at public test client ID 1264. Its
`stateEncoding` is what a browser device publishes as its own checkpoint (the state encoding
of the document holding its updates); the browser decodes it to the expected projection.
The browser tests and `TestOwnUpdatesMatchCommittedVector` (`pagedecoder`) consume the four-map projections, checkpoint/dependent tail,
deletion/tombstone-shaped data, JSON normalization and UTF-8 message-boundary cases.
The 500-thread update is reused under two authenticated writer identities to prove
the page-wide 1,000 limit; its dependent extra-thread update proves one-over denial.
Negative bodies isolate roots, list/shared-type values, body types/sizes, malformed
bytes and unresolved dependencies. Raw record examples are not an accepted typed
Send/reply grammar. No Python or new runtime dependency is needed at test time.

`checkpoint-v1.json` freezes raw update-v1 bytes produced by Yjs 13.6.32
with public test client ID 1280. The checkpoint merges only that writer's original
updates, retaining dependencies and delete sets; the retained tail requires that
prefix. Browser Worker tests and `TestContentCheckpointMatchesCommittedVector` (`pagedecoder`) consume the
positive and malformed-body bytes. Signed browser fixtures separately bind
interleaved namespace headers, prefix sequence/hash and revoked-device cuts;
these fixtures do not establish native store pruning or mounted sync delivery.

`export-reference.py` independently implements the conversation projection, the JSON and Markdown
renderings and the manifest from the written colab-v1 rules (stdlib plus `cryptography` Ed25519 over
public RFC 8032 seeds). It regenerates `export-v1.json`, which native and browser tests consume without
Python: `python3 export-reference.py` checks it, `--write` regenerates after review. The file also pins
a page with work: its `work.json` bytes and the manifest that lists them after `page.html`, and the
standalone copies: a runtime page (`standalone`), a design-system page (`standaloneDesign`) and one that
asks for both (`standaloneBoth`). `design-marker-v1.json` pins the plain text test that decides whether a
page uses the design system, for the renderer frame, the browser export and the native export.
`page-list-v1.json` pins the [live page list](../colab-v1.md#live-page-list): the list tokens the held
read accepts in its path, the revision tokens a row may carry, and how the browser reads a list or
held reply for its revisions (`test/page-list-feed.test.ts`).

`page-elements-v1.json` lists Colab's own page elements, which the design-system page check skips.

`publication-reference.py` independently frames and signs the content-publication contract
with Python stdlib and `cryptography` using public RFC 8032 test seeds.
`publication-content-v1.json` freezes browser/native content and native own-namespace one- and
two-entry jobs (the first four fixtures predate the own kind and are byte-identical), exact original
envelope bytes, nested signature inputs and digests, all outcome variants and proposed
local write/status DTOs. Go consumes the frozen vectors without Python; running the
oracle checks them, and `--write` regenerates after review. These pure codec vectors do
not establish transaction, authority, route, Save/CLI or recovery admission.

`page-markup-v1.json` holds the shared cases of the page markup check (colab-v1, "Page markup
check"). A case is a `source` (lines joined with a newline), the `admitted` questions,
groups and review sections the page shows (`reviews` is omitted when a case has none), and the
`findings` with reason codes. `scope:"parser"` cases run in the
browser client (`inspectQuestions`, headless Chromium, the oracle) and in the Go checker;
`scope:"checker"` cases (attachment references, nesting depth) run in the checker only. Keep
cases small: a payload of tens of KiB belongs in a unit test that builds it, since every tool
that reads the repository reads this file. Findings are compared as a set by `(element, ordinal, code)`; `line` is asserted by Go
alone, as the DOM has none. The `limits` block must equal each side's named constants. Edit the
cases by hand and run both runners: the file has no independent generator, because the browser
is the oracle.

`project-name-v1.json` holds the project name grammar (colab-v1, "Projects"): `valid` and
`invalid` names, written with `\u` escapes where the character is invisible. The browser
test (`projectNameError`) reads it, and `TestProjectNamesMatchCommittedVector` (`spacestore`) reads it for the owner store's `ValidProject`. The
grammar is Unicode `White_Space` (not JavaScript `\s`, which also takes U+FEFF) and Unicode
control characters. Edit the cases by hand and keep both sides equal.

`subpage-batch-v1.json` lists request bodies of `subpage.createBatch` and whether each is admitted
(#8182, colab-v1 "Work"). The serve and the browser both run it. The page and byte limits are tested
at their edges on each side.

`page-head-v1.json` holds the page head rule (#8178, colab-v1 "Page head"): one payload of every
statement operation with the one page it is confined to, or null when it can concern every page, and
the revision a writer cites for a log head and a page head. `pagemodel` and the app's `admission.ts`
both read it.

`page-icon-v1.json` holds the page icon grammar (#6997, colab-v1 "Page icon"): one emoji of at
most 32 UTF-8 bytes, with VS16, skin tones, ZWJ sequences, flag pairs, keycaps and subdivision
flags, and the near misses each side must refuse. The serve's decoder (`pageschema`)
and the browser's fold (`validPageIcon`) each read it. Edit the cases by hand and run both tests.
