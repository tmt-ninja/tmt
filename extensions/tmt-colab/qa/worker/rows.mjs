// Counts the rows that one edit reads. It may not grow with what a page keeps of
// earlier versions and changes, or the service refuses edits.
// Usage: WORKERD=/path/to/workerd node rows.mjs BUNDLE
import assert from 'node:assert/strict';
import { randomUUID } from 'node:crypto';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { access, key, local, person, signedIn, stage } from './local.mjs';

const dir = mkdtempSync(join(tmpdir(), 'colab-rows-'));
const owner = key(),
  admin = access(owner);
const server = await local(dir, process.argv[2], owner);
const blocks = 600,
  edits = 120;

async function ask(path, method, headers, body) {
  const reply = await server.ask(path, method, headers, body);
  const raw = await reply.text();
  assert.ok(reply.ok, reply.status + ' ' + raw.slice(0, 200));
  return raw ? JSON.parse(raw) : null;
}

async function measure(versions) {
  const id = randomUUID(),
    path = '/owner/pages/' + id,
    ids = Array.from({ length: blocks }, () => randomUUID());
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
          text: { s: 'x'.repeat(180), marks: [] },
        },
      ])
    ),
  });
  await stage(server, path, admin, raw);
  await ask(path, 'POST', admin, raw);
  const tab = await person(server.base, id);
  const count = (fill = 0) => ask(path, 'GET', { ...admin, 'X-Trial-Fill': String(fill) });
  await count(versions);
  const reads = [],
    writes = [];
  let before = await count();
  for (let n = 1; n <= edits; n++) {
    const change = {
      number: n,
      base: n,
      ops: [{ id: ids[n], text: [{ d: 90 }, { i: 'y'.repeat(90) }] }],
    };
    tab.send({ type: 'page-change', change });
    const done = await tab.next('page-changed');
    assert.equal(done.revision, n + 1, 'edit ' + n + ': ' + JSON.stringify(done));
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
  return { ...told, path };
}

try {
  const [few, ...more] = [await measure(2000), await measure(10000), await measure(30000)];
  for (const { most } of more) assert.ok(most <= few.most + 20, 'an edit reads ' + most + ' rows');
  // A page of the layout before this one is refused by name.
  await ask(few.path, 'GET', { ...admin, 'X-Trial-Fill': 'old' });
  for (const [path, method] of [
    [few.path, 'GET'],
    [few.path, 'DELETE'],
    [few.path + '/state', 'GET'],
  ]) {
    const reply = await server.ask(path, method, admin);
    assert.equal(reply.status, 409, path);
    assert.equal((await reply.json()).code, 'SHARE_OLD_LAYOUT');
  }
} finally {
  await server.stop();
  rmSync(dir, { recursive: true, force: true });
}
