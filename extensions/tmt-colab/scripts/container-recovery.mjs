// Standalone Linux CI check. Only Docker's fresh, disposable volume is ever mounted.
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { basename, resolve } from 'node:path';
import { setTimeout as delay } from 'node:timers/promises';

assert(process.platform === 'linux' && process.env.CI === 'true', 'Requires Linux CI');
const root = resolve(import.meta.dirname, '../../..');
const image = `tmt-colab:${basename(root)
  .toLowerCase()
  .replace(/[^a-z0-9_.-]/g, '-')}`;
const docker = (...args) =>
  execFileSync('docker', args, { encoding: 'utf8', timeout: 60_000 }).trim();
const imageIds = () => docker('image', 'ls', '-q', image);
assert.equal(imageIds(), '', 'Refusing to replace an existing image');

let volume;
let container;
const mount = () => `type=volume,source=${volume},target=/var/lib/tmt`;
const cli = (...args) => JSON.parse(docker('exec', container, 'tmt', ...args, '--json'));
const colab = (...args) => cli('colab', ...args);
const state = () => JSON.parse(docker('inspect', '--format', '{{json .State}}', container));

async function start() {
  container = docker(
    'create',
    '--network',
    'none',
    '--mount',
    mount(),
    '--health-interval=2s',
    image
  );
  docker('start', container);
  const deadline = performance.now() + 60_000;
  for (;;) {
    const current = state();
    assert(current.Running, `Serve exited with code ${current.ExitCode}`);
    if (current.Health.Status === 'healthy') break;
    assert(performance.now() < deadline, 'Owner socket did not become ready');
    await delay(500);
  }
  const remote = cli('remote', 'status');
  assert.equal(remote.running, true);
  assert.equal(new URL(remote.origin).hostname, '127.0.0.1');
}

function removeContainer() {
  docker('rm', '-f', container);
  assert.equal(docker('ps', '-aq', '--filter', `id=${container}`), '');
  container = undefined;
}

function crash() {
  docker('kill', '--signal=KILL', container);
  const stopped = state();
  assert.equal(stopped.ExitCode, 137);
  assert.equal(stopped.OOMKilled, false);
  removeContainer();
}

// A restart alone can reuse a sealed page view. On the second crash, evict
// only this page's optional copy while the store has no live owner. Use the
// repository's pinned native verification image to keep SQLite out of production.
function evictView(pageId) {
  container = docker(
    'create',
    '--network',
    'none',
    '--user',
    '10001:10001',
    '--mount',
    mount(),
    'node:26.15.1-alpine@sha256:5f34ae846dc28d3666d2929d94301a3cf79ca946c36f467525ee869dfb171e33',
    'node',
    '--input-type=module',
    '-e',
    `
      import assert from 'node:assert/strict';
      import { DatabaseSync } from 'node:sqlite';
      const db = new DatabaseSync('/var/lib/tmt/data/colab/space.db');
      assert(db.prepare('SELECT 1 FROM pages WHERE page = ?').get(process.argv[1]));
      db.prepare('DELETE FROM page_views WHERE page = ?').run(process.argv[1]);
      assert.equal(db.prepare('SELECT 1 FROM page_views WHERE page = ?').get(process.argv[1]), undefined);
      db.close();
    `,
    pageId
  );
  docker('start', '-a', container);
  assert.equal(state().ExitCode, 0);
  removeContainer();
}

try {
  execFileSync('sh', ['extensions/tmt-colab/scripts/build-container.sh', image], {
    cwd: root,
    stdio: 'inherit',
    timeout: 600_000,
  });
  volume = docker('volume', 'create');
  assert.match(volume, /^[a-f0-9]{64}$/);
  await start();
  const { pageId, spaceId } = colab('page', 'create', '--title', 'Recovery');
  assert(pageId && spaceId);
  const read = () => {
    const page = colab('page', 'read', pageId);
    assert.equal(page.spaceId, spaceId);
    assert.equal(page.pageId, pageId);
    assert.equal(page.meta.title, 'Recovery');
    assert.match(page.revision, /^v1:/);
    return { revision: page.revision, blocks: page.blocks };
  };
  function append(text) {
    const edit = colab('block', 'insert', pageId, '--type', 'paragraph', '--text', text);
    assert.equal(edit.changed, true);
    const page = read();
    assert.equal(page.revision, edit.revision);
    assert.equal(page.blocks[edit.blockIds[0]].text.s, text);
    return page;
  }

  const first = append('Before crash');
  crash();
  await start();
  assert.deepEqual(read(), first);
  const second = append('After restart');
  assert.notEqual(second.revision, first.revision);
  for (const id of Object.keys(first.blocks)) {
    assert.equal(second.blocks[id].text?.s, first.blocks[id].text?.s);
  }
  crash();
  evictView(pageId);
  await start();
  assert.deepEqual(read(), second);
  append('After replay');
  docker('stop', '--timeout', '20', container);
  assert.equal(state().ExitCode, 0);
} finally {
  if (container) removeContainer();
  if (volume) {
    docker('volume', 'rm', volume);
    assert.equal(docker('volume', 'ls', '-q', '--filter', `name=${volume}`), '');
  }
  if (imageIds()) docker('image', 'rm', image);
  assert.equal(imageIds(), '');
}
console.log('Colab recovered and accepted edits after replacement and cold replay.');
