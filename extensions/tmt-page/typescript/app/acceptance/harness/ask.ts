import { chatAction, pageAction, sidePanelAtRest } from '../../test/page-actions.js';
import { chatRegion } from '../../test/comments-region.js';
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { createHash } from 'node:crypto';
import { expect, test, type Locator, type Page } from '@playwright/test';
import { text } from '../../src/strings.js';
import type { Door, PairedBrowser } from './browser.js';
import { until } from './process.js';
import type { AcceptanceWorld, Agent } from './world.js';

// A pending or failed Chat echo has the same tiles as the recorded comment (#8156, #7613).
export const recordedAttachments = (panel: Locator) =>
  panel.getByTestId('comment-entry').getByTestId('message-attachment');

/** Run a real binary with the world's environment; fails with its output. */
export function run(
  world: AcceptanceWorld,
  binary: string,
  args: string[],
  input?: string,
  callerPane?: string,
): string {
  const { TMT_AGENT, ...person } = world.env(callerPane);
  // Outside an agent's pane a page is set up as a person would: an agent locks blocks first (#8722).
  // No block command opens a browser, which is what the flag prevents.
  const env = callerPane || args[0] !== 'block' ? { ...person, TMT_AGENT } : person;
  try {
    const output = execFileSync(binary, args, {
      env,
      encoding: 'utf8',
      maxBuffer: 64 * 1024 * 1024,
      input,
      stdio: [input === undefined ? 'ignore' : 'pipe', 'pipe', 'pipe'],
    });
    return output;
  } catch (error) {
    const failed = error as { stdout?: string; stderr?: string; status?: number; signal?: string };
    throw new Error(`${binary} ${args.join(' ')} failed: ${failed.stdout}${failed.stderr}`, {
      cause: error,
    });
  }
}

/** Fresh whole-fixture range for scenarios testing native publication rather than anchoring.
 * A scenario that already holds the page's exact current source passes it as `held` and
 * skips the read; the patch's range fence still refuses any other source. */
export function patchArgs(
  world: AcceptanceWorld,
  page: string,
  flags: string[],
  held?: string,
): string[] {
  const source =
    held ??
    (
      JSON.parse(run(world, world.binaries.colab, ['read', page, '--json'])) as {
        source: string;
      }
    ).source;
  const lines = Math.max(1, source.split('\n').length - Number(source.endsWith('\n')));
  return [
    'patch',
    page,
    '--lines',
    `1:${lines}`,
    '--range-sha256',
    createHash('sha256').update(source).digest('hex'),
    ...flags,
  ];
}

/** One paired machine with its person's revision, as `tmt remote members` reports them. */
export interface PairedMachine {
  memberId: string;
  memberRevision: number;
  clientId: string;
  name: string;
  /** The machine grant revision. */
  revision: number;
  revoked: boolean;
  sendingScope: boolean;
}

/** Every machine of every person paired with this Remote, following each view's cursor. */
export function pairedMachines(world: AcceptanceWorld): PairedMachine[] {
  const rows = <T>(args: string[], key: string): T[] => {
    const all: T[] = [];
    let cursor: string | null = null;
    do {
      const view = JSON.parse(
        run(world, world.binaries.remote, [
          ...args,
          '--json',
          // One word: a cursor may start with '-' (#5934).
          ...(cursor ? [`--cursor=${cursor}`] : []),
        ]),
      ) as Record<string, unknown> & { nextCursor: string | null };
      all.push(...(view[key] as T[]));
      cursor = view.nextCursor;
    } while (cursor);
    return all;
  };
  return rows<{ memberId: string; revision: number }>(['members'], 'members').flatMap((member) =>
    rows<Omit<PairedMachine, 'memberId' | 'memberRevision'>>(
      ['members', 'machines', member.memberId],
      'machines',
    ).map((machine) => ({
      ...machine,
      memberId: member.memberId,
      memberRevision: member.revision,
    })),
  );
}

