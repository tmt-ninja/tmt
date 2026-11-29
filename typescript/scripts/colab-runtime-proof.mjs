import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import http from 'node:http';
import path from 'node:path';
import { spawn } from 'node:child_process';
import { runPackedCommand } from './packed-command.mjs';
import { writeExecutable } from '../test/support/executable-fixture.mjs';

// The app's total bytes, the native inventory's APP_BYTES (app_inventory.rs).
const APP_BYTES = 24 * 1024 * 1024;
// A packaging sanity cap on the app's file count, the native inventory's APP_FILES (app_inventory.rs).
const APP_FILES = 160;
const context = JSON.stringify({ owner: true, deviceId: 'packaging-proof', name: 'Packaging' });
const shellQuote = (value) => `'${value.replaceAll("'", "'\\''")}'`;
const ENTRIES = new URL(
  '../../extensions/tmt-colab/rust/tmt-colab/app-entries.txt',
  import.meta.url
);

/**
 * The app's top-level files from the one declaration the native inventory also compiles in
 * (`app-entries.txt`): `html` entries are required, `text` entries optional. Read lazily so
 * only a Colab proof needs the file.
 */
export function appEntries(text = fs.readFileSync(ENTRIES, 'utf8')) {
  const entries = { html: [], text: [] };
  for (const line of text.split('\n')) {
    if (line === '' || line.startsWith('#')) continue;
    const [kind, name, ...extra] = line.split(' ');
    assert(
      Object.hasOwn(entries, kind) && /^[a-zA-Z0-9][a-zA-Z0-9._-]*$/.test(name) && !extra.length,
      'Invalid app entry declaration'
    );
    entries[kind].push(name);
  }
  assert(entries.html.length > 0, 'The app declares no entries');
  return entries;
}

/** The exact files a built app directory must hold, read against the declaration. */
export function expectedFiles(directory) {
  const declared = appEntries();
  assert(fs.lstatSync(directory).isDirectory(), 'Expected app must be a real directory');
  const files = new Map();
  let total = 0;
  const add = (relative) => {
    const file = path.join(directory, relative);
    const stat = fs.lstatSync(file);
    total += stat.size;
    assert(stat.isFile() && stat.size > 0 && total <= APP_BYTES, 'Invalid expected app bytes');
    files.set(`/${relative}`, fs.readFileSync(file));
    assert(files.size <= APP_FILES, 'Too many expected app files');
  };
  for (const name of fs.readdirSync(directory).sort()) {
    if (name === 'assets') {
      assert(
        fs.lstatSync(path.join(directory, name)).isDirectory(),
        'Expected assets must be real'
      );
      for (const asset of fs.readdirSync(path.join(directory, name)).sort()) {
        assert(/^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$/.test(asset), 'Unsafe expected asset name');
        add(`assets/${asset}`);
      }
    } else {
      assert([...declared.html, ...declared.text].includes(name), `Unexpected app entry: ${name}`);
      add(name);
    }
  }
  // The inventory treats `text` entries as optional; an archive under proof must carry them.
  assert(
    [...declared.html, ...declared.text].every((name) => files.has(`/${name}`)),
    'Expected app is incomplete'
  );
  return files;
}

function assetVersion(files) {
  const digest = createHash('sha256');
  const length = Buffer.alloc(8);
  // Match App::set_asset_version: ASCII routes in byte order, with u64-BE lengths.
  for (const route of [...files.keys()].filter((name) => name.startsWith('/assets/')).sort()) {
    const bytes = files.get(route);
    length.writeBigUInt64BE(BigInt(Buffer.byteLength(route)));
    digest.update(length).update(route);
    length.writeBigUInt64BE(BigInt(bytes.length));
    digest.update(length).update(bytes);
  }
  return digest.digest('hex');
}

