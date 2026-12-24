import { chromium, expect, test, type BrowserContext, type Page } from '@playwright/test';
import fs from 'node:fs';
import path from 'node:path';
import type { OwnedProcess } from './process.js';
import type { AcceptanceWorld } from './world.js';
import { attachLiveState, pairedMachine, run } from './ask.js';
import { publicationDiagnostic } from '../../src/own-publication.js';

export interface Door {
  /** `http://127.0.0.1:<port>/r/<prefix>`, the machine's route prefix. */
  address: string;
  origin: string;
  /** Mounted extension pages live under this path. */
  mounts: string;
  remote: OwnedProcess;
  colab: OwnedProcess;
}

/**
 * Real tmt-remote door with real tmt-colab mounted on its owner-only socket. It returns once Colab's
 * object channel is up, as Remote's own status reports it, so a spec never races its setup (#6351).
 */
export async function startDoor(
  world: AcceptanceWorld,
  port = 0,
  network: readonly string[] = [],
  serve: readonly string[] = [],
): Promise<Door> {
  // As a real install and startServe have them: the serve's object-channel handshake asks
  // `tmt remote status` through core, which finds Remote only on the world's PATH. Without the
  // links Remote's first setups are refused and it retries only after its cooldown (#6351).
  world.linkExtensions();
  const remote = world.spawn(`remote-serve-${Date.now()}`, world.binaries.remote, [
    'serve',
    '--json',
    '--port',
    String(port),
    ...network,
  ]);
  const descriptor = await remote.event((value) => typeof value.address === 'string');
  const colab = world.spawn(`colab-serve-${Date.now()}`, world.binaries.colab, [
    'serve',
    '--json',
    '--no-open',
    ...serve,
  ]);
  const ready = await colab.event((value) => value.state === 'mounted');
  if (ready.socket !== path.join(world.dataRoot, 'colab', 'door.sock'))
    throw new Error('Colab mounted outside the isolated data root');
  await world.recordColabServe();
  // Remote dials the channel itself at start; wait for its ready state, never for a time.
  await expect
    .poll(
      () =>
        (
          JSON.parse(run(world, world.binaries.remote, ['status', '--objects', '--json'])) as {
            objectChannels: { extension: string; state: string }[];
          }
        ).objectChannels.find((channel) => channel.extension === 'colab'),
      { message: 'Colab object channel ready', timeout: 30_000, intervals: [50, 100, 250, 500] },
    )
    .toEqual({ extension: 'colab', state: 'ready' });
  const address = descriptor.address as string;
  return {
    address,
    origin: new URL(address).origin,
    mounts: `${address}/x/`,
    remote,
    colab,
  };
}

/** The door the one-command `tmt-colab serve` reached; Colab owns it only when it started it. */
export interface ServedDoor extends Pick<Door, 'address' | 'origin' | 'mounts' | 'colab'> {
  state: 'attached' | 'started';
  /** The full page link `serve` printed. */
  url: string;
  /** The whole status line `serve --json` printed. */
  status: Record<string, unknown>;
}

/**
 * Start only `tmt-colab serve`: it attaches to a running door or starts `tmt remote serve`
 * itself, through the real core's public CLI.
 */
export async function startServe(world: AcceptanceWorld): Promise<ServedDoor> {
  world.linkExtensions();
  const colab = world.spawn(`colab-serve-${Date.now()}`, world.binaries.colab, [
    'serve',
    '--json',
    '--no-open',
  ]);
  const ready = await colab.event((value) => value.state === 'mounted');
  if (ready.door !== 'attached' && ready.door !== 'started')
    throw new Error(`Colab found no door: ${String(ready.warning)}`);
  const url = ready.url as string;
  const descriptor = JSON.parse(run(world, world.binaries.remote, ['status', '--json'])) as {
    running: boolean;
    origin: string;
    path: string;
  };
  if (!descriptor.running) throw new Error('Colab reported a stopped door');
  const address = `${descriptor.origin}${descriptor.path}`;
  if (new URL(url).origin !== descriptor.origin) throw new Error(`Unexpected page link ${url}`);
  return {
    state: ready.door,
    status: ready,
    url,
    address,
    origin: new URL(address).origin,
    mounts: `${address}/x/`,
    colab,
  };
}