/** Names can change or repeat. Read current revisions for the client Remote paired (#7846). */
export function pairedMachine(world: AcceptanceWorld, browser: PairedBrowser): PairedMachine {
  const machine = pairedMachines(world).find((m) => m.clientId === browser.clientId);
  if (!machine) throw new Error(`Paired client for ${browser.name} is absent from the roster`);
  if (machine.revoked) throw new Error(`Paired client for ${browser.name} is already revoked`);
  return machine;
}

/** Revoke one exact machine through Remote, fenced on the revisions just observed. */
export function revokeMachine(world: AcceptanceWorld, browser: PairedBrowser): void {
  const machine = pairedMachine(world, browser);
  run(world, world.binaries.remote, [
    'members',
    'remove-machine',
    machine.clientId,
    '--member-revision',
    String(machine.memberRevision),
    '--grant-revision',
    String(machine.revision),
    '--json',
  ]);
}

export interface CreatedPage {
  pageId: string;
  /** Root-relative public page path: `/page/<short-id>`. */
  path: string;
  /** The work number `page create` reports (#7677), when the owner issued one. */
  workNumber?: string;
}

/** The path the app shows for a created page: its work number's (#8075). */
export function pageAddress(page: { pageId: string; workNumber?: string }): string {
  if (!page.workNumber) throw new Error(`Page ${page.pageId} was created without a work number`);
  return `/page/${page.workNumber}`;
}

/** Create/register/write through the real CLI; fixture registration is explicit, never parsed here. */
export function createPage(
  world: AcceptanceWorld,
  title: string,
  html: string,
  callerPane?: string,
  registrations: readonly { id: string; agent?: string }[] = [],
  /** A published program from before `tmt page` has its own words for it. */
  create: readonly ['create'] | readonly ['page', 'create'] = ['create'],
): CreatedPage {
  // Creation captures optional provenance through the real public Remote status command.
  world.linkExtensions();
  const created = JSON.parse(
    run(
      world,
      world.binaries.colab,
      [
        ...create,
        '--html',
        '--reason',
        'Exercise the HTML source path',
        '--title',
        title,
        '--layout',
        'column',
        '--file',
        '-',
        '--json',
        '--no-open',
      ],
      registrations.length ? '' : html,
      callerPane,
    ),
  ) as { pageId: string; path: string; workNumber?: string };
  if (registrations.length) {
    for (const question of registrations)
      run(
        world,
        world.binaries.colab,
        [
          'question',
          'add',
          created.pageId,
          '--id',
          question.id,
          ...(question.agent === undefined ? [] : ['--agent', question.agent]),
          '--json',
        ],
        undefined,
        callerPane,
      );
    run(
      world,
      world.binaries.colab,
      patchArgs(world, created.pageId, ['--file', '-', '--json']),
      html,
      callerPane,
    );
  }
  return {
    pageId: created.pageId,
    path: created.path,
    ...(created.workNumber ? { workNumber: created.workNumber } : {}),
  };
}

/** Open a created page under the Remote door as this paired device. */
export async function openPage(
  door: Pick<Door, 'address'>,
  browser: PairedBrowser,
  created: CreatedPage,
  beforeNavigate?: (page: Page) => void | Promise<void>,
): Promise<Page> {
  const page = await browser.context.newPage();
  await beforeNavigate?.(page);
  await page.goto(new URL(created.path, `${door.address}/`).href);
  return page;
}

/** The closed states a page header can stay in; the label is mapped to one, never copied. */
const liveLabels: ReadonlyArray<readonly [string, string]> = [
  ['live', text.live],
  ['opening', text.loading],
  ['stopped', text.blocked],
  ['reconnecting', text.reconnecting],
  ['archived', text.archiveReadOnly],
];

/**
 * The closed cause an ended page names, mapped from the parent's reference label (the `Code:` line
 * of its terminal notice); `none` when it shows no such notice and `other` for a label outside the set.
 */
const endedCauses = Object.entries(text.failureReference);