/** Every current release carries a plain hosted tree matching its portable declaration. */
export function verifyColabHosting({ executable, cwd, env, notices }, run = runPackedCommand) {
  const bundle = JSON.parse(
    run(executable, ['hosting-bundle', '--json'], {
      cwd,
      env,
      maxBuffer: 256 * 1024,
    })
  );
  const declaration = JSON.parse(run(executable, ['deploy-declaration', '--json'], { cwd, env }));
  assert(
    declaration.version === 1 && typeof declaration.declaration === 'string',
    'Colab release lacks a declaration reply'
  );
  const sha256 = (bytes) => createHash('sha256').update(bytes).digest('hex');
  assert.equal(
    declaration.declarationDigest,
    sha256(declaration.declaration),
    'Colab declaration text digest differs'
  );
  const manifest = JSON.parse(declaration.declaration).hosting;
  assert(bundle.version === 1 && manifest?.version === 1, 'Colab release lacks hosted inventory');
  assert(Array.isArray(bundle.files) && bundle.files.length > 0, 'Colab hosted bundle is empty');
  assert(Array.isArray(manifest.files), 'Colab declaration lacks hosted files');
  assert.equal(bundle.files.length, manifest.files.length, 'Colab hosted inventory count mismatch');
  assert.deepEqual(
    Object.keys(manifest).sort(),
    ['files', 'version'],
    'Unexpected hosted manifest fields'
  );
  const files = manifest.files.map((file) => {
    assert.deepEqual(
      Object.keys(file).sort(),
      [
        'contentType',
        'csp',
        'length',
        'path',
        'sha256',
        ...(file.immutable === true ? ['immutable'] : []),
      ].sort(),
      'Unexpected hosted file fields'
    );
    return {
      path: file.path,
      sha256: file.sha256,
      length: file.length,
      contentType: file.contentType,
      csp: file.csp,
      ...(file.immutable === true ? { immutable: true } : {}),
    };
  });
  assert.equal(
    bundle.manifestDigest,
    sha256(JSON.stringify({ version: 1, files })),
    'Colab declaration and hosted manifest differ'
  );
  const root = fs.realpathSync(path.join(path.dirname(fs.realpathSync(executable)), 'dist-hosted'));
  for (const [index, file] of bundle.files.entries()) {
    const declared = files[index];
    assert(
      typeof declared.path === 'string' &&
        declared.path.startsWith('/') &&
        declared.path
          .slice(1)
          .split('/')
          .every((part) => /^[A-Za-z0-9_-][A-Za-z0-9._-]*$/.test(part)),
      'Unsafe declared hosted route'
    );
    const expected = path.join(root, declared.path.slice(1));
    assert.equal(
      file.path,
      expected,
      'Colab hosted absolute path differs from executable-derived root'
    );
    assert.equal(fs.realpathSync(file.path), file.path, 'Colab hosted path is not canonical');
    assert.deepEqual(
      { ...file, path: declared.path },
      declared,
      'Hosted reply metadata differs from declaration'
    );
    const fd = fs.openSync(
      file.path,
      fs.constants.O_RDONLY | fs.constants.O_NOFOLLOW | fs.constants.O_NONBLOCK
    );
    let bytes;
    try {
      const stat = fs.fstatSync(fd);
      assert(
        stat.isFile() && stat.size === declared.length,
        'Colab hosted file type/length mismatch'
      );
      bytes = fs.readFileSync(fd);
    } finally {
      fs.closeSync(fd);
    }
    assert.equal(bytes.length, declared.length, 'Colab hosted file length mismatch');
    assert.equal(sha256(bytes), declared.sha256, 'Colab hosted file digest mismatch');
    if (
      declared.path.endsWith('THIRD-PARTY-NOTICES.txt') ||
      declared.path === '/sdk/THIRD-PARTY-NOTICES-remote.txt'
    ) {
      const text = bytes.toString('utf8').trim();
      assert(
        text.length > 0 && notices.includes(text),
        'Colab archive notices omit hosted attribution'
      );
    }
  }
}

function requestAsset(socket, route, owner = true) {
  return new Promise((resolve, reject) => {
    const request = http.request(
      {
        socketPath: socket,
        path: route,
        headers: owner ? { 'tmt-device-context': context } : {},
      },
      (response) => {
        const chunks = [];
        let size = 0;
        response.on('data', (chunk) => {
          size += chunk.length;
          if (size > APP_BYTES) request.destroy(new Error('Colab asset exceeds its bound'));
          else chunks.push(chunk);
        });
        response.on('error', reject);
        response.on('end', () =>
          resolve({
            status: response.statusCode,
            headers: response.headers,
            bytes: Buffer.concat(chunks),
          })
        );
      }
    );
    // A total deadline also bounds a peer that sends one byte before each idle timeout.
    const timeout = setTimeout(
      () => request.destroy(new Error('Colab asset deadline exceeded')),
      3_000
    );
    request.once('close', () => clearTimeout(timeout));
    request.on('error', (error) =>
      reject(new Error(`Colab asset request failed (${route}): ${error.message}`, { cause: error }))
    );
    request.end();
  });
}

