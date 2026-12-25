import { chmod, copyFile, rm, writeFile } from 'node:fs/promises';
import { existsSync, mkdtempSync } from 'node:fs';
import { createInterface } from 'node:readline';
import { fileURLToPath } from 'node:url';
import type { Page } from '@playwright/test';
import { alive, OwnedProcess } from '../acceptance/harness/process.js';

/**
 * A private door for the one-TMT-app conditions: the real `tmt-remote serve` and the real
 * `tmt-colab serve` in a throwaway HOME, with Remote's public-core fixture as the only core. It
 * never reads the owner's TMT data, serve, session or config, and starts no tmux. The processes
 * are the ones this object spawned and `stop` ends exactly those.
 */
const binary = (variable: string, name: string) =>
  process.env[variable] ?? fileURLToPath(new URL(`../../../../../go/bin/${name}`, import.meta.url));
export const remoteBinary = binary('TMT_REMOTE_BINARY', 'tmt-remote');
export const colabBinary = binary('TMT_COLAB_BINARY', 'tmt-colab');
const coreFixture = fileURLToPath(
  new URL('../../../../tmt-remote/typescript/remote-client/e2e/core-fixture.mjs', import.meta.url),
);

export const binariesBuilt = () => existsSync(remoteBinary) && existsSync(colabBinary);

export interface IsolatedDoor {
  /** `http://127.0.0.1:<port>` */
  origin: string;
  /** The machine's route prefix, `<origin>/r/<prefix>`. */
  address: string;
  /** Colab's mount, `<address>/x/colab/`. */
  mount: string;
  env: NodeJS.ProcessEnv;
  /** Creates a page in the door's private space through the real CLI; returns its id. */
  createPage(title: string, html: string): Promise<string>;
  /** The path the app shows for a page `createPage` made: its work number's (#8075). */
  pagePath(id: string): string;
  /** Replaces `find` with `replace` in a page through the real CLI, as an agent writes. */
  patchPage(id: string, find: string, replace: string): Promise<void>;
  /** Pairs the page's browser context with the door, as a person does with `tmt remote pair`. */
  pair(page: Page, name?: string): Promise<void>;
  /** Stops and starts the Remote serve again at the same origin: its sessions end, pairings stay. */
  restartRemote(): Promise<void>;
}