/**
 * Attaches `colab-live-state` and returns it with the renderer notice: which state the header is in,
 * whether the renderer frame exists, the tab's visibility and the cause an ended connection names. It
 * reads the parent's status label, reference label and product notices only, never authored frame
 * text. Undefined when the page cannot be read: a missing diagnostic never replaces a failure.
 */
export async function attachLiveState(page: Page) {
  try {
    // #3083: name only the renderer notice shown, not the cause of its failure.
    // An ended connection can also stop the preview without either renderer notice.
    // These notices are product copy, so naming which one shows leaks no page text.
    const seen = await page.locator('body').evaluate(
      (_body, { failed, navigation }) => {
        const notice = document.body.innerText;
        return {
          label: document.querySelector('.page-connection .status-label')?.textContent ?? null,
          frame: document.querySelector('iframe') !== null,
          visible: document.visibilityState === 'visible',
          reference: document.querySelector('[data-failure-reference]')?.textContent ?? null,
          stop: notice.includes(failed)
            ? 'failed'
            : notice.includes(navigation)
              ? 'navigation'
              : 'none',
          // #9703: a page without its header is on its way in, could not open, or never came.
          open: document.querySelector('.page-connection')
            ? 'page'
            : document.querySelector('[data-page-frame]')
              ? 'opening'
              : document.querySelector('[data-testid="page-open-failure"]')
                ? 'failed'
                : notice.trim()
                  ? 'other'
                  : 'empty',
        };
      },
      { failed: text.failed, navigation: text.navigation },
      { timeout: 1_000 },
    );
    const known = liveLabels.find(([, value]) => value === seen.label);
    const shown = {
      state: seen.label === null ? 'none' : (known?.[0] ?? 'other'),
      frame: seen.frame,
      visibility: seen.visible ? 'visible' : 'hidden',
      ended:
        seen.reference === null
          ? 'none'
          : (endedCauses.find(([, label]) => label === seen.reference)?.[0] ?? 'other'),
    };
    await test.info().attach('colab-live-state', {
      body: JSON.stringify(shown),
      contentType: 'application/json',
    });
    return { ...shown, stop: seen.stop, open: seen.open };
  } catch {
    return undefined;
  }
}

/** Wait for the page header to say Live. A failure attaches `colab-live-state` and is rethrown. */
export async function expectLive(page: Page, timeout?: number): Promise<void> {
  const label = page.locator('.page-connection .status-label');
  try {
    await expect(label).toHaveText(text.live, { timeout });
  } catch (error) {
    const shown = await attachLiveState(page);
    // The hosted log keeps this line for the renderer notice, which the live-state row does not carry.
    if (error instanceof Error) error.message += ` · renderer stop ${shown?.stop ?? 'unavailable'}`;
    throw error;
  }
}

/** Wait for the page to say it is reconnecting. A failure says in the hosted log what the page showed
 * instead: still live, or ended and for which cause (#8174). */
export async function expectReconnecting(page: Page, timeout = 30_000): Promise<void> {
  try {
    await expect(page.locator('.page-attention[data-attention="reconnecting"]')).toBeVisible({
      timeout,
    });
  } catch (error) {
    const shown = await attachLiveState(page);
    if (error instanceof Error)
      error.message += ` · page ${shown?.state ?? 'unavailable'}, ended ${shown?.ended ?? 'unavailable'}`;
    throw error;
  }
}

/** Select the text of one element inside the sandboxed renderer frame. */
export async function selectInRenderer(page: Page, selector: string): Promise<void> {
  // Paired viewers have separate browser contexts; keyboard checks target this viewer.
  await page.bringToFront();
  await page
    .frameLocator('iframe')
    .locator(selector)
    .evaluate((node) => {
      node.scrollIntoView({ block: 'center', behavior: 'instant' });
    });
  await page
    .frameLocator('iframe')
    .locator(selector)
    .evaluate((node) => {
      const range = document.createRange();
      range.selectNodeContents(node);
      const selection = node.ownerDocument.getSelection()!;
      selection.removeAllRanges();
      selection.addRange(range);
    });
  await expect(page.getByTestId('selection-ask')).toBeVisible();
}