async function verifiedAsset(socket, route, expected) {
  const response = await requestAsset(socket, route);
  assert.equal(response.status, 200, `Colab asset unavailable: ${route}`);
  if (expected) assert(response.bytes.equals(expected), `Colab embedded bytes differ: ${route}`);
  if (route.endsWith('.js'))
    assert.match(response.headers['content-type'] ?? '', /^text\/javascript/);
  if (route.endsWith('.css')) assert.match(response.headers['content-type'] ?? '', /^text\/css/);
  return response.bytes;
}

function waitReady(child) {
  return new Promise((resolve, reject) => {
    let stdout = '';
    let stderr = '';
    let done = false;
    const finish = (error, value) => {
      if (done) return;
      done = true;
      clearTimeout(timeout);
      if (error) reject(error);
      else resolve(value);
    };
    const timeout = setTimeout(() => finish(new Error('Colab readiness timed out')), 5_000);
    child.stdout.on('data', (chunk) => {
      if (done) return;
      stdout += chunk;
      if (stdout.length > 4096) return finish(new Error('Colab readiness exceeds its bound'));
      if (stdout.includes('\n')) {
        try {
          finish(null, JSON.parse(stdout));
        } catch (error) {
          finish(error);
        }
      }
    });
    child.stderr.on('data', (chunk) => {
      if (done) return;
      stderr += chunk;
      if (stderr.length > 4096) finish(new Error('Colab diagnostics exceed their bound'));
    });
    child.once('error', (error) => finish(error));
    // 'close' follows the stdio streams' end, so a fast startup failure's stderr is complete.
    child.once('close', (code, signal) =>
      finish(new Error(`Colab exited before readiness: ${code}/${signal}: ${stderr}`))
    );
  });
}

function exited(child) {
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error('Colab shutdown timed out')), 5_000);
    const finish = (code, signal) => {
      clearTimeout(timer);
      resolve({ code, signal });
    };
    if (child.exitCode !== null || child.signalCode !== null)
      finish(child.exitCode, child.signalCode);
    else child.once('exit', finish);
  });
}

async function cleanupChild(child) {
  if (!child?.pid) return;
  const stopped = exited(child);
  let signalError;
  try {
    // Do not signal a group after observing its absence, including graceful exit.
    process.kill(-child.pid, 0);
    process.kill(-child.pid, 'SIGKILL');
  } catch (error) {
    if (error.code !== 'ESRCH') signalError = error;
  }
  await stopped;
  const deadline = performance.now() + 3_000;
  for (;;) {
    try {
      process.kill(-child.pid, 0);
    } catch (error) {
      if (error.code === 'ESRCH') {
        // Darwin can deny a signal to an exiting group. Direct exit alone is
        // insufficient: only this subsequent absence observation excuses EPERM.
        if (signalError && signalError.code !== 'EPERM') throw signalError;
        return;
      }
      if (error.code !== 'EPERM') throw error;
      signalError ??= error;
    }
    if (performance.now() >= deadline)
      throw new Error('Colab process group absence was not confirmed', { cause: signalError });
    await new Promise((resolve) => setTimeout(resolve, 20));
  }
}

