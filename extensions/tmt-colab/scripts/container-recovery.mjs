// Standalone Linux CI check. Only fresh, disposable Docker volumes are mounted.
import assert from 'node:assert/strict';
import { execFileSync, spawnSync } from 'node:child_process';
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

const volumes = [];
function createVolume() {
  const id = docker('volume', 'create');
  assert.match(id, /^[a-f0-9]{64}$/);
  volumes.push(id);
  return id;
}

let volume;
let container;
const mount = () => `type=volume,source=${volume},target=/var/lib/tmt`;
const cli = (...args) => JSON.parse(docker('exec', container, 'tmt', ...args, '--json'));
const colab = (...args) => cli('colab', ...args);
const state = () => JSON.parse(docker('inspect', '--format', '{{json .State}}', container));

function checkCatalog(ownPage, otherPage) {
  const ids = colab('ls', '--archived').pages.map((page) => page.pageId);
  assert(ids.includes(ownPage), 'Volume lost its own page');
  assert(!ids.includes(otherPage), 'Volume inherited a page from another space');
}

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
  const remote = cli('remote', 'status', '--machine');
  assert.equal(remote.running, true);
  assert.equal(new URL(remote.origin).hostname, '127.0.0.1');
  assert(remote.machineId);
  // A live control socket alone does not prove the door can reach Colab.
  const mounted = docker(
    'exec',
    container,
    'curl',
    '--disable',
    '--noproxy',
    '*',
    '--silent',
    '--fail',
    '--max-time',
    '4',
    '--output',
    '/dev/null',
    '--write-out',
    '%{http_code} %{size_download}',
    `${remote.origin}${remote.path}/x/colab/renderer.html`
  );
  assert.match(mounted, /^200 [1-9]\d*$/);
  return remote.machineId;
}

function crashRemote() {
  // Resolve and signal only the one Remote executable inside this container.
  docker(
    'exec',
    container,
    'sh',
    '-ec',
    `
      set -- $(pidof tmt-remote)
      [ "$#" -eq 1 ]
      [ "$1" -gt 1 ]
      [ "$(readlink "/proc/$1/exe")" = /usr/local/bin/tmt-remote ]
      kill -KILL "$1"
    `
  );
  assert.equal(cli('remote', 'status').running, false);
  probeOwner();
}

// Docker's last health result may predate the failure. Probe the live owner now.
function probeOwner() {
  const [kind, ...probe] = JSON.parse(
    docker('inspect', '--format', '{{json .Config.Healthcheck.Test}}', container)
  );
  assert.equal(kind, 'CMD');
  docker('exec', container, ...probe);
}

function rejectSecondOwner() {
  const owner = state();
  const contender = docker('create', '--network', 'none', '--mount', mount(), image);
  try {
    docker('start', contender);
    // Check the container's exit code independently of the Docker client's.
    assert.equal(docker('wait', contender), '1');
    const logs = spawnSync('docker', ['logs', contender], { encoding: 'utf8', timeout: 60_000 });
    if (logs.error) throw logs.error;
    assert.equal(logs.status, 0);
    assert(!logs.stdout, 'Second owner emitted unexpected stdout');
    assert.equal(JSON.parse(logs.stderr).code, 'COLAB_ALREADY_SERVING');
  } finally {
    removeContainer(contender);
  }
  const current = state();
  assert.equal(current.Running, true);
  assert.equal(current.Pid, owner.Pid);
  assert.equal(current.StartedAt, owner.StartedAt);
  probeOwner();
}

function stop() {
  docker('stop', '--timeout', '20', container);
  assert.equal(state().ExitCode, 0);
  removeContainer();
}

function removeContainer(id = container) {
  docker('rm', '-f', id);
  assert.equal(docker('ps', '-aq', '--filter', `id=${id}`), '');
  if (id === container) container = undefined;
}

function crash() {
  docker('kill', '--signal=KILL', container);
  const stopped = state();
  assert.equal(stopped.ExitCode, 137);
  assert.equal(stopped.OOMKilled, false);
  removeContainer();
}

