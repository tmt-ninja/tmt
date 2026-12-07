import assert from 'node:assert/strict';
import { afterEach, test, vi } from 'vite-plus/test';
import { registeredDoors } from '../src/registered-doors.js';

const studio = {
  name: 'studio',
  kind: 'local',
  url: 'http://127.0.0.1:9001/r/aaaaaaaaaaaaaaaa/',
  project: null,
} as const;
const desk = { ...studio, name: 'desk', url: 'https://desk.example/r/bbbbbbbbbbbbbbbb/' };

/**
 * An IndexedDB stand-in for one browser: it holds the 'tmt-remote' database only when `saved` is
 * given, records every open version, transaction mode, abort and created database, and creates a
 * database only when its upgrade is not aborted, as a browser does.
 */
function browser(saved?: unknown, blocked = false) {
  const log = {
    versions: [] as unknown[],
    modes: [] as string[],
    aborted: 0,
    created: [] as string[],
  };
  const database = (stores: string[]) => ({
    objectStoreNames: { contains: (name: string) => stores.includes(name) },
    close() {},
    transaction(store: string, mode: string) {
      log.modes.push(mode);
      return {
        objectStore: () => ({
          get: (key: string) => {
            const pending: { result?: unknown; onsuccess?: () => void } = {
              result: key === 'remotes-v1' ? saved : undefined,
            };
            queueMicrotask(() => pending.onsuccess?.());
            return pending;
          },
        }),
      };
    },
  });
  vi.stubGlobal('indexedDB', {
    open(name: string, ...version: unknown[]) {
      log.versions.push(version.length ? version[0] : 'none');
      const opening: Record<string, any> = { error: null };
      queueMicrotask(() => {
        if (blocked) return opening.onblocked?.();
        if (saved !== undefined) {
          opening.result = database(['device']);
          return opening.onsuccess?.();
        }
        let aborted = false;
        opening.transaction = { abort: () => ((aborted = true), log.aborted++) };
        opening.result = database([]);
        opening.onupgradeneeded?.();
        if (aborted) {
          opening.error = new DOMException('The upgrade was aborted.', 'AbortError');
          return opening.onerror?.();
        }
        log.created.push(name);
        opening.onsuccess?.();
      });
      return opening;
    },
  });
  return log;
}
afterEach(() => vi.unstubAllGlobals());

test('a browser with no registry reads none and is left with no store (#7354)', async () => {
  const log = browser();
  assert.deepEqual(await registeredDoors(), []);
  assert.deepEqual(log.created, [], 'reading never creates the store');
  assert.equal(log.aborted, 1);
  assert.deepEqual(log.versions, ['none'], 'an existing store is never opened for an upgrade');
});

test('a saved catalog reads as each remote alias and door origin, through one readonly read', async () => {
  const log = browser(JSON.stringify({ version: 1, entries: [studio, desk] }));
  assert.deepEqual(await registeredDoors(), [
    { alias: 'studio', origin: 'http://127.0.0.1:9001' },
    { alias: 'desk', origin: 'https://desk.example' },
  ]);
  assert.deepEqual(log.modes, ['readonly'], 'no write transaction is ever opened');
  assert.deepEqual(log.created, []);
});

test('an invalid, oversized or blocked registry reads as none and never throws', async () => {
  for (const saved of [
    'not json',
    JSON.stringify({ version: 2, entries: [] }),
    JSON.stringify({ version: 1, entries: [{ ...studio, url: 'javascript:alert(1)' }] }),
    JSON.stringify({ version: 1, entries: [{ ...studio, handle: 'private' }] }),
    JSON.stringify({ version: 1, entries: [studio, { ...studio }] }),
    'x'.repeat(9000),
    { version: 1, entries: [] },
  ]) {
    const log = browser(saved);
    assert.deepEqual(await registeredDoors(), [], String(saved).slice(0, 40));
    assert.ok(log.modes.every((mode) => mode === 'readonly'));
  }
  browser(undefined, true);
  assert.deepEqual(await registeredDoors(), []);
  vi.stubGlobal('indexedDB', undefined);
  assert.deepEqual(await registeredDoors(), []);
});