// Give afterAll ownership before waiting for either descriptor. A timed-out
// beforeAll can otherwise leave a running Remote with no door to stop.
export function startIsolatedDoor() {
  const root = mkdtempSync('/tmp/tmt-spa-door-');
  const children = new Set<OwnedProcess>();
  let stopping: Promise<void> | undefined;
  // Each serve has its own group. If the worker exits without afterAll,
  // make a last attempt to stop the children that it still owns.
  const onExit = () => {
    for (const child of children) {
      if (child.child.exitCode === null && child.child.signalCode === null) child.signal('SIGKILL');
    }
  };
  process.once('exit', onExit);
  const stop = () => (stopping ??= cleanup());
  async function cleanup() {
    const owned = [...children].reverse();
    // OwnedProcess escalates after five seconds. Bound even a missing close event.
    let timer: ReturnType<typeof setTimeout> | undefined;
    const deadline = new Promise<never>((_, reject) => {
      timer = setTimeout(() => reject(new Error(`Unconfirmed door cleanup in ${root}`)), 10_000);
    });
    const results = await Promise.race([
      Promise.allSettled(owned.map((child) => child.stop())),
      deadline,
    ]).finally(() => clearTimeout(timer));
    const errors = results.flatMap((result) =>
      result.status === 'rejected' ? [result.reason] : [],
    );
    const survivors = owned.filter((child) => alive(-child.pid));
    if (survivors.length)
      errors.push(
        new Error(`Unconfirmed cleanup in ${root}: ${survivors.map((child) => child.label)}`),
      );
    else {
      process.off('exit', onExit);
      await rm(root, { recursive: true, force: true });
    }
    if (errors.length) throw new AggregateError(errors, 'Isolated door shutdown failed');
  }
  async function open(): Promise<IsolatedDoor> {
    const core = `${root}/core.mjs`;
    await copyFile(coreFixture, core);
    await chmod(core, 0o700);
    // An explicit environment: no TMUX, no inherited TMT state, only this HOME.
    const env: NodeJS.ProcessEnv = {
      PATH: process.env.PATH,
      HOME: root,
      TMT_AGENT: '1',
      BROWSER: 'true',
      TMT_EXECUTABLE: core,
      TMT_FIXTURE_ROOT: root,
    };
    const start = (label: string, binary: string, args: string[]) => {
      if (stopping) throw new Error('Isolated door is stopping');
      const child = new OwnedProcess(label, binary, args, {
        env,
        cwd: root,
        stderrPath: `${root}/${label}.stderr`,
      });
      if (child.pid <= 1) throw new Error(`Could not start ${label}`);
      children.add(child);
      void child.exited.then(() => {
        if (!alive(-child.pid)) children.delete(child);
      });
      return child;
    };
    const checkExit = async (child: OwnedProcess, operation: string) => {
      const { code, signal } = await child.exited;
      if (code !== 0) throw new Error(`${operation} failed (${signal ?? `exit ${code}`})`);
    };
    const serveRemote = async () => {
      const child = start('remote', remoteBinary, ['serve', '--json']);
      const { address } = await child.event((line) => typeof line.address === 'string', 30_000);
      if (typeof address !== 'string') throw new Error('Missing Remote address');
      return { child, address };
    };
    let { child: remote, address } = await serveRemote();
    const colab = start('colab', colabBinary, ['serve', '--json']);
    await colab.event((line) => line.state === 'mounted', 30_000);
    const numbers = new Map<string, string>();
    return {
      origin: new URL(address).origin,
      address,
      mount: `${address}/x/colab/`,
      env,
      async createPage(title, html) {
        const file = `${root}/${title.replaceAll(/\W+/g, '-')}.html`;
        await writeFile(file, html);
        const created = start('create', colabBinary, [
          'page',
          'create',
          '--html',
          '--reason',
          'Exercise the HTML source path',
          '--title',
          title,
          '--layout',
          'column',
          '--file',
          file,
          '--json',
        ]);
        await checkExit(created, 'page create');
        const result = JSON.parse(created.lines.join('\n')) as {
          id?: string;
          pageId?: string;
          workNumber?: string;
        };
        const id = (result.id ?? result.pageId)!;
        if (result.workNumber) numbers.set(id, result.workNumber);
        return id;
      },
      pagePath(id) {
        const number = numbers.get(id);
        if (!number) throw new Error(`Page ${id} was created without a work number`);
        return `/colab/p/${number}`;
      },
      async patchPage(id, find, replace) {
        const patched = start('patch', colabBinary, [
          'page',
          'patch',
          id,
          '--find',
          find,
          '--replace',
          replace,
          '--json',
        ]);
        await checkExit(patched, 'page patch');
      },
      async pair(page, name = 'Isolated browser') {
        const pairing = start('pair', remoteBinary, ['pair', '--json']);
        const lines = createInterface({ input: pairing.child.stdout })[Symbol.asyncIterator]();
        const next = async () => JSON.parse((await lines.next()).value as string);
        const offer = await next();
        await page.goto(offer.link as string);
        // Pair is enabled once the page keeps what is typed (#9146).
        await page.locator('form#pair button:enabled').waitFor({ timeout: 10000 });
        await page.locator('#name').fill(name);
        await page.click('button[type="submit"]');
        await page.locator('#words').waitFor();
        await next(); // the candidate whose words the page shows
        pairing.child.stdin.write('confirm\n');
        await next(); // paired
        await page.locator('#mark').filter({ hasText: '✓' }).waitFor();
        await checkExit(pairing, 'pairing');
      },
      async restartRemote() {
        await remote.stop();
        const next = await serveRemote();
        if (next.address !== address)
          throw new Error(`Remote came back at ${next.address}, not ${address}.`);
        remote = next.child;
      },
    };
  }
  const ready = open().catch(async (error: unknown) => {
    try {
      await stop();
    } catch (cleanupError) {
      throw new AggregateError([error, cleanupError], 'Isolated door startup and cleanup failed');
    }
    throw error;
  });
  return { ready, stop };
}
