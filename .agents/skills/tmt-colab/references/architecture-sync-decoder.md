# Sync, decoder, page source and export

Wire grammar, budgets and failure codes are in
[colab-v1](../../../../extensions/tmt-colab/contracts/colab-v1.md). The browser
implementation lives under `extensions/tmt-colab/typescript/app/src`.

## Stream sync

- `go/internal/adapters/colab/serve/sync.go` and `catchup.go` own the native
  sync stream, cursors, phase transitions and authenticated delivery. Store
  admission is in `go/internal/adapters/storage/colabstore`. A verified catch-up
  precedes live admission. Overflow, invalid cursors or lost state require resync.
- `admission.ts` admits browser statements and envelopes, `fold.worker.ts` folds
  them, and `writer.ts` persists exact ciphertext before sending. A retry sends
  the stored bytes. One lifetime Web Lock owns each device stream and other tabs
  relay updates. Own publication waits for the submitting tab to admit and fold
  its records. A relay acknowledgement alone cannot authorize dependent reads.
- `Objects.noteCut` records a checkpoint notice as unseen. Revision-fenced
  attachments and export settle that cut through the live connection before
  reading. A cut that remains unseen fails the read as changed.

## Isolated decoder

`go/internal/adapters/colabdecoder` owns the bounded native child and its typed
request and projection validation. The parent parses no Yjs but content its own
writer signed: `openPages` (`open.go`) makes those edits and keeps the page's
documents for the next one, under the
[contract's conditions](../../../../extensions/tmt-colab/contracts/colab-v1.md#own-content-in-process-8101).
`page.View.onlyFrom` decides whose streams and signatures a page's content has.
Preparation returns an explicit no-op or a bounded batch, checked against the supplied base.
Preparation grants no publication authority. Run the child-process, malformed
input, budget and canonical-output checks with a decoder change.

## Page source and export

- `go/internal/colabschema` owns closed native values and actions for blocks,
  work, templates, dashboards and own records. The app's `blocks.ts`,
  `block-markdown.ts`, `work.ts`, `template-marks.ts` and `shell.ts` consume
  the respective shared vectors. Mark colours carry role names and draw from
  the browser tokens.
- `go/internal/adapters/colab/page` owns verified source, publication, compact,
  history and export. `go/internal/colabcmd` adapts the CLI. Native revisions
  fence the owner head, epoch and namespace positions. The native writer owns
  publication and preserves original operation IDs across uncertain outcomes.
- The serve's `save.go` and `structured.go` receive app edits and work actions.
  The browser `Connection.save` paces chunks with one request in flight.
  `Live.edit` settles a lost reply with status and does not replay the edit.
  `save-hunks.ts` describes source edits without evaluating a merge in the
  browser. The verified result or conflict governs whether the editor advances
  its base.
- `go/internal/adapters/colab/serve/assets.go` supplies the native standalone
  export. Browser export uses `export.ts`, `export-attachments.ts`,
  `standalone.ts`, `conversations.ts` and the trusted `export-panel.tsx`.
  `export-runtime.ts` obtains the runtime and design files from the same
  admitted renderer base. Export uses a committed projection, verified head
  and admitted attachment reads. Serialization evidence comes from
  `contracts/vectors/export-v1.json` and its independent Python oracle.

## Browser containment

- `document-images.ts` resolves only verified current document descriptors through the existing
  `AttachmentBinding.open` read owner; `renderer.ts` fences the bounded raster copies by render,
  image request and disclosure scope. The opaque port carries display copies/placeholders, never
  keys or object authority. ReaderApp uses the same read-only binding.
- `block-image-session.ts` owns a trusted block page's raster queue. The Live attachment gate
  starts it after the first verified view. It keeps bounded full-size blob copies by attachment ID
  and descriptor identity, and revokes them on descriptor replacement, scope loss or page teardown.
  A one-time parent policy probe selects validated data URL copies on older Remote shells.
  No object URL crosses the renderer port or enters page state.

- The fold runs in a dedicated Worker, with bounds on state and projection; the parent checks every projection and terminates the Worker on failure or
  deadline. No key or transport capability enters it. Treat it as resource containment.
- Parent chrome policy and renderer policy are two constants in
  `go/internal/adapters/colab/serve/assets.go` (`policy`, `rendererPolicy`); change them only with the colab-v1 renderer section and the
  `renderer.spec.ts` browser checks.
- The browser Worker produces no content updates: Save is native (Page source and export). `Fold.prepareContent`
  (the private `prepare-content` Worker command, which also applies a typed attachment change like the
  child) remains for tests and shared-vector parity with no production caller. It returns an explicit
  no-op or bounded ordered content deltas with the expected projection. Preparation leaves
  committed Worker state unchanged, and the parent validates the typed result against its
  admitted base. This interface has no signing or transport capability.