/**
 * Find the shared field once the agent directory has settled; the caller supplies the visible
 * recipient mention in its draft. Fill only the field this returns: a fresh composer seeds its
 * default mention when the directory resolves, and Playwright's fill (select all, then insert)
 * would take that seed between its two steps and read `@agent @agent text`.
 */
export async function annotationInput(container: Locator, _agent?: string) {
  const input = container.getByRole('combobox', { name: 'Message', exact: true });
  await expect(input).toBeVisible();
  // Directory readiness is status-only. No hidden recipient selection is made here.
  const composer = input.locator('xpath=ancestor::section[@data-testid="annotation-compose"][1]');
  await expect(composer.locator('.annotation-hint[role="status"]')).not.toContainText('Checking');
  await sidePanelAtRest(container.page());
  return input;
}

/**
 * The message text a composer field holds: one paragraph per line joined by LF, a mention as its
 * token. The mention chip's dot, removal control and machine suffix are presentation, and
 * `innerText` adds a line break around the chip's inline-flex box, so it is not the sent text.
 */
export async function composerText(field: Locator): Promise<string> {
  return field.evaluate((root) => {
    const read = (node: Node): string => {
      if (node.nodeType === Node.TEXT_NODE) return node.textContent ?? '';
      if (!(node instanceof HTMLElement)) return '';
      if (node.classList.contains('agent-chip')) {
        return node.querySelector('.agent-chip-name')?.textContent ?? '';
      }
      return Array.from(node.childNodes, read).join('');
    };
    return Array.from(root.children, read).join('\n');
  });
}

export interface ComposedChat {
  /** The text the recipient received for this turn; it exists only after Enter has sent it. */
  delivered(): string;
  /** Whether the recipient has received this turn. */
  received(): boolean;
}
export async function openChat(page: Page) {
  // A reload restores this window's Chat choice. Wait for the rail before deciding
  // whether to click, so a late mount cannot turn an open into a close (#7572).
  const rail = chatAction(page);
  await expect(rail).toBeAttached();
  if (
    // The outgoing sheet can still be painted after it has become inert.
    !(await chatRegion(page).isVisible()) &&
    (await rail.getAttribute('aria-expanded')) !== 'true'
  ) {
    const toggle = await pageAction(page, 'Chat');
    await expect(toggle).toBeAttached();
    await toggle.click();
  }
  await expect(chatRegion(page).getByTestId('chat-panel')).toBeVisible();
  await sidePanelAtRest(page);
}
/**
 * The composer's own line, which names who a send asks. The panel can show other status hints
 * beside it, such as "Could not observe agent results" (#8048).
 */
export const recipientLine = (panel: Locator) =>
  panel.getByTestId('annotation-compose').locator('.annotation-hint[role="status"]');
/**
 * Nothing is sent until the composer asks the named agent (#6349). A directory that settles
 * without the agent leaves the draft a plain comment, which would only fail later as a delivery
 * timeout; this fails at the cause instead. Call it again right before a send that follows other
 * edits (attachments), since the composer re-decides its recipients on every change.
 */
