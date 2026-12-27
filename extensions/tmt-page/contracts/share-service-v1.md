# Share service v1

**Not in a released build.** It needs the build tag `colabshare` (#8980). It listens on loopback only; the [hosted one](#a-hosted-service) is a trial for test pages.

The share service is Colab's server code as a process of its own. It keeps its pages, with their comments, in a
[page store](colab-v1.md#the-page-store-8101) of its own and has no `space.db`. Trash and limits are as in [colab-v1](colab-v1.md). It has no
Remote, no devices, no agents and no pairing. Other people reach a page in it by an **address**.

A shared page has one home, the service. The page it was copied from stays where it was and is not kept in step.

## Start and data folder

`tmt page share-service DIR [--port 7444]` runs in the foreground until it is stopped. It makes `DIR` with mode 0700, or
refuses one that others can read. It writes nowhere else, temporary files too. A second process for the
same folder does not start, nor does one that cannot write there, and each says why.

| In `DIR/colab`      | What it is                                                                                               |
| ------------------- | -------------------------------------------------------------------------------------------------------- |
| `pages.db`          | The page store: the pages, their addresses and their comments                                            |
| `pages.key`         | The key of the page store, which lies in the folder here and nowhere else                                |
| `share.key`         | The key of whoever shares, made at the first start. The start prints this path, not the key              |
| `files/<object ID>` | A picture or file: one sealed object each, in the [binary form](colab-v1.md#immutable-encrypted-objects) |

- **The folder is as secret as the pages.** It holds every key. All files have mode 0600.
- **Confirmed means on the disk.** Nobody hears of a change, a comment, an address or its end before it is stored, as
  [a change](colab-v1.md#a-change) says. When the disk is full or read-only, the write is refused with `SHARE_DISK`, also in `page-refused` and `commented`. The page can still be read. Until there is room again nobody can join to write: the join is answered with a `page-refused` that has only this code, and the connection ends. The page's files can be refused with `SHARE_DISK` as well. A file is written and synced, and so is its folder, before the page that shows it.
- **After a stop or a kill** everything confirmed is there, and an ended address stays ended.
- **A start from a backup or a copy** brings everything back as it was then. An address that was ended later is open again. The start says how
  many addresses are open. The list of a shared page shows each address that the service holds open, also one that is no longer known at home; it can be ended, but not copied. While the service does not answer, the list says that it may not be whole.
- **Backup:** `tmt page backup TO --service DIR`, also while the service runs, or a copy of the whole `DIR` while it is stopped.
  Both hold keys, addresses and files. The first is checked as [a backup](colab-v1.md#backups-8101) is.
- **`pages.db-wal` and `pages.db-shm` are part of `pages.db` while they exist.** A clean stop leaves `pages.db` alone, but after a kill the
  log holds the last changes. A copy of `pages.db` without it misses them, and an older `pages.db` beside it loses its own pages without
  an error. So move both away before an older copy takes the place.
- **Without `pages.db`** the service does not start where a key or a file is left, and changes nothing there. Files that no page has
  are removed at a start, but not while the page store never had a page.
- `tmt page serve` refuses the folder. The service refuses the folder of a Colab, and one with a `space.db` from an unreleased build. It
  changes nothing in it, and names the commands that end those shares with the build that made them, or begin with a new folder.

## Addresses

The tables for addresses and comments exist only in a service's page store. They do not change its version.

An address opens **one page**, to view or to edit, for a browser or for MCP. Its secret is 32 random bytes, as base64url.

| Column          | Holds                                                                |
| --------------- | -------------------------------------------------------------------- |
| `id`            | A random UUID                                                        |
| `hash`          | SHA-256 of the secret, unique. The service stores nothing else of it |
| `page`          | The page                                                             |
| `edit`          | 1 or 0                                                               |
| `kind`          | `browser` or `mcp`                                                   |
| `name`          | For MCP: whose name its comments have. Sealed with the page's key    |
| `made`, `ended` | Times in milliseconds. `ended` is null while it is open              |

```text
http://127.0.0.1:7444/<page ID>#<secret>        browser
http://127.0.0.1:7444/mcp/<page ID>/<secret>    MCP
```

- **Checked** when a request or connection starts, with every message, and again in the transaction that stores a change, a comment
  or a file's place in the page's list.
- **Ending** one closes its open connections. Every successful end waits for the last write of page content through each
  address it ends, also when ends meet or come again. After its answer nothing more is stored through them, and no
  content of the page is sent. A status with a general error code, and the control frames of a connection that is closing,
  may still go out, and what the network had by then may still arrive.
- An unknown page, an unknown secret, an ended one, one of the other kind and one of another page get the same answer.
- One write touches one page: the check of the address and the change are in one transaction. No request needs two pages.
- **What it may do** follows [a guest](colab-v1.md#a-guest-8764): `GuestMay` checks the result of each change, for everybody. An
  address to view changes nothing and writes no comment.
- A comment is changed or deleted only through the address that made it.

## Comments

A comment is one row, and the thread that it opens is one more. A change replaces the comment's row. Names, texts and places are sealed with the page's key, and the
writer's ID comes from that key, the address and the `person`. `operation` is the comment's ID, so the same request again adds nothing. An ID names one comment of its page for good, also after that was deleted.

A page holds at most **2,000 comments** and **2 MiB** of their text, and one comment at most 16 KiB. Deleted ones count, as their rows
stay until the page goes. One more is refused with `COLAB_CAPACITY`, and nothing is stored. With these limits every comment of a full page
[comes home](#for-whoever-shares) with its text and files.

A guest gets the comments on the blocks that the page shows. When a block is deleted, `threads` goes out again without its comments,
and with them when the block comes back. They stay stored, and `GET /owner/pages/<page ID>` has all of them.

## Requests

Only what is listed here exists. `Host` has to be the service's own `127.0.0.1` or `localhost` with its port. An `Origin` may
be missing, or has to be the same address; MCP and `/owner/` follow the same rule. No path, header, body or name of a page is logged.

### For a browser

The app and its files are the same for every page ID and tell nothing about a page. The secret stays in the browser's address, so that reloading, a bookmark
and copying it work. A browser sends no fragment to a server. Every answer has `Referrer-Policy: no-referrer` and `frame-ancestors 'none'`, and a
block with code runs in a frame of another origin, which cannot read the address.

| Request                                    | Answer                                                                                     |
| ------------------------------------------ | ------------------------------------------------------------------------------------------ |
| `GET /<page ID>` and the app's files       | The app, marked `<meta name="tmt-colab-guest">` as for [a guest](colab-v1.md#a-guest-8764) |
| `GET /api/guest/<page ID>`                 | 200 with `right`: `edit` or `view`                                                         |
| `GET /api/guest/<page ID>/files/<file ID>` | The bytes of a file that a block on the page shows                                         |
| `POST /api/guest/<page ID>/files`          | Adds a file: `{id, name, bytes}`                                                           |
| WebSocket `/api/guest/<page ID>`           | The protocol `colab-guest-v1`                                                              |

A file comes as `multipart/form-data` with one part, whose field `name` is a new UUID that the browser made and whose `filename` is the file's name.
It has 1 byte to 8 MiB, and a page has at most 128 files and 55 MiB of them, also counting those that no block shows. This is less than a page can hold at home, so they all find room there. After the answer the file is on the disk,
and the tab writes the block that shows it as any other change; a block that names an unknown file is refused. Nobody can read the file
before a block shows it. The same request again is no error and adds nothing. After `SHARE_EXISTS`, which means another file with this ID, the browser takes a new ID. At most 16 files come in at once, from all visitors together. One more gets 503, so a tab sends its files one after the other and tries again a little later. A file that no block shows when the sharing stops does not go home.

The requests of `/api/guest/` carry `Authorization: Bearer <secret>`. 401 means that the address was ended or never was one.
Any other failure means: try again.

On the WebSocket a tab first sends `{type:"open", secret, person}`. `person` is a random UUID that this browser keeps. Then the messages
of a guest follow as they are, with these differences:

- A `comment` also has `name`: what the person calls themself, 1 to 64 characters on one line, without space around it.
- In `threads`, a thread and a comment that this `person` made through this address have `own:true`. Only such a comment can be
  changed or deleted. In the same way only this `person` restores a block that they deleted through this address, whatever they
  call themself. All programs at one address for MCP are one person here, and no browser's. Nobody gets the `person` of somebody else, but whoever copies a browser's storage can act as its person. This separates people who hold one address. It is a convenience, no
  protection: the service believes whoever holds the address.
- An address to view joins with an empty `writer`. The connection ends if it sends a change or a comment.
- At most 16 connections of one address and 64 in all are open. One more is closed with the
  code 1013, and a request for MCP gets 503. One address cannot use up the places of the others.
- When an address ends, its connections close. The tab then asks `GET /api/guest/<page ID>` and gets 401.

### For MCP

`POST /mcp/<page ID>/<secret>`: streamable HTTP with plain JSON answers, no session and no server push. `GET` and `DELETE` are 405. An address
that does not open is 404, as an MCP client takes 401 for the start of a sign-in. The tools and their forms are the operations module's.

### For whoever shares

`Authorization: Bearer <the content of share.key>`. It publishes pages and makes and ends addresses. A wrong key is 401.

| Request                                        | What it does                                                                                                                             |
| ---------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------- |
| `GET /owner/pages`                             | `{version:1, pages:[{page, title, addresses:[{id, edit, kind, name, made}]}]}`, the open addresses only. A page without any is there too |
| `POST /owner/pages/<page ID>/stage`            | `{receipt}` notes a page that will come, and answers as `state` does. Again it changes nothing                                           |
| `DELETE /owner/pages/<page ID>/stage`          | Retires an ID that was never published. 409 `SHARE_OPEN` once the page came, also when it is frozen. Again it changes nothing            |
| `POST /owner/pages/<page ID>`                  | Publishes a page of blocks, below                                                                                                        |
| `GET /owner/pages/<page ID>`                   | `{meta, blocks, threads, replies, revision, files:[{id, name, bytes, sha256}]}`                                                          |
| `GET /owner/pages/<page ID>/state`             | `{state, receipt, revision}`, also of a page that is not there                                                                           |
| `POST /owner/pages/<page ID>/freeze`           | `{revision}`. Stops every change to the page for good. Again it changes nothing                                                          |
| `GET /owner/pages/<page ID>/files/<id>`        | A file's bytes                                                                                                                           |
| `POST /owner/pages/<page ID>/addresses`        | `{id, hash, edit, kind[, name]}` makes an address                                                                                        |
| `DELETE /owner/pages/<page ID>/addresses/<id>` | Ends one. Again it changes nothing                                                                                                       |
| `DELETE /owner/pages/<page ID>/addresses`      | Ends every address of the page in one step                                                                                               |
| `DELETE /owner/pages/<page ID>`                | Removes a frozen page with its files and ends its addresses. 409 `SHARE_OPEN` while it is live. Again it changes nothing                 |

- **Whoever shares makes the secret** and sends its hash. They store the address first, so a lost answer loses none.
- **A page is** `staged`, then `live`, then `frozen`, then `retired`, and never goes back; `none` is an ID that nobody asked for yet, which proves nothing about a request under way. In a frozen page people can still read, and a change, a comment,
  a file or a new address is refused with `SHARE_FROZEN`, checked in the transaction that would store it. `revision` is that of its text, and stays from then on.
  Removing an ID retires it for good.
- **The receipt** is the SHA-256 of the JSON that made the page, in hex. Whoever shares can compute it before they send, and tells from it after a lost answer whether the page is there. They
  stage the page with it first. Files and the page itself are taken only then, and only the request with this receipt makes the page.
- **Publishing** is one `multipart/form-data` request. The first part, `page`, is JSON `{title[, icon], blocks, addresses, files:[{id, name, bytes, sha256}]}` with at least one
  address and the files in the order of their parts. Each further part, `file`, has the ID that the blocks use as its field `name` and the file's name as `filename`. A page is there with all its files and
  addresses or not at all: the files are stored first, then the page with its addresses in one transaction. Files of no page, which a kill can leave, are removed at the next start. The page ID is new and chosen by
  whoever shares. The same request again is no error, whatever people did meanwhile. An ID that another page has, or a removed one had, is `SHARE_EXISTS`.
- **To stop sharing** they freeze the page and end every address, read the page and its files, store them at home, and read them back there: title, icon, every block, and each file's name and bytes. The page at home opens then, and the one here is removed. Nobody writes
  once it is frozen. If reading or storing fails, the page is still here, closed, and they can do it again. If only the removal fails, the answer says so.
- A file that does not match its `sha256` is not taken home. If the page at home has another file with the same ID, the one from here gets a new ID there.
- Limits are those of [blocks](colab-v1.md#limits), with 8 MiB for a file and 256 MiB for one request.
- **A Colab that shares** keeps the workspaces with their keys, and its shared pages with their addresses, in `colab/shares.json` (0600). Its
  panel asks with signed [management requests](colab-v1.md) that name the local page and no revision; `tmt page share` asks the same operations
  over the local socket. An agent gets `share ls` and `share workspace ls` only; neither shows a secret or a key. Each answers `{operationId, share}`:

  | Operation       | Payload                   | More in the answer                                                                                                                                   |
  | --------------- | ------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------- |
  | `share.read`    | `{}`                      |                                                                                                                                                      |
  | `share.start`   | `{workspace}`             |                                                                                                                                                      |
  | `share.address` | `{right, client[, name]}` |                                                                                                                                                      |
  | `share.end`     | `{address}`               |                                                                                                                                                      |
  | `share.copy`    | `{address}`               | `url` instead of `share`; no other answer has it                                                                                                     |
  | `share.stop`    | `{}`                      | `saved`, a new page, if the text did not fit into the one it came from. `comments`, a list of new pages, if the comments did not fit beside the text |

  `share` is `{shared, workspaces[, goes][, unavailable]}`. `shared` is null or `{workspace, reachable, addresses:[{id, right, client[, name]}]}`;
  `goes` is what sharing would copy, `{pictures, files, bytes, missing}`. With a name in `missing` nothing is shared. A hosted workspace has
  `hosted:true`, and with one `goes` has `text`, the page as such a service counts it, and `hostedText`, the most it takes.
  `share` has `working`, `start` or `stop`, while the serve is at a start or stop that the panel asked for.
  Over the local socket `share.read` also answers `busy:true` beside `share` while any change of the page's sharing is at work; until the page has an
  address, `share ls` then says so instead of naming `share stop`.

- **A start or stop from the panel may outlast its request**, as Remote ends each request after 15 seconds. After 10 seconds the serve answers 503
  `COLAB_SHARE_UNFINISHED` and goes on by itself, for 5 minutes at most. The same request again waits for the same work and gets its result, and a page has
  one such work at a time: another start or stop is refused with `COLAB_SHARE_REFUSED` meanwhile. If nobody asks again, a start is finished, or undone if it fails; a stop is finished, or can be asked for again if the service
  does not answer. When the serve itself ends meanwhile, `share.stop` ends what is left.

- `GET /api/serve-release` of a build that can share has `sharing:true`, and the app shows the Share dialog only then.
- **The local page takes no change while it is shared.** An edit, archiving and deleting are refused with `COLAB_SHARED`. The files that visitors
  added come back first, then the text as one change of the same page, followed by a list of the comments made meanwhile. Blocks that were deleted
  meanwhile do not come back. Every page comes home, also one that is at the limits of a page. A page that is too large for the service to make is
  refused with `COLAB_SHARE_TOO_LARGE`. A service from before topic blocks (#9479) refuses a page that has one: the serve then answers
  `COLAB_SHARE_SERVICE_OLD`, nothing is shared, and the page stays open here.
- **A service that is gone** must not keep the local page closed. `share.stop` with `{keepLocal:true, confirmed:true}`, in the command
  `share stop PAGE --keep-local --yes`, opens it with the text from before the sharing. It is refused with `COLAB_SHARE_STILL_THERE` when the service
  answers and has the page. Without `confirmed` it is refused with `COLAB_CONFIRMATION_REQUIRED`. The answer has `unconfirmed:true` when the service
  did not say that nobody can open the page there: an old address may still show the copy. The command then says so, with `stopped:false`, and
  `share ls` shows it. `share.stop` of the page ends such shares too and deletes the copies there. When the page is not shared, that is all it does, and it answers `earlier:true`. When it is, `unconfirmed:true` says that an earlier share did not end.
  `undeleted:true` says that all is home and open here, and that the service still has its closed copy, which nobody can open. `share ls` shows it, and `share.stop` again deletes it.
  A copy whose text was given up is such a one too. A workspace is not removed while a page is shared there, or while its service answers and may have
  a copy. When the service is gone, another one or another computer's, a person can remove it all the same: the command names each page and address
  that may still be online, and asks. A note without key and secret stays in `share ls` as `mayBeOnline`, until a person clears it with
  `share forget PAGE`. A service that does not answer proves nothing about its copies.
- **An end that nobody confirmed** is said to be one: the address may still open, it stays in the list, and the local page stays read-only. Only a
  person asks again.
- After a 503 `COLAB_SHARE_UNREACHABLE` it is not known what the service did, and `share.read` tells what is so here. Every request can be made again,
  and a `share.start` that was cut off goes on with the same page there, or begins anew if that one was taken back. `share.stop` undoes it. A page that came through after all is shared: people may have written in it, so it is only
  deleted after it came home. An ID is only retired while its page never came, which the service checks in the same step. Any other start makes a new page ID and a new address.

## A hosted service

The same service as a Worker at Cloudflare, at a name of its own below a domain of whoever shares, `https://<host>`. Its rules are those of `sharepage`, and what is above
holds except for the following. [Its guide](../worker/README.md) has the Worker's build, its daily limits and its checks.

- **Closed to others.** Cloudflare Access stands before that name, and the Worker checks its signed token itself, before a route, a file or a page:
  signature, issuer, audience, times, and who it is. Without a whole configuration, without the team's keys or in any doubt it answers 403 `SIGN_IN` or 503 and nothing else.
  Two may enter, each to one part: one person to the pages, and the service token of this computer to `/owner/`, where the key is needed as well.
- **A page opens by signing in, and by nothing else.** Its address is `https://<host>/<page ID>` and holds no secret. A page is published with one grant,
  `{id, kind:"person", edit, name, hash}`. `hash` is SHA-256 of `tmt-colab-person-v1`, a line feed and the person's address in lower case, so another person never gets what somebody
  else had. A grant of the kind `browser` or `mcp` is refused with 400. `name` stands beside the person's comments, on each of their devices alike, and `GET /api/guest/<page ID>` tells it.
  No header, first message or name from the browser says who somebody is.
- **What changes something names its site.** Every request of a person other than a plain `GET`, and the WebSocket, needs an `Origin` that is exactly the service's.
- **A connection lasts 15 minutes at most**, and never longer than the sign-in that opened it. Traffic moves neither, and an idle one ends too. The tab opens the next one itself.
  Before each message in either direction the service looks at that time, at the grant, and at the settings that the connection was opened under.
- **The registration** is a number from 1 to 9007199254740991 that goes up with each change of the whole service: a new key or computer, another person or application, shutting down and
  opening. The clock is in it, so another computer's is higher without asking the one before. Every request to `/owner/` carries it as `X-Colab-Registration`, and any other than the
  service's own gets 409 `SHARE_REPLACED`, once the key was right.
- **A change of the whole service is done when each page has it.** After a deployment `POST /owner/apply` asks every page. Each keeps the number, ends the connections
  that were let in before, and serves under no earlier number again. The answer is `{registration, pending:[<page ID>]}`: the pages that did not say so within 3 seconds. The
  same request asks them again, and until none is left the change is not called done.
- **Whether the service is open is decided in one order.** The index counts each decision to close or open, and each page keeps the highest number that it was told and refuses an
  earlier one. `POST /owner/apply` takes `{shut:true}`, or `{open:true, after:<number>}` with the `decision` of `GET /owner/pages` from before the change was put there. That number is from before
  the pages are asked for the list, and whoever opens asks for it once: without an answer a person gives the command again. Once anything else
  was decided since, such an opening gets 409 `SHARE_SUPERSEDED`, however late it comes, and so does one, to open or to close, that was overtaken while the pages were asked. The same opening may be asked for
  again. The index answers everything only under the settings that the request was let in by, and serves under no earlier registration again.
- **`/` is the list of the pages,** from `GET /api/pages`, for the person alone: `{pages:[{id, title[, icon], state, sharedBy, at}]}`. Each page looks at the grant before it tells its row,
  and one without a grant is left out. All are asked at once. One that does not answer within 3 seconds is left out, and hides no other. `sharedBy` is an optional member of the
  publication. `GET /owner/pages` has only `page` for such a one, which says nothing about its addresses, and says `incomplete:true`.
- **The person can close everything without the computer that shares:** `POST /api/close`, answered with `{pending}` as above. From then on, also after a restart, a new deployment or another
  number, no page is opened, listed or published, with 503 `SHARE_CLOSED`. Whoever shares can still read and remove. Only an opening ends it, which
  `tmt page share hosted open` sends.
- A browser asks with `X-Requested-With: XMLHttpRequest`, so that Access answers 401 instead of sending it on. Only
  `SHARE_ENDED` ends a page there. After any other 401 and after `SIGN_IN` the tab keeps the page and unsent text, and has a link to `/signed-in`.
- **An end** holds here too: the address is checked right before each frame and each 512 KiB of a file is handed to Cloudflare, so nothing follows
  the answer of an end. What Cloudflare or the network has by then may still arrive.
- **One host.** `/owner/` takes the key in `Authorization` and nothing with an `Origin`. Whoever shares follows no redirect and uses no proxy.
- **MCP** has no way in yet.
- **`GET /owner/pages`** also has `limits:{pageBytes, files, fileBytes}` and `publishing`: `open`, `daily` with `until`, or `closed`. Whoever shares
  asks this first. When it is not `open`, or the page is above a limit, nothing of the page is sent, and the refusal names its size and the limit.
- **A page has at most 4 MiB:** its title and icon and its blocks as JSON, and 2 KiB for each file.
- **Publishing in pieces.** `PUT /owner/pages/<page ID>/files/<id>` brings the bytes of one file with `X-Content-SHA256` in lowercase hex. Then
  `POST /owner/pages/<page ID>` with that JSON alone makes all of it visible at once. Each may be sent
  again. Files whose page never comes go 24 hours after the last one. 409 `SHARE_INCOMPLETE` means that a file did not come.
- **A visitor's file** comes as bytes too: `PUT /api/guest/<page ID>/files/<id>` with `X-Content-SHA256` and the percent-encoded name in `X-Colab-Name`. `GET /api/guest/<page ID>`
  says so with `stream:true`.
- **It keeps the last 200 changes of a page.** A tab that missed more gets the whole page.
- **A page of an earlier build is brought up to date** when it is first used. Its text, comments, files and addresses stay.
- **Its own daily limits** end with 429 `SHARE_DAILY_LIMIT` and `Retry-After` until midnight UTC, before Cloudflare's.
  They stop neither ending nor taking home.
- **When Cloudflare's day is used up**, ending and taking home count as unanswered. The end is said to be unconfirmed, and the page here
  stays read-only until all of it came home.
- **Shut down** (`CLOSED`), it answers guests, uploads and publishing with 503 `SHARE_CLOSED` and closes connections. Reading, ending and removing go on for whoever shares.

### Whether the Mac answers

Remote on the computer of whoever shares keeps **one** connection to the service, however many pages it has. A page can ask over it whether that computer answers.
Nothing else goes over it: no talk, no page and no request of a browser.

`GET /owner/line` opens it, a WebSocket with the protocol `colab-line-v1`, let in as all of `/owner/`. Each message is one JSON object in a text message of at most 1,024 bytes,
with exactly these members. `nonce` is 16 random bytes in base64url.

| From        | Message                                  |                               |
| ----------- | ---------------------------------------- | ----------------------------- |
| The Mac     | `{channel:0, type:"hello", version:1}`   | First, within 10 seconds      |
| The service | `{channel:0, type:"welcome", version:1}` | The line stands               |
| The service | `{channel:0, type:"ask", nonce}`         | For a question of a page      |
| The Mac     | `{channel:0, type:"answer", nonce}`      | The same `nonce`, immediately |

- Channel 0 is the line itself. Another channel or type, a missing or added member and a binary message end the line with 1008, on either side.
- 4002 ends a line whose `version` the service does not know. 4001 ends the older line when a newer one has said hello.
- A line ends at the end of its sign-in or 15 minutes after it was let in, whichever comes first. Nothing that goes over it moves that. The Mac opens the next one a minute earlier and keeps the old one until the next has its welcome, so a question always finds a line.
- The Mac sends a ping frame each 45 seconds. The runtime answers it, and the service's object sleeps on.
- The service holds a line against its present settings, key and sign-in whenever it uses it, as a deployment does not end the connections of an object that sleeps.

**`GET /api/mac`**, for the person, answers `{mac:"answers"}` or `{mac:"silent"}`, and never from an earlier answer:

- `answers`: this question's `nonce` came back within 5 seconds.
- `silent`: there is no line, or nothing came back in that time. An answer that comes later is dropped.
- Anything else, as 429 `BUSY` after 20 questions in a minute, 503, or no reply, means that it is **not known**. So does a line that ran out, and a line or a setting that changed during the question.

Questions at the same time share one. The answer proves that Remote runs there and holds the line, not that an agent is free, and not that this browser is on that computer.

### Making, shutting down and deleting it

`tmt page share hosted` is for a person only and runs Cloudflare's tool Wrangler in one fixed version, which npx fetches after a yes.

**What a person makes by hand, once and in this order:** a service token, the Access application for exactly this name, an empty Worker `tmt-<host with dashes>` with the name as its
custom domain, and an account API token with the role [Workers Editor for this Worker alone](https://developers.cloudflare.com/workers/authorization/workers/). `deploy` prints the steps until
they are done. TMT changes no domain, DNS record or rule, and its configuration for Wrangler names none. An account-wide token could move other names, so it should not be used.

| Command                                                | What it does                                                                                                                                    |
| ------------------------------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------------------- |
| `deploy NAME --host HOST --worker DIR [--app-dir DIR]` | First puts an empty program into the Worker. After `access`, puts the service there. Again, it updates the program. `--new-key` changes the key |
| `access NAME`                                          | Asks for the team, the AUD tag, the person, their name and the service token, and proves that the address is closed. Again, it changes them     |
| `close NAME`, `open NAME`                              | Shuts it down for guests, or ends that, also what the person closed there                                                                       |
| `remove NAME`                                          | Says how a person deletes the Worker. When it does not answer any more, forgets the workspace and its key, after the name was typed             |

- `--dry-run` of `deploy`, `close` and `open` builds and checks everything, sends nothing and needs no account.
- **The key** is 32 random bytes, kept in `shares.json` before the deployment. Cloudflare gets its SHA-256 only. It is never printed. Cut off anywhere, the same command
  goes on with the same key. Until the service answered with it, the workspace takes no page.
- **The token** comes from `CLOUDFLARE_API_TOKEN`, with `CLOUDFLARE_ACCOUNT_ID`. TMT reads neither beyond whether it is there, and keeps none. A login of Wrangler is not used in its place.
- **HOST** is a name below a domain, for this service alone. Before anything is uploaded, the token has to find the Worker. `access` proves that the name leads to this Worker: over the name,
  the empty program says a random value of its last upload. Later the service's key proves the same.
- **Cost.** Before anything is put there, both steps say that a paid plan needs a spending limit for Workers and one for Durable Objects, and go on only after a yes. TMT cannot
  see whether they are set. The service's own daily limits stay on, whatever the plan.
- **The empty program** has no page, file or storage and answers nobody. `access` counts as proven only when Access sent a stranger to the team's sign-in and turned away a wrong token and a
  stranger's live connection, and this computer got through, also with a live connection. Each deployment of the service asks as a stranger again first.
- **The service token** of this computer is typed in without being shown and kept in `shares.json`. The person's address goes to Cloudflare as a secret of the Worker and is not kept
  here, only the hash that a grant has.
- The Worker has no logs, traces, log exports or source maps, and no `workers.dev`, version or preview address.
- **`close` says that it is shut down only after a guest was refused by the service.** It resets open pages at once. Otherwise it says that this is not confirmed, and how to
  delete the Worker in the dashboard. Later deployments keep it shut.
- **`close` stays, however slow an `open` is** that began before it, here or on the service's own page. Such an `open` says that it was overtaken.
- **`open` says that it is open again only after the service said so itself:** it answers a request without a person with 403 `SIGN_IN`, every page has the change, and `publishing` is
  `open` or `daily`. Any other answer, or none, leaves the workspace shut down here.
- `remove` is refused while a page is shared there or may be, and while the service still answers.
- **Another computer takes the service over** with the same commands and the same HOST. Before anything is uploaded, `deploy`, `access`, `close` and `open` read what the Worker holds: whether
  it has an owner's key, and the registration in force. What cannot be read stops the command. `deploy` on a computer that the service does not listen to asks first and uploads nothing.
  After a yes, `access` proves that strangers are turned away and then gives the service the new computer's key and a higher number. The program, the pages and their addresses stay, also a
  service that is shut down. The computer before can change nothing there; its shared pages stay read-only until a person opens them there without the shared text, or takes the service back
  with the same question. `remove` on it forgets the workspace only there.
- **What the other computer left online comes home with `tmt page share hosted home NAME`,** as new pages here. It lists every page of the service that this computer did not share, and asks once.
  Each page goes the way of `tmt page share stop`: closed there, read, stored and read back here, then deleted there. The new page's ID comes from the service's page, so another try makes no second
  one. Once a page is home, another try only deletes the copy there, and leaves alone what was written here since. One page that does not come keeps no other.
  Each page has a line of its own that says how it went, and the end says that nothing was deleted online only when that is certain.

## Errors

`{code}`, and nothing about what exists. Whoever asks turns it into a sentence.

| Status           | Code                | When                                                                       |
| ---------------- | ------------------- | -------------------------------------------------------------------------- |
| 400              | `INVALID`           | The request has another form, or `Host` or `Origin` do not fit             |
| 401, for MCP 404 | `SHARE_ENDED`       | The address was ended or never was one, or is of another person            |
| 401              | `SHARE_KEY`         | The key of whoever shares is wrong                                         |
| 403, hosted      | `SIGN_IN`           | Not signed in, or not for this part                                        |
| 403              | `SHARE_VIEW_ONLY`   | A file sent with an address to view                                        |
| 404              | `NOT_FOUND`         | Not in the lists above, or no such page for whoever shares                 |
| 409, hosted      | `SHARE_REPLACED`    | Another computer has taken over, or the number is missing                  |
| 409              | `SHARE_OPEN`        | The page is not frozen                                                     |
| 409              | `SHARE_FROZEN`      | Whoever shares the page takes it back, so nothing on it changes            |
| 409              | `SHARE_EXISTS`      | The ID or hash is taken by something else                                  |
| 409              | `FILES_FULL`        | The page has 128 files, or 55 MiB                                          |
| 413              | `CAPACITY`          | Larger than a limit                                                        |
| 507              | `SHARE_DISK`        | The disk is full or read-only. Nothing was stored                          |
| 409, hosted      | `SHARE_INCOMPLETE`  | A file of the page did not come                                            |
| 429, hosted      | `SHARE_DAILY_LIMIT` | Used up for today                                                          |
| 409, hosted      | `SHARE_SUPERSEDED`  | A later decision about the service stands                                  |
| 503, hosted      | `SHARE_CLOSED`      | Shut down                                                                  |
| 503              | `UNAVAILABLE`       | Stopping, too many connections, or the store failed. Nothing was confirmed |

## From an address to the page

The door turns a secret into a `pageops.Visit` ([Go](../../../go/internal/adapters/colab/pageops/visit.go)), which reaches one page and nothing else. MCP has no other way in. The browser's connection has
the same checks. Each call checks the address again, and `GuestMay` holds in each.

## Memory

The service holds a page in memory while somebody has it open, and gives it back about 5 minutes after the last use. What it holds of one page has a
bound: its text (4 MiB), its last changes (4 MiB) and its comments. All open pages together have no bound of their own.

Measured on a Mac. "In use" is what is left after a forced collection, and "highest" is the Go heap at its largest, which the process gives back to the
system only slowly:

| Pages                                                                           | In use  | Highest |
| ------------------------------------------------------------------------------- | ------- | ------- |
| One, growing to 0.7 MB in 532 edits, 2 tabs                                     | 3 MiB   | 7 MiB   |
| One of 4 MB with 2,000 comments and 8 tabs, after 500 edits                     | 9 MiB   | 54 MiB  |
| One of 0.5 MB, its whole text replaced 230 times                                | 9 MiB   | 41 MiB  |
| 20 of 4 MB, one after another within 3 minutes; each more page adds about 6 MiB | 119 MiB | 282 MiB |
| The same 20, 7 minutes after the last tab closed                                | 2 MiB   |         |