/** Start `tmt-remote serve` alone, so a later `tmt-colab serve` has a door to attach to. */
export async function startRemoteOnly(world: AcceptanceWorld) {
  const remote = world.spawn(`remote-serve-${Date.now()}`, world.binaries.remote, [
    'serve',
    '--json',
  ]);
  const descriptor = await remote.event((value) => typeof value.address === 'string');
  return { remote, address: descriptor.address as string };
}

/** Whether something still accepts connections on a door's origin. */
export async function doorAnswers(origin: string): Promise<boolean> {
  try {
    await fetch(origin, { signal: AbortSignal.timeout(2_000) });
    return true;
  } catch {
    return false;
  }
}

export interface PairedBrowser {
  clientId: string;
  name: string;
  context: BrowserContext;
  page: Page;
  profile: string;
}

/** Close each page, then the browser, naming the stage so a bounded overrun reports where it stopped. */
async function closeContext(context: BrowserContext, stage: (name: string) => void) {
  for (const page of context.pages()) {
    stage('closing page');
    await page.close({ runBeforeUnload: false });
  }
  stage('closing the browser context');
  await context.close();
}

/** A header wait can outlive the test. Sample before teardown, including on timeout (#8171).
 * Keep the tabs in opening order even when the second tab responds first. */
export function observeTabStates(world: AcceptanceWorld, ...tabs: Page[]) {
  world.onFailure(async () => {
    const states = await Promise.all(
      tabs.map(async (tab) => (await attachLiveState(tab)) ?? 'unavailable'),
    );
    console.log(`colab-tab-states ${JSON.stringify(states)}`);
  });
}

/** Only the parent's typed failure attribute is evidence; authored iframe text is never read. */
async function attachOwnPublications(context: BrowserContext): Promise<void> {
  const values = await Promise.all(
    context.pages().map(async (page) => {
      try {
        return await page
          .locator('[data-own-publication]')
          .evaluateAll((nodes) =>
            nodes.slice(0, 8).map((node) => node.getAttribute('data-own-publication')),
          );
      } catch {
        return [];
      }
    }),
  );
  for (const raw of values.flat().slice(0, 8)) {
    if (!raw || raw.length > 512) continue;
    try {
      const diagnostic = publicationDiagnostic(JSON.parse(raw));
      if (diagnostic)
        await test.info().attach('colab-own-publication', {
          body: JSON.stringify(diagnostic),
          contentType: 'application/json',
        });
    } catch {
      // A missing or malformed diagnostic never changes the original test failure.
    }
  }
}

