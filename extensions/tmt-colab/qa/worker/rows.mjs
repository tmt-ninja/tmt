// Counts the rows that one edit reads and writes. They may not grow with what a
// page or one block keeps of earlier versions, or the service refuses edits. A
// page of an earlier build is brought up to date first.
// Usage: WORKERD=/path/to/workerd node rows.mjs BUNDLE
import assert from 'node:assert/strict';
import { randomUUID } from 'node:crypto';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { access, key, local, person, sha, signedIn, stage } from './local.mjs';

const dir = mkdtempSync(join(tmpdir(), 'colab-rows-'));
const owner = key(),
  admin = access(owner);
let server = await local(dir, process.argv[2], owner);
const blocks = 600,
  edits = 120;

async function ask(path, method, headers, body) {
  const reply = await server.ask(path, method, headers, body);
  const raw = await reply.text();
  assert.ok(reply.ok, reply.status + ' ' + raw.slice(0, 200));
  return raw ? JSON.parse(raw) : null;
}

async function publish(count = blocks, letters = 180) {
  const id = randomUUID(),
    path = '/owner/pages/' + id,
    ids = Array.from({ length: count }, () => randomUUID());
  const raw = JSON.stringify({
    title: 'Sample',
    addresses: [signedIn()],
    files: [],
    blocks: Object.fromEntries(
      ids.map((block, i) => [
        block,
        {
          type: 'paragraph',
          parent: 'root',
          pos: 'm' + String(i).padStart(5, '0') + 'm',
          props: {},
          text: { s: 'x'.repeat(letters), marks: [] },
        },
      ])
    ),
  });
  await stage(server, path, admin, raw);
  await ask(path, 'POST', admin, raw);
  const tab = await person(server.base, id);
  let revision = 1;
  const edit = async (ops) => {
    const change = { number: revision, base: revision, ops };
    tab.send({ type: 'page-change', change });
    const done = await tab.next('page-changed');
    assert.equal(done.revision, ++revision, 'edit: ' + JSON.stringify(done));
  };
  return { id, path, ids, tab, edit };
}
const typed = (id, n = 90) => ({ id, text: [{ d: n }, { i: 'y'.repeat(n) }] });

// A page with the most blocks that is allowed, the deleted ones included, with all
// the changes it keeps and a thousand known tabs. A person works on it all day
// within the daily limit.
async function full(deleted) {
  const count = 2048 - deleted;
  const { id, path, ids, tab, edit } = await publish(count, 1000);
  await edit([typed(ids[0])]);
  tab.socket.close();
  const fill = { ...admin, 'X-Trial-Fill': 'tabs', 'X-Trial-Tabs': '1000' };
  await ask(path, 'GET', { ...fill, 'X-Trial-Deleted': String(deleted) });
  const told = {};
  for (const when of ['before', 'after']) {
    const now = await person(server.base, id);
    let revision = now.joined.revision;
    const counted = () => ask(path, 'GET', { ...admin, 'X-Trial-Fill': '0' });
    const reads = [],
      times = [];
    for (let number = 1; number <= 20; number++) {
      const start = await counted();
      const change = { number, base: revision, ops: [typed(ids[50 * number])] };
      const begun = performance.now();
      now.send({ type: 'page-change', change });
      assert.equal((await now.next('page-changed')).revision, ++revision);
      times.push(performance.now() - begun);
      reads.push((await counted()).reads - start.reads);
    }
    now.socket.close();
    const state = await server.ask(path + '/state', 'GET', admin);
    const memory = Number(state.headers.get('X-Trial-Memory'));
    told[when + ' a restart'] = {
      read: Math.max(...reads),
      ms: Math.round(times.sort((a, b) => a - b)[10]),
      memory,
    };
    await server.stop();
    server = await local(dir, process.argv[2], owner);
  }
  console.log(JSON.stringify({ blocks: count, deleted, tabs: 1000, ...told }));
  for (const { read } of Object.values(told))
    assert.ok(read <= 500, 'an edit of a full page reads ' + read + ' rows');
}

// One block was changed very often by the person who changes it now.
async function history(versions) {
  const { path, ids, tab, edit } = await publish();
  await edit([typed(ids[0])]);
  const fill = { ...admin, 'X-Trial-Fill': String(versions), 'X-Trial-Size': '279' };
  await ask(path, 'GET', { ...fill, 'X-Trial-Block': ids[0] });
  const count = () => ask(path, 'GET', { ...admin, 'X-Trial-Fill': '0' });
  const before = await count();
  await edit([typed(ids[0])]);
  const now = await count();
  tab.socket.close();
  assert.equal(now.held, before.held + 1);
  const told = { history: versions, read: now.reads - before.reads };
  console.log(JSON.stringify({ ...told, written: now.writes - before.writes }));
  return told.read;
}

// The largest change, on a page that is full of very small versions.
async function large() {
  const { path, ids, tab, edit } = await publish();
  await edit([typed(ids[599])]);
  const fill = { ...admin, 'X-Trial-Fill': '83000', 'X-Trial-Size': '101' };
  await ask(path, 'GET', { ...fill, 'X-Trial-Block': ids[599] });
  const count = () => ask(path, 'GET', { ...admin, 'X-Trial-Fill': '0' });
  const before = await count();
  await edit(ids.slice(0, 256).map((id) => typed(id, 10)));
  const now = await count();
  tab.socket.close();
  assert.ok(now.held <= before.held + 256 - 64);
  assert.equal(now.bytes, now.sum);
  const written = now.writes - before.writes;
  console.log(JSON.stringify({ large: 256, read: now.reads - before.reads, written }));
  // What a change is granted at the least, see limits.mjs.
  assert.ok(written <= 1280, 'the largest change writes ' + written + ' rows');
}