export async function expectAsks(panel: Locator, agent: string) {
  await expect(
    recipientLine(panel),
    `the composer does not ask ${agent}: the agent directory did not list it`,
  ).toContainText(new RegExp(`^Send to .*${agent.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}`));
}
/** Compose the visible mention and question, with no effect before Enter. */
export async function composeChat(
  page: Page,
  agent: Agent,
  question: string,
): Promise<ComposedChat> {
  await openChat(page);
  const panel = page.getByTestId('chat-panel');
  // The default mention seeds when the directory resolves; fill only after it has.
  const input = await annotationInput(panel, agent.name);
  const draft = `@${agent.name} ${question}`;
  await input.fill(draft);
  await expect.poll(() => composerText(input)).toBe(draft);
  await expectAsks(panel, agent.name);
  const turn = agent.received().length;
  return {
    received() {
      return agent.received().length > turn;
    },
    delivered() {
      const row = agent.received()[turn];
      if (typeof row?.message !== 'string') throw new Error('The turn was not received yet');
      return row.message;
    },
  };
}
/** Enter creates the frozen operation; discover its ID only from the admitted stream. */
export async function sendChat(page: Page, composed: ComposedChat) {
  const panel = page.getByTestId('chat-panel');
  const earlier = await panel
    .getByTestId('ask-entry')
    .evaluateAll((nodes) => nodes.map((node) => (node as HTMLElement).dataset.operationId));
  // Echoing keeps the next draft editable while the previous send is still settling.
  await expect(
    panel.getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true }),
  ).toBeEnabled();
  await panel.getByRole('combobox', { name: 'Message' }).press('Enter');
  const entries = panel.getByTestId('ask-entry');
  const added = async () =>
    (
      await entries.evaluateAll((nodes) =>
        nodes.map((node) => (node as HTMLElement).dataset.operationId),
      )
    ).filter((id) => !earlier.includes(id)).length;
  // A refused Ask is published at once. An accepted one is published only when Remote's
  // dispatch returns, and that dispatch includes Core's pane wake (#7855). So wait for whichever
  // comes first, the entry or the delivery, before judging the entry.
  await until(
    async () => (await added()) > 0 || composed.received(),
    'the Ask entry or its delivery',
  ).catch(async (error: Error) => {
    // Name the step that stopped (#8126): the panel shows its hints, failed rows and their codes.
    const shown = await panel
      .locator('[role="status"], [role="alert"], [data-failure-reference]')
      .allInnerTexts();
    throw new Error(`${error.message}. Chat shows: ${JSON.stringify(shown)}`);
  });
  await expect.poll(added).toBe(1);
  const operationId = (
    await entries.evaluateAll((nodes) =>
      nodes.map((node) => (node as HTMLElement).dataset.operationId),
    )
  ).find((id) => !earlier.includes(id));
  if (!operationId) throw new Error('No admitted Chat operation');
  return { ...composed, operationId };
}

export const askEntry = (page: Page, operationId: string): Locator =>
  page.locator(`[data-testid=ask-entry][data-operation-id="${operationId}"]`);

export const askState = (page: Page, operationId: string): Locator =>
  askEntry(page, operationId).getByTestId('ask-state');

const givenPorts = new Set<number>();

/**
 * A free loopback port, so Remote can restart on the same origin. It is free when it is returned
 * and its program takes it a moment later. So it is none of the ports that the system hands out by
 * itself, to any connection of any program (from 32768 on Linux and 49152 on macOS), and each
 * worker of a run has ports of its own.
 */
export async function freePort(): Promise<number> {
  const { createServer } = await import('node:net');
  const [first, count, workers] = [20_000, 10_000, 20];
  const worker = Number(process.env.TEST_PARALLEL_INDEX ?? 0) % workers;
  for (let attempt = 0; attempt < 200; attempt++) {
    const port = first + worker + workers * Math.floor(Math.random() * (count / workers));
    if (givenPorts.has(port)) continue;
    const free = await new Promise<boolean>((resolve, reject) => {
      const server = createServer();
      server.once('error', (error: NodeJS.ErrnoException) =>
        error.code === 'EADDRINUSE' ? resolve(false) : reject(error),
      );
      server.listen(port, '127.0.0.1', () => server.close(() => resolve(true)));
    });
    if (!free) continue;
    givenPorts.add(port);
    return port;
  }
  throw new Error('No free loopback port');
}