/** One installed-app proof shared by archive verification and public-install smoke. */
export async function verifyColabApp({
  executable,
  args = [],
  version,
  expectedApp,
  notices,
  tmtExecutable,
}) {
  assert.equal(typeof notices, 'string', 'Colab proof requires combined archive notices');
  assert(notices.length > 0, 'Colab combined notices are empty');
  const expected = expectedApp ? expectedFiles(expectedApp) : null;
  const digest = expected && assetVersion(expected);
  if (expected) {
    const raw = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(
      expected.get('/index.html')
    );
    expected.set('/index.html', Buffer.from(raw.replaceAll('"./assets/', `"./assets/${digest}/`)));
  }
  // Short paths stay below the Unix socket bound on macOS, even with a long TMPDIR.
  const root = fs.mkdtempSync(path.join(fs.realpathSync('/tmp'), 'tmt-colab-proof-'));
  let child;
  try {
    const runtime = path.join(root, 'runtime');
    const home = path.join(root, 'home');
    const state = path.join(root, 'state');
    const cwd = path.join(root, 'outside-checkout');
    const emptyPath = path.join(root, 'empty-path');
    for (const directory of [runtime, home, state, cwd, emptyPath])
      fs.mkdirSync(directory, { mode: 0o700 });
    const binary = path.join(runtime, 'tmt-colab');
    writeExecutable(binary, fs.readFileSync(executable), 0o700);
    if (!tmtExecutable) {
      // Archive proof injects only storage-root discovery; public smoke uses its real installed CLI.
      tmtExecutable = path.join(root, 'core-storage-fixture');
      writeExecutable(
        tmtExecutable,
        `#!/bin/sh\n[ "$1" = api ] || exit 2\nprintf '%s' ${shellQuote(JSON.stringify({ dataRoot: state }))}\n`,
        0o700
      );
    }
    const env = {
      HOME: home,
      TMT_HOME: state,
      TMPDIR: root,
      PATH: emptyPath,
      LANG: 'C',
      TMT_EXECUTABLE: tmtExecutable,
    };
    assert.equal(
      runPackedCommand(binary, [...args, '--version'], { cwd, env }),
      `colab ${version}\n`,
      'Colab version mismatch'
    );
    const socket = path.join(state, 'colab', 'door.sock');
    child = spawn(binary, [...args, 'serve', '--json'], {
      cwd,
      env,
      detached: true,
      stdio: ['ignore', 'pipe', 'pipe'],
    });
    const ready = await waitReady(child);
    assert.equal(ready.socket, socket, 'Colab reported a socket outside isolated state');
    assert.equal(ready.state, 'mounted', 'Colab did not mount');
    const index = await requestAsset(socket, '/');
    assert.equal(index.status, 200, 'Colab index did not serve');
    assert.match(index.headers['content-type'] ?? '', /^text\/html/);
    const html = index.bytes.toString('utf8');
    const assets = new Map(
      [
        ...html.matchAll(
          /(?:src|href)=["']\.\/assets\/([a-f0-9]{64}\/)?([a-zA-Z0-9][a-zA-Z0-9._-]{0,127})["']/g
        ),
      ].map(([, versioned, name]) => [`/assets/${versioned ?? ''}${name}`, `/assets/${name}`])
    );
    const assetRoutes = [...assets.keys()];
    assert(
      assetRoutes.some((route) => route.endsWith('.js')) &&
        assetRoutes.some((route) => route.endsWith('.css')),
      'Colab served a placeholder or incomplete app'
    );
    if (expected)
      assert(
        index.bytes.equals(expected.get('/index.html')),
        'Colab embedded index differs from the digest-versioned build'
      );
    const routes = expected ? [...expected.keys()] : [...assetRoutes, '/THIRD-PARTY-NOTICES.txt'];
    assert(routes.length <= APP_FILES, 'Colab app inventory exceeds its bound');
    let total = 0;
    for (const route of routes) {
      let target = route;
      if (expected && route === '/assets/colab-module.js') {
        const redirect = await requestAsset(socket, route);
        assert.equal(redirect.status, 307, 'Colab module did not redirect');
        assert.equal(
          redirect.headers.location,
          `./${digest}/colab-module.js`,
          'Colab module redirected outside the expected asset version'
        );
        target = `/assets/${digest}/colab-module.js`;
      }
      const bytes = await verifiedAsset(socket, target, expected?.get(route));
      total += bytes.length;
      assert(bytes.length > 0 && total <= APP_BYTES, 'Colab app bytes are empty or oversized');
      if (route === '/THIRD-PARTY-NOTICES.txt') {
        const frontend = bytes.toString('utf8');
        assert(
          notices.endsWith(frontend) && notices.length > frontend.length,
          'Colab combined notices omit Rust or frontend attribution'
        );
      }
    }
    if (expected) {
      assert(assets.size <= APP_FILES, 'Colab app references exceed their bound');
      for (const [route, source] of assets) {
        assert(expected.has(source), `Colab index references an unknown asset: ${route}`);
        if (route !== source) await verifiedAsset(socket, route, expected.get(source));
      }
    }
    const first = assetRoutes[0];
    for (const route of new Set([first, assets.get(first)])) {
      assert.equal(
        (await requestAsset(socket, route, false)).status,
        403,
        'Colab assets must remain owner-only'
      );
    }
    assert.equal(
      (await requestAsset(socket, '/assets/missing-packaging-proof.js')).status,
      404,
      'Colab must reject absent assets'
    );
    const stopped = exited(child);
    process.kill(-child.pid, 'SIGTERM');
    const result = await stopped;
    assert.equal(result.code, 0, 'Colab shutdown failed');
    assert.equal(result.signal, null, 'Colab shutdown was not graceful');
    assert(!fs.existsSync(socket), 'Colab did not clean up its socket');
    assert.deepEqual(
      fs.readdirSync(runtime),
      ['tmt-colab'],
      'Colab runtime must not require sibling app files'
    );
    assert.deepEqual(fs.readdirSync(cwd), [], 'Colab must not create checkout files');
  } finally {
    await cleanupChild(child);
    fs.rmSync(root, { recursive: true, force: true });
  }
}