// Far too many versions: one edit starts the cleanup, which goes on by itself
// after a failure and a restart.
async function cleanup() {
  const { path, ids, tab, edit } = await publish();
  await edit([typed(ids[0])]);
  const fill = { ...admin, 'X-Trial-Fill': '120000', 'X-Trial-Size': '101' };
  await ask(path, 'GET', { ...fill, 'X-Trial-Block': ids[0] });
  await server.ask(path, 'GET', { ...admin, 'X-Trial-Fill': 'cut' });
  await edit([typed(ids[1])]);
  tab.socket.close();
  const count = () => ask(path, 'GET', { ...admin, 'X-Trial-Fill': '0' });
  assert.ok((await count()).bytes > 8 << 20);
  await server.stop();
  server = await local(dir, process.argv[2], owner);
  const until = Date.now() + 30000;
  let now = await count();
  while (now.bytes > 8 << 20) {
    assert.ok(Date.now() < until, 'the cleanup stopped at ' + now.bytes);
    await new Promise((resolve) => setTimeout(resolve, 100));
    now = await count();
  }
  assert.equal(now.bytes, now.sum);
  assert.ok(now.bytes > (8 << 20) - 512 * 101, 'too much was removed');
}

// A page of the layout before this one, with a comment and a file.
async function earlier() {
  const page = await publish();
  const guest = '/api/guest/' + page.id,
    file = randomUUID(),
    data = Buffer.from('sample');
  const say = async (tab, body) => {
    const comment = { block: page.ids[0], body };
    tab.send({ type: 'comment', operation: randomUUID(), comment });
    assert.equal((await tab.next('commented')).code, undefined);
  };
  await page.edit([typed(page.ids[0])]);
  await say(page.tab, 'Before');
  const upload = { 'X-Content-SHA256': sha(data), 'X-Colab-Name': 'sample.txt' };
  await ask(guest + '/files/' + file, 'PUT', upload, data);
  page.tab.socket.close();
  await ask(page.path, 'GET', { ...admin, 'X-Trial-Fill': '30000' });
  const old = await server.ask(page.path, 'GET', { ...admin, 'X-Trial-Fill': 'old' });
  assert.equal(old.status, 204);
  // The first time is cut off, and the next one does all of it.
  assert.equal((await server.ask(page.path, 'GET', admin)).status, 503);
  const tab = await person(server.base, page.id);
  const revision = tab.joined.revision;
  const change = { number: 1, base: revision, ops: [typed(page.ids[1])] };
  tab.send({ type: 'page-change', change });
  assert.equal((await tab.next('page-changed')).revision, revision + 1);
  await say(tab, 'After');
  const reply = await server.ask(page.path + '/files/' + file, 'GET', admin);
  assert.equal(await reply.text(), 'sample');
  tab.socket.close();
  const count = await ask(page.path, 'GET', { ...admin, 'X-Trial-Fill': '0' });
  assert.equal(count.bytes, count.sum);
  assert.equal((await ask(page.path + '/state', 'GET', admin)).state, 'live');
  assert.equal((await server.ask(page.path + '/freeze', 'POST', admin)).status, 200);
  const home = await ask(page.path, 'GET', admin);
  for (const block of page.ids.slice(0, 2))
    assert.equal(home.blocks[block].text.s, 'y'.repeat(90) + 'x'.repeat(90));
  const said = home.threads.flatMap(({ comments }) => comments.map(({ body }) => body));
  assert.deepEqual(said.sort(), ['After', 'Before']);
  assert.equal((await server.ask(page.path, 'DELETE', admin)).status, 204);
}

async function measure(versions) {
  const { path, ids, tab, edit } = await publish();
  const count = (fill = 0) => ask(path, 'GET', { ...admin, 'X-Trial-Fill': String(fill) });
  await count(versions);
  const reads = [],
    writes = [];
  let before = await count();
  for (let n = 1; n <= edits; n++) {
    await edit([typed(ids[n])]);
    const now = await count();
    reads.push(now.reads - before.reads);
    writes.push(now.writes - before.writes);
    before = now;
  }
  tab.socket.close();
  // The page has the right sum, and at the limit the oldest have gone.
  assert.equal(before.bytes, before.sum);
  if (versions === 30000) assert.ok(before.held < versions + edits, 'nothing was removed');
  else assert.equal(before.held, versions + edits);
  const told = {
    versions,
    held: before.held,
    first: reads[0],
    last: reads.at(-1),
    most: Math.max(...reads),
  };
  console.log(JSON.stringify({ ...told, mostWritten: Math.max(...writes) }));
  return told;
}

try {
  await full(0);
  await full(1000);
  const [few, ...more] = [await measure(2000), await measure(10000), await measure(30000)];
  for (const { most } of more) assert.ok(most <= few.most + 20, 'an edit reads ' + most + ' rows');
  const [short, long] = [await history(200), await history(28000)];
  assert.ok(long <= short + 20, 'a block with a history reads ' + long + ' rows');
  await large();
  await earlier();
  await cleanup();
} finally {
  await server.stop();
  rmSync(dir, { recursive: true, force: true });
}