// Keep offline checks in the pinned verification image, separate from serve.
function runOffline(options, ...command) {
  assert.equal(container, undefined);
  container = docker(
    'create',
    '--network',
    'none',
    ...options,
    'node:26.15.1-alpine@sha256:5f34ae846dc28d3666d2929d94301a3cf79ca946c36f467525ee869dfb171e33',
    ...command
  );
  docker('start', '-a', container);
  assert.equal(state().ExitCode, 0);
  removeContainer();
}

// A restart alone can reuse a sealed page view. On the second crash, evict
// only this page's optional copy while the store has no live owner.
function evictView(pageId) {
  runOffline(
    ['--user', '10001:10001', '--mount', mount()],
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
}

// Copy the entire stopped Docker volume, including Remote, with ownership intact.
function copyStoppedVolume() {
  const copy = createVolume();
  assert.notEqual(copy, volume);
  runOffline(
    [
      '--mount',
      `${mount()},readonly`,
      '--mount',
      `type=volume,source=${copy},target=/copy,volume-nocopy`,
    ],
    'sh',
    '-ec',
    `
      cp -a /var/lib/tmt/. /copy/
      [ "$(stat -c '%u:%g:%a' /copy/data)" = 10001:10001:700 ]
      [ "$(stat -c '%u:%g:%a' /copy/data/colab/owner.key)" = 10001:10001:600 ]
    `
  );
  return copy;
}

try {
  execFileSync('sh', ['extensions/tmt-colab/scripts/build-container.sh', image], {
    cwd: root,
    stdio: 'inherit',
    timeout: 600_000,
  });
  const original = createVolume();
  volume = original;
  const machine = await start();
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
  function append(text, previous) {
    const edit = colab('block', 'insert', pageId, '--type', 'paragraph', '--text', text);
    assert.equal(edit.changed, true);
    const page = read();
    assert.equal(page.revision, edit.revision);
    assert.equal(page.blocks[edit.blockIds[0]].text.s, text);
    if (previous) {
      assert.notEqual(page.revision, previous.revision);
      for (const [id, block] of Object.entries(previous.blocks)) {
        assert.deepEqual(page.blocks[id], block);
      }
    }
    return page;
  }

  const before = append('Before contention');
  rejectSecondOwner();
  assert.deepEqual(read(), before);
  const first = append('Before crash', before);
  crash();
  assert.equal(await start(), machine);
  assert.deepEqual(read(), first);
  const second = append('After restart', first);
  crash();
  evictView(pageId);
  assert.equal(await start(), machine);
  assert.deepEqual(read(), second);
  const replayed = append('After replay', second);

  crashRemote();
  assert.deepEqual(read(), replayed);
  const offline = append('While Remote was down', replayed);
  assert.equal(cli('remote', 'status').running, false);
  stop();
  assert.equal(await start(), machine);
  assert.deepEqual(read(), offline);
  const recovered = append('After Remote recovery', offline);
  stop();

  volume = copyStoppedVolume();
  assert.equal(await start(), machine);
  assert.deepEqual(read(), recovered);
  append('On the restored volume', recovered);
  stop();

  // The same image on an empty volume must start a separate machine and space.
  volume = createVolume();
  assert.notEqual(await start(), machine);
  const fresh = colab('page', 'create', '--title', 'Independent');
  assert(fresh.pageId && fresh.spaceId);
  assert.notEqual(fresh.spaceId, spaceId);
  checkCatalog(fresh.pageId, pageId);
  stop();

  // Neither the edit on the copy nor the page on the fresh volume belongs here.
  volume = original;
  assert.equal(await start(), machine);
  assert.deepEqual(read(), recovered);
  checkCatalog(pageId, fresh.pageId);
  stop();
} finally {
  if (container) removeContainer();
  for (const id of volumes) {
    docker('volume', 'rm', id);
    assert.equal(docker('volume', 'ls', '-q', '--filter', `name=${id}`), '');
  }
  if (imageIds()) docker('image', 'rm', image);
  assert.equal(imageIds(), '');
}
console.log('Colab refused a second owner and retained edits on the original volume.');
console.log('Colab recovered after replacement, cold replay and a Remote-only crash.');
console.log(
  'A stopped volume copy preserved Remote identity and Colab edits and accepted a write.'
);
console.log('A fresh volume had its own machine, space and page. The original stayed intact.');
