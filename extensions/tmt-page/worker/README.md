# Hosted share service for synthetic pages

This is the local Worker trial for [Share service v1](../contracts/share-service-v1.md).
It needs a separate build. Keep test data disposable. A database administrator can
read the content, including stored file keys.

## Running locally

From the repository root, use the Go version in `go/go.mod`, Node 26 and a local
workerd supporting the 2026-12-01 compatibility date. Point `WORKERD` at its
absolute path. The harness listens on a temporary loopback port and supplies the
configured host, local assets, a sign-in of its own with its own keys, and a stand-in for the edge rate limiter.

```sh
out=$(mktemp -d)
sh extensions/tmt-colab/worker/build.sh "$out"
node extensions/tmt-colab/qa/worker/smoke.mjs "$out"
node extensions/tmt-colab/qa/worker/comments.mjs "$out"
node extensions/tmt-colab/qa/worker/presence.mjs "$out"
node extensions/tmt-colab/qa/worker/rows.mjs "$out"
node extensions/tmt-colab/qa/worker/sign-in.mjs "$out"
node extensions/tmt-colab/qa/worker/memory.mjs "$out" --hour
```

Use the repository's heavy slot for the memory run. Omit `--hour` for a short
workload, or use `--upload` to finish after the file round trip. The harness
reports the WebAssembly memory high-water mark, largest file buffer passed
through the bridge and metered page SQL rows. The local isolate has a separate
128 MiB limit. These runs measure neither network latency nor account usage.
[rehearsal.md](../qa/worker/rehearsal.md) is what a person goes through once on a deployed service.

Whether a deployed service sleeps while the owner's line stands is measured once,
at Cloudflare, with a sample page. The person who owns the account closes every
shared page, sets `CLOUDFLARE_ACCOUNT_ID` and `CLOUDFLARE_ANALYTICS_TOKEN` (a token
with Account Analytics: Read only) in their terminal, and runs the command. It
takes 75 minutes and changes nothing. Exit 0 means it sleeps, 1 that it does not,
2 that nothing was measured. `--try` in place of the host tests only the reading,
on made-up answers and without a network.

```sh
node extensions/tmt-colab/qa/worker/sleep.mjs share.example.com
```

## Request path

- `access.mjs` runs before everything else. It checks the signed token that
  Cloudflare Access adds, and lets in `ACCESS_PERSON` for pages and the
  service token `ACCESS_OWNER` for `/owner/`.
  `ACCESS_TEAM` and `ACCESS_AUD` name the application. Missing values refuse
  everybody, and no setting turns the check off. Keys are kept for an hour. An
  unknown key causes at most one new look per minute.
- `door.mjs` is the empty program of the first deployment. It has the same check
  and no page.
- `worker.mjs` owns the HTTPS routes. It uses the exact `HOST` binding and
  `OWNER_SHA256` for owner requests, which also name the present `REGISTRATION`. The browser gets a static shell from
  `ASSETS`. A page is told who asks and under which settings, and refuses
  if its own are others. `CLOSED=true` leaves owner recovery available. Every
  deployment resets running objects.
- `PAGE` selects one SQLite object per page. `bridge.mjs` runs a synchronous
  transaction around each Go turn. `go/cmd/tmt-colab/worker` uses
  `colabstore/objectstore` with the same page owner, schema, sharing service
  as the native server. Tabs in `tabs.mjs` retain their identities across
  hibernation, and the object's alarm ends them in time. A new operation
  reads current permissions.
  Ending an address closes its sockets. Bytes already queued can still arrive.
- `limits.mjs` also asks all pages at once, for the two lists and for whatever
  holds for the whole service, and tells the owner which did not answer in time.
  It numbers each decision to close or open, so that a late one changes nothing.
- `mac.mjs` holds the one line from the owner's Mac in the index object and asks
  over it whether the Mac answers. It has no timer while no question is open, so
  the object sleeps.
- `files.mjs` takes raw PUTs. A browser that receives `stream:true` uses
  `/api/guest/<page>/files/<id>` with a percent-encoded `X-Colab-Name`.
  Both clients send lowercase hex `X-Content-SHA256`. Each 512 KiB piece
  has its own sealed object. A sealed index records their order, total length
  and digest. The page entry describes the logical file. The uploads table
  keeps the actual descriptor for opening the index. An interrupted transfer
  has no entry. The next transfer or alarm collects stray pieces.
- The workspace `INDEX` records a candidate before publication. One page
  transaction checks the manifest and stores the content, grants and request
  digest. An identical retry keeps subsequent edits. Listing consults each
  candidate and removes a missing page only if its generation still matches.
  Abandoned uploads expire after 24 hours. Removal retires a published ID.

## Capacity

A workspace indexes at most 32 pages. Each page allows 64 addresses over its
lifetime, 32 tabs and one incoming file at once. A live object admits up to 600 guest actions per minute,
180 per address. Transfers have 30 seconds. Page content uses
`sharepage.HostedBytes` with a 4 MiB ceiling. File bytes travel separately.

`limits.mjs` allocates at most 30,000 admitted operations, 3,000,000 row reads
and 60,000 row writes per UTC day in batches. A sleeping page keeps its remaining
allocation. Each indexed page has a daily share of 512 operations, 50,000
reads and 1,536 writes, including batches it has already received. Any page
can use the remainder in whole batches. No allowance is set aside for empty
slots. A crash during spending can forfeit that batch.

Each operation reads the whole page: its blocks and its last 200 changes. An edit
reads only the entry of its own tab; joining reads those of all tabs. Blocks share
64 rows, and the page's secret chooses the row. A block above 64 KiB has a row of
its own. An edit writes only the rows of its blocks again. Nothing is kept in memory
between two operations, because an idle object loses it. An edit of the text on
a page with 2,048 blocks, the deleted ones included, reads at most 500 rows. Bringing
back a deleted block also reads the deleted ones.

An edit does not read the earlier versions, and it reads the deleted blocks only if
it needs them. The page row has the sums of both, and indexes give the oldest
versions and the last one of a person. One edit removes at most 64 versions. They
aim at 8 MiB. If more is left, the cleanup starts at once,
in steps of at most 512 rows, and goes on after a restart. Until it is done they
take at most 16 MiB: a version that has no room below that is not kept. `rows.mjs`
counts what is read and written.

A page of an earlier build gets the present tables at its first operation, in one
step. That is outside of the daily limits, because it happens once.

### When the daily limit is reached

The workspace stops accepting new publications when it cannot reserve enough
for another page of any size: 2,560 writes. An existing page can still use its
allocation. When it needs more and none is available, HTTP requests receive 429
`SHARE_DAILY_LIMIT` and `Retry-After`. A socket refused for the same reason
closes with code 1013.

The service keeps confirmed edits, comments and files. An open tab shows the
last page it received and holds unsent text in memory. Leave the tab open until
it retries at midnight UTC, which it shows in the visitor's own time zone.
Reloading or closing it can lose unsent text.
A new visitor sees the reset time instead of the page. The owner can still
list pages, retrieve them and their files, end addresses and remove pages.
The reset leaves ended addresses closed.

These counters cover page work. Index operations, authentication, rejected
traffic, assets, cleanup and recovery also consume provider resources. The
edge `GATE` is approximate. The provider can still interrupt service, including
an attempt to end an address. Confirm the result before treating access as ended.