// Temporary #7830 diagnostic. Only the viewer has this single automatic message
// thumbnail. Keep correlation local to one navigation and never attach a frame.
// #8077: a refused mint also names its closed refusal code.
const REFUSAL_CODES = [
  'unavailable',
  'no-object-channel',
  'denied',
  'conflict',
  'invalid',
  'capacity',
  'unknown',
];
function observePreview(world: AcceptanceWorld, page: Page) {
  const start = (load: 'first' | 'reload') => ({
    load,
    mint: 'none',
    code: 'none',
    http: 'none' as number | string,
    object: '',
  });
  let current = start('first');
  let navigated = false;
  page.on('request', (request) => {
    if (request.isNavigationRequest() && request.frame() === page.mainFrame()) {
      if (navigated) current = start('reload');
      navigated = true;
      return;
    }
    const attempt = current;
    if (!attempt.object || !request.url().endsWith('/objects/read/' + attempt.object)) return;
    attempt.http = 'pending';
    void request.response().then(
      (response) => {
        attempt.http = response?.status() ?? 'failed';
      },
      () => {
        attempt.http = 'failed';
      },
    );
  });
  page.on('websocket', (socket) => {
    const load = current.load;
    let id: string | undefined;
    let attempt = current;
    socket.on('framesent', ({ payload }) => {
      if (load !== current.load || typeof payload !== 'string' || !payload.includes('"httpread"'))
        return;
      try {
        const frame = JSON.parse(payload);
        if (
          frame.type !== 'object' ||
          frame.request?.method !== 'httpread' ||
          frame.request.selector?.kind !== 'message' ||
          typeof frame.requestId !== 'string'
        )
          return;
        id = frame.requestId;
        current = attempt = start(load);
        attempt.mint = 'pending';
      } catch {
        /* Unrecognized frames carry no evidence. */
      }
    });
    socket.on('framereceived', ({ payload }) => {
      if (!id || typeof payload !== 'string' || !payload.includes('"object-result"')) return;
      try {
        const frame = JSON.parse(payload);
        if (frame.type !== 'object-result' || frame.requestId !== id) return;
        id = undefined;
        const ok = frame.result?.ok;
        if (ok?.result === 'minted-read' && typeof ok.id === 'string') {
          attempt.object = ok.id;
          attempt.mint = 'minted';
        } else {
          const refused = frame.result?.error?.code;
          attempt.mint =
            ok?.result === 'http-unavailable'
              ? 'unavailable'
              : frame.result?.error
                ? 'refused'
                : 'other';
          if (frame.result?.error)
            attempt.code = REFUSAL_CODES.includes(refused) ? refused : 'other';
        }
      } catch {
        /* Never include unparsed input. */
      }
    });
  });
  world.onFailure(async () => {
    const { load, mint, code, http } = current;
    const visible = await page
      .getByTestId('chat-panel')
      .locator('.message-image .attachment-thumbnail')
      .evaluateAll(([tile]) => {
        if (!tile) return 'absent';
        if (document.hidden || getComputedStyle(tile).visibility !== 'visible') return 'hidden';
        return new Promise<string>((resolve) => {
          const observer = new IntersectionObserver(([entry]) => {
            observer.disconnect();
            const rect = entry.intersectionRect;
            resolve(rect.width > 0 && rect.height > 0 ? 'visible' : 'hidden');
          });
          observer.observe(tile);
        });
      })
      .catch(() => 'unknown');
    const visibility = ['visible', 'hidden', 'absent'].includes(visible) ? visible : 'unknown';
    await test.info().attach('colab-viewer-preview', {
      body: JSON.stringify({ load, visibility, mint, code, http }),
      contentType: 'application/json',
    });
  });
}

/**
 * Pair a fresh Chromium profile as a device through the real door: the owner
 * side runs `pair --json` for page access (`--talk` explicitly enables sending),
 * the browser opens the link, both sides show the same four words and the owner
 * confirms. Bare pairing is checked read-only against the resulting device grant.
 * Each device starts in a fresh profile unless the case explicitly pairs the same browser again.
 */
export async function pairBrowser(
  world: AcceptanceWorld,
  name: string,
  options: { talk?: boolean; reuse?: PairedBrowser } = {},
): Promise<PairedBrowser> {
  const profile = options.reuse?.profile ?? path.join(world.root, `profile-${name}`);
  if (!options.reuse) fs.mkdirSync(profile, { mode: 0o700 });
  const pair = world.spawn(`pair-${name}`, world.binaries.remote, [
    'pair',
    '--json',
    '--no-open',
    ...(options.talk ? ['--talk'] : []),
  ]);
  const offer = await pair.event((value) => typeof value.link === 'string');
  const context =
    options.reuse?.context ?? (await chromium.launchPersistentContext(profile, { headless: true }));
  if (!options.reuse) {
    world.onFailure(() => attachOwnPublications(context));
    world.onDispose((stage) => closeContext(context, stage));
  }
  const page = await context.newPage();
  await page.goto(offer.link as string);
  // The page hides its form for a moment while it looks for an earlier pairing, and text typed then is
  // lost (#9146). It enables Pair last.
  const submit = page.locator('form#pair').getByRole('button', { name: 'Pair', exact: true });
  await expect(submit).toBeEnabled({ timeout: 30_000 });
  await page.fill('#name', name);
  await submit.click();
  await expect(page.locator('#words')).toBeVisible();
  const candidate = await pair.event((value) => value.event === 'candidate');
  expect(candidate.name).toBe(name);
  await expect(page.locator('#words')).toHaveText((candidate.words as string[]).join(' '));
  pair.child.stdin.write('confirm\n');
  const paired = await pair.event((value) => value.reason === 'paired');
  // The CLI can finish before the browser saves its key and opens the session (#7623).
  // Wait for either outcome so a refusal fails immediately.
  const status = page.locator('#status:is([data-state="paired"], [data-state="blocked"])');
  expect(await status.getAttribute('data-state')).toBe('paired');
  await expect(status).toHaveText('This browser is paired. You can close this page.');
  await pair.exited;
  expect(paired.name).toBe(name);
  const { clientId } = paired;
  if (typeof clientId !== 'string' || !clientId) throw new Error('Pairing omitted its client ID');
  const browser = { clientId, name, context, page, profile };
  if (!options.talk) {
    const machine = pairedMachine(world, browser);
    expect(machine.name).toBe(name);
    expect(machine.sendingScope).toBe(false);
  }
  if (name === 'attach-viewer') context.once('page', (viewer) => observePreview(world, viewer));
  return browser;
}

