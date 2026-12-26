// Run only with synthetic data and a local workerd. Pass --hour to sustain
// overlapping edits and MCP requests for one hour after the boundary cases.
import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { randomUUID } from 'node:crypto';
import { local, key, access, grant, sha, tab } from './local.mjs';

const dir = mkdtempSync(join(tmpdir(), 'colab-memory-'));
const owner = key(),
  admin = access(owner),
  MiB = 1 << 20;
let server,
  peak = 0,
  requests = 0,
  rows;
async function call(path, method, headers, body) {
  const reply = await server.ask(path, method, headers, body);
  const raw = await reply.text();
  assert.ok(reply.ok, path + ' ' + reply.status + ' ' + raw.slice(0, 80));
  assert.equal(reply.headers.get('X-Trial-Boots'), '1');
  peak = Math.max(peak, Number(reply.headers.get('X-Trial-Memory')));
  rows = JSON.parse(reply.headers.get('X-Trial-Rows'));
  requests++;
  return raw ? JSON.parse(raw) : null;
}
async function publish(n, large = false) {
  const id = randomUUID(),
    secret = key(),
    agent = key(),
    title = 'Sample ' + n,
    path = '/owner/pages/' + id;
  const blocks = {};
  for (let i = 0; i < (large ? 2000 : 30); i++) {
    blocks[randomUUID()] = {
      type: 'paragraph',
      parent: 'root',
      pos: 'm' + String(i).padStart(5, '0') + 'm',
      props: {},
      text: { s: 'x'.repeat(large ? 1967 : 180), marks: [] },
    };
  }
  const block = Object.keys(blocks)[0];
  if (large) {
    const size =
      JSON.stringify(blocks).length + JSON.stringify({ title, pageType: 'blocks' }).length;
    blocks[block].text.s += 'z'.repeat(4 * MiB - size);
    assert.equal(
      JSON.stringify(blocks).length + JSON.stringify({ title, pageType: 'blocks' }).length,
      4 * MiB
    );
  }
  const raw = JSON.stringify({
    title,
    blocks,
    addresses: [grant(secret), grant(agent, 'mcp')],
    files: [],
  });
  await call(path, 'POST', admin, large ? raw.padEnd(5 * MiB) : raw);
  const tool = async (name, args) => {
    const r = await call(
      '/mcp/' + id,
      'POST',
      { ...access(agent), 'Content-Type': 'application/json' },
      JSON.stringify({
        id: 1,
        jsonrpc: '2.0',
        method: 'tools/call',
        params: { name, arguments: args },
      })
    );
    assert.ok(r.result && !r.result.isError, JSON.stringify(r).slice(0, 160));
  };
  return { id, title, secret, block, path, tool, read: () => call(path, 'GET', admin) };
}

async function run() {
  server = await local(dir, process.argv[2], owner);
  const small = [];
  for (let n = 0; n < 8; n++) {
    const p = await publish(n);
    const client = await tab(server.base, p.id, p.secret);
    small.push({ ...p, ...client, number: 0 });
  }
  const big = await publish(9, true);
  const second = await publish(10, true);
  console.log('Before upload', { peak, requests });
  const bytes = new Uint8Array(8 * MiB);
  for (let i = 0; i < 16; i++) bytes.fill(i, i * 524288, (i + 1) * 524288);
  const path = '/owner/pages/' + randomUUID(),
    file = randomUUID(),
    filePath = path + '/files/' + file;
  const digest = sha(bytes);
  await call(filePath, 'PUT', { ...admin, 'X-Content-SHA256': digest }, bytes);
  await call(
    path,
    'POST',
    admin,
    JSON.stringify({
      title: 'Upload',
      addresses: [grant(key())],
      files: [{ id: file, name: 'example', bytes: bytes.length, sha256: digest }],
      blocks: {
        [randomUUID()]: {
          type: 'image',
          parent: 'root',
          pos: 'a',
          props: { images: [{ src: 'colab-attachment:' + file }] },
        },
      },
    })
  );
  const fileResult = await server.ask(filePath, 'GET', admin);
  assert.equal(fileResult.status, 200);
  assert.equal(sha(new Uint8Array(await fileResult.arrayBuffer())), digest);
  peak = Math.max(peak, Number(fileResult.headers.get('X-Trial-Memory')));
  const maxPiece = Number(fileResult.headers.get('X-Trial-Piece'));
  assert.ok(maxPiece >= 524288 && maxPiece <= 524288 + 2048);
  console.log('Two full pages and an 8 MiB upload', { peak, requests, maxPiece, rows });
  if (process.argv.includes('--upload')) return;
  for (let i = 0; i < 128; i++)
    await big.tool('comment', { block: big.block, body: 'a'.repeat(16 << 10) });
  async function verify() {
    const home = await big.read();
    assert.equal(home.meta.title, big.title);
    assert.equal(home.threads.length, 128);
    assert.equal(
      home.threads.reduce((sum, t) => sum + t.comments[0].body.length, 0),
      2 * MiB
    );
    assert.equal(Object.keys(home.blocks).length, 2000);
    assert.equal((await second.read()).meta.title, second.title);
  }
  await verify();
  console.log('Full GET with 2 MiB comments', { peak, requests, rows });
  const start = performance.now();
  async function round(n) {
    const p = small[n % small.length];
    const change = {
      number: ++p.number,
      base: p.number,
      ops: [{ id: p.block, text: [{ i: 'z' }] }],
    };
    p.send({ type: 'page-change', change });
    const [done] = await Promise.all([
      p.next('page-changed'),
      (n % 8 ? small[(n + 1) % 8] : second).tool('read_page', {}),
    ]);
    assert.equal(done.revision, p.number + 1);
  }
  const hour = process.argv.includes('--hour');
  // Traffic is paced at one edit and one independent read every six seconds.
  // Each request verifies a revision. No observation loop runs alongside it.
  if (hour) {
    await new Promise((resolve, reject) => {
      let n = 0,
        inflight = false;
      const traffic = setInterval(async () => {
        if (inflight) return;
        inflight = true;
        try {
          await round(n++);
          if (performance.now() - start >= 3600000) {
            clearInterval(traffic);
            resolve();
          }
        } catch (err) {
          clearInterval(traffic);
          reject(err);
        } finally {
          inflight = false;
        }
      }, 6000);
    });
  } else for (let n = 0; n < 16; n++) await round(n);
  for (const p of small) {
    p.socket.close();
    const home = await p.read();
    assert.equal(home.meta.title, p.title);
    assert.equal(home.blocks[p.block].text.s, 'z'.repeat(p.number) + 'x'.repeat(180));
  }
  await verify();
  console.log({
    seconds: (performance.now() - start) / 1000,
    edits: small.reduce((n, p) => n + p.number, 0),
    requests,
    peak,
    rows,
  });
}
try {
  await run();
} finally {
  if (server) await server.stop();
  rmSync(dir, { recursive: true, force: true });
}