/** Opt-in evidence only: ordinary acceptance remains independent of specialized manifests. */
function composerEvidence(label: string) {
  const directory = process.env.COLAB_1817_NATIVE_TRACE_DIR;
  const file = process.env.COLAB_COMPOSER_ASSET_MANIFEST;
  const head = process.env.COLAB_COMPOSER_EXPECTED_HEAD;
  if ([directory, file, head].every((value) => value === undefined)) return undefined;
  if (
    !directory ||
    !path.isAbsolute(directory) ||
    !file ||
    !path.isAbsolute(file) ||
    !head ||
    !/^[a-f0-9]{40}$/.test(head) ||
    !/^[a-z-]+$/.test(label)
  )
    throw new Error('Set complete valid frozen composer evidence configuration.');
  const manifest = JSON.parse(fs.readFileSync(file, 'utf8')) as {
    head: string;
    policies: { parent: string; renderer: string };
    distAssets: { path: string; sha256: string; size: number }[];
  };
  expect(manifest.head).toBe(head);
  expect(manifest.distAssets).toHaveLength(11);
  expect(new Set(manifest.distAssets.map((asset) => asset.path)).size).toBe(11);
  for (const asset of manifest.distAssets) {
    if (
      !/^(?:assets\/[A-Za-z0-9_.-]+|[A-Za-z0-9_.-]+)$/.test(asset.path) ||
      !/^[a-f0-9]{64}$/.test(asset.sha256) ||
      !Number.isSafeInteger(asset.size) ||
      asset.size <= 0
    )
      throw new Error('Invalid frozen asset entry.');
  }
  if (
    typeof manifest.policies.parent !== 'string' ||
    !manifest.policies.parent ||
    typeof manifest.policies.renderer !== 'string' ||
    !manifest.policies.renderer ||
    /unsafe-inline|unsafe-eval/.test(manifest.policies.parent)
  )
    throw new Error('Invalid frozen composer CSP.');
  return { directory, head, manifest };
}

/** Original context trace and root witness; lifecycle cleanup stays with AcceptanceWorld. */
export async function composerTrace(
  world: AcceptanceWorld,
  browser: PairedBrowser,
  origin: string,
  label: string,
) {
  const evidence = composerEvidence(label);
  if (!evidence) return;
  const { directory, head } = evidence;
  fs.mkdirSync(directory, { recursive: true });
  const trace = path.join(directory, `${label}.zip`);
  const witness = path.join(directory, `${label}.world.json`);
  if (fs.existsSync(trace) || fs.existsSync(witness))
    throw new Error('Refuse to overwrite original evidence.');
  fs.writeFileSync(
    witness,
    JSON.stringify(
      {
        label,
        workerPid: process.pid,
        root: world.root,
        profile: browser.profile,
        tmuxSocket: world.socketPath,
        sockets: world.sockets(),
        origin: new URL(origin).origin,
        expectedHead: head,
      },
      null,
      2,
    ),
    { flag: 'wx' },
  );
  await browser.context.tracing.start({ screenshots: true, snapshots: true, sources: true });
  world.onDispose(() => browser.context.tracing.stop({ path: trace }));
}

/** Read every frozen embedded asset so original trace resources carry all eleven bodies. */
export async function composerAssets(page: Page, label: string) {
  const evidence = composerEvidence(label);
  if (!evidence) return;
  const { directory, head, manifest } = evidence;
  const mount = new URL('./', page.url());
  const observed: { path: string; size: number; sha256: string }[] = [];
  for (const asset of manifest.distAssets) {
    if (!/^(?:assets\/[A-Za-z0-9_.-]+|[A-Za-z0-9_.-]+)$/.test(asset.path))
      throw new Error('Invalid frozen asset path.');
    const response = await page.context().request.get(new URL(asset.path, mount).href);
    expect(response.status(), asset.path).toBe(200);
    const body = await response.body();
    expect(body.length, asset.path).toBe(asset.size);
    const sha256 = createHash('sha256').update(body).digest('hex');
    expect(sha256, asset.path).toBe(asset.sha256);
    observed.push({ path: asset.path, size: body.length, sha256 });
    expect(response.headers()['content-security-policy'], asset.path).toBe(
      asset.path === 'renderer.html' ? manifest.policies.renderer : manifest.policies.parent,
    );
  }
  fs.writeFileSync(
    path.join(directory, `${label}.assets.json`),
    JSON.stringify({ head, origin: mount.origin, mount: mount.pathname, observed }, null, 2),
    { flag: 'wx' },
  );
}