/** Open the mounted Colab app as this paired device. */
export async function openColab(door: Pick<Door, 'mounts'>, browser: PairedBrowser): Promise<Page> {
  const page = await browser.context.newPage();
  const response = await page.goto(`${door.mounts}colab/`);
  expect(response?.status()).toBe(200);
  return page;
}

/**
 * Kill tmt-remote with SIGKILL and start it again on the same port, so paired
 * browsers keep their origin. The caller releases any core barrier first when
 * the owned core child must finish before Remote's serve lease frees.
 */
export async function restartRemote(world: AcceptanceWorld, door: Door): Promise<void> {
  await door.remote.kill();
  const port = Number(new URL(door.address).port);
  const remote = world.spawn(`remote-serve-${Date.now()}`, world.binaries.remote, [
    'serve',
    '--json',
    '--port',
    String(port),
  ]);
  const descriptor = await remote.event((value) => typeof value.address === 'string');
  if (new URL(descriptor.address as string).origin !== door.origin)
    throw new Error('Remote restarted on another origin');
  door.remote = remote;
  door.address = descriptor.address as string;
  door.mounts = `${door.address}/x/`;
}

/** Stop and start tmt-colab so its mounted socket and sync state are rebuilt. */
export async function restartColab(
  world: AcceptanceWorld,
  door: Door,
  whileStopped?: () => Promise<void>,
): Promise<void> {
  await door.colab.stop();
  await whileStopped?.();
  const colab = world.spawn(`colab-serve-${Date.now()}`, world.binaries.colab, [
    'serve',
    '--json',
    '--no-open',
  ]);
  await colab.event((value) => value.state === 'mounted');
  door.colab = colab;
}

export interface UnpairedBrowser {
  context: BrowserContext;
  page: Page;
  /** Every request the profile made: URL, and POST body when it had one. */
  requests: { url: string; body: string | null }[];
}

/** A fresh browser profile with no pairing, as the default browser is when an opener hands it a link. */
export async function freshBrowser(world: AcceptanceWorld, name: string): Promise<UnpairedBrowser> {
  const profile = path.join(world.root, `profile-${name}`);
  fs.mkdirSync(profile, { mode: 0o700 });
  const context = await chromium.launchPersistentContext(profile, { headless: true });
  world.onFailure(() => attachOwnPublications(context));
  world.onDispose((stage) => closeContext(context, stage));
  const requests: UnpairedBrowser['requests'] = [];
  context.on('request', (request) =>
    requests.push({ url: request.url(), body: request.postData() }),
  );
  const page = await context.newPage();
  return { context, page, requests };
}

/**
 * Open a reader link in a fresh Chromium profile that never paired with the door. The profile
 * is its own origin storage, so nothing from an owner or paired device is shared with it.
 */
export async function openReaderLink(
  world: AcceptanceWorld,
  door: Door,
  readerPath: string,
  name: string,
  beforeNavigate?: (page: Page) => void | Promise<void>,
): Promise<UnpairedBrowser> {
  const browser = await freshBrowser(world, name);
  await beforeNavigate?.(browser.page);
  await browser.page.goto(new URL(readerPath, `${door.address}/`).href);
  return browser;
}
