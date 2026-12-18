// Point-and-fix on a design-system page (#5866): a person comments on an example with @agent, the
// agent patches that example through the CLI, and the open Design page re-renders it live; Chat
// works on the same page.
import { expect, test, type WebSocket } from '@playwright/test';
import { pairBrowser, startDoor } from './harness/browser.js';
import {
  annotationInput,
  composeChat,
  createPage,
  freePort,
  run,
  sendChat,
} from './harness/ask.js';
import { awaitCreation } from './harness/design-system.js';
import { withWorld } from './harness/with-world.js';

for (const round of [1, 2, 3, 4, 5]) test(`probe round ${round}`, async () => {
  test.setTimeout(360_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const agent = await world.startAgent('sample-1');
    const browser = await pairBrowser(world, 'sample-lead', { talk: true });
    // A serve without `page.new` makes a new system's root under an existing page and detaches it.
    createPage(world, 'sample-lead notes', '<h1>Notes</h1>');
    const page = await browser.context.newPage();
    // Open page connections (Colab sync sockets), as the door sees them.
    const sync = new Set<WebSocket>();
    // Page connections opened so far: each is one page read (a component compile opens each page).
    let syncOpened = 0;
    // Rate probe (#8126): message types and times only, never their contents.
    const trace: [number, string][] = [];
    const mark = (what: string) => trace.push([Date.now(), what]);
    let sockets = 0;
    page.on('console', (message) => {
      if (message.text().startsWith('PROBESTEP')) mark(message.text().slice(10, 900));
    });
    const path = (url: string) =>
      new URL(url).pathname.replace(/[0-9a-f]{8}-[0-9a-f-]{27}/g, ':id').replace(/[0-9a-f]{64}/g, ':hash');
    page.on('request', (request) => {
      if (['fetch', 'xhr'].includes(request.resourceType())) mark(`> ${request.method()} ${path(request.url())}`);
    });
    page.on('requestfinished', (request) => {
      if (['fetch', 'xhr'].includes(request.resourceType())) mark(`< ${path(request.url())}`);
    });
    page.on('requestfailed', (request) => {
      if (['fetch', 'xhr'].includes(request.resourceType())) mark(`x ${path(request.url())}`);
    });
    page.on('websocket', (socket) => {
      if (!new URL(socket.url()).pathname.endsWith('/sync')) return;
      const name = `ws${++sockets}`;
      const frame = (way: string) => (data: { payload: string | Buffer }) => {
        if (typeof data.payload !== 'string') return void mark(`${name} ${way} binary`);
        try {
          const value = JSON.parse(data.payload) as { type?: string; code?: string };
          if (value.type !== 'awareness') mark(`${name} ${way} ${value.type}${value.code ? ` ${value.code}` : ''}`);
        } catch {
          mark(`${name} ${way} unreadable`);
        }
      };
      mark(`${name} open`);
      socket.on('framesent', frame('>'));
      socket.on('framereceived', frame('<'));
      socket.on('close', () => mark(`${name} close`));
      syncOpened++;
      sync.add(socket);
      socket.on('close', () => sync.delete(socket));
    });
    // Held list reads in flight across this browser's tabs (#6162), counted from the first request.
    // A closed tab never reports its last request finished, so each tab counts its own.
    const inFlight = new Map<number, number>();
    const detached = new Map<number, number>();
    let measuringEdit = false;
    // Held list reads answered so far, across tabs: one answers after each change to the list.
    let heldAnswers = 0;
    const held = {
      by: new Set<number>(),
      get now() {
        return [...inFlight.values()].reduce((sum, count) => sum + count, 0);
      },
    };
    const watch = (tab: number, target: typeof page) => {
      target.on('framedetached', () => {
        if (measuringEdit) detached.set(tab, (detached.get(tab) ?? 0) + 1);
      });
      const isHeld = (url: string) =>
        /\/api\/pages\/after\/[0-9a-f]{64}$/.test(new URL(url).pathname);
      target.on('request', (request) => {
        if (!isHeld(request.url())) return;
        inFlight.set(tab, (inFlight.get(tab) ?? 0) + 1);
        held.by.add(tab);
      });
      const done = (request: { url(): string }) => {
        if (!isHeld(request.url())) return;
        inFlight.set(tab, (inFlight.get(tab) ?? 1) - 1);
        heldAnswers++;
      };
      target.on('requestfinished', done);
      target.on('requestfailed', done);
    };
    watch(0, page);
    await page.setViewportSize({ width: 1440, height: 1000 });
    await page.goto(`${door.origin}/design/`);
    await page.locator('.tmt-ui-shell-open:visible').click();
    await page
      .locator('.tmt-ui-rail-current-menu')
      .getByRole('button', { name: 'New design system', exact: true })
      .click();
    const dialog = page.getByRole('dialog', { name: 'New design system', exact: true });
    await dialog.getByRole('textbox', { name: 'Name', exact: true }).fill('Brio');
    await dialog.getByRole('textbox', { name: 'Tag prefix', exact: true }).fill('brio');
    await dialog.getByRole('button', { name: 'Create', exact: true }).click();
    await awaitCreation(dialog, 120_000);
    const created = Date.now();
    // The dialog closes once Design has listed and opened the new system (#7952); its overview, not
    // the tmt GUI overview the dialog covered (which has a Button card too), holds the card.
    await expect(page).toHaveURL(/\/design\/systems\/[0-9a-f-]+$/, { timeout: 60_000 });
    // The system opens at its overview (#7113): its Button card opens the page.
    const frame = page.locator('.design-workspace iframe').first().contentFrame();
    await frame.getByRole('link', { name: 'Button', exact: true }).click();
    const opened = Date.now();
    await expect(page).toHaveURL(/\/design\/systems\/[0-9a-f-]+\/[0-9a-f-]+$/);
    const pageId = page.url().split('/').pop()!;
    const example = frame.locator('[data-ds-example="button:secondary"]');
    const draft = example.getByRole('button', { name: 'Draft', exact: true });
    // A new system's tree comes from the owner list and its page reuses the docs the system page
    // just compiled from, so the first draft draws within the default wait (#6177).
    await expect(draft).toBeVisible();
    // The measurement #6177 reports: from the dialog closing to the first Draft, and the part
    // after the system page drew and its component link was followed.
    console.log(
      `first draft ${Date.now() - created} ms after creation (${Date.now() - opened} ms after opening the page)`,
    );
    await expect(draft).not.toHaveAttribute('data-variant', 'outline');

    // The open page follows its system's draft (#6162). A new system has far more component pages
    // than the door's 16 tunnels, yet the page holds two connections: its own and its system's root.
    // Component changes come from the live page list, never a connection per component.
    await expect.poll(() => sync.size, { timeout: 30_000 }).toBe(2);
    // A CLI edit to a component page no browser has open recompiles the draft the page follows.
    const card = page.getByRole('link', { name: 'Card brio-card', exact: true });
    const cardId = (await card.getAttribute('href'))!.split('/').pop()!;
    run(world, world.binaries.colab, [
      'page',
      'patch',
      cardId,
      '--find',
      '"css": "',
      '--replace',
      '"css": ".zz-live-6162{outline:0}',
      '--json',
    ]);
    await expect
      .poll(
        () =>
          frame
            .locator('style')
            .evaluateAll((nodes) =>
              nodes.some((node) => node.textContent?.includes('.zz-live-6162')),
            ),
        { timeout: 30_000 },
      )
      .toBe(true);
    expect(sync.size).toBe(2);

    // A membership change elsewhere in the space (a new page) moves every page's revision but no
    // component's content revision: the follow reads no component page for it (#6179). The next
    // component edit then reads only that page and the root.
    const answered = heldAnswers;
    const connectionsBefore = syncOpened;
    const membershipAt = Date.now();
    createPage(world, 'sample-lead elsewhere', '<h1>Elsewhere</h1>');
    await expect.poll(() => heldAnswers, { timeout: 30_000 }).toBeGreaterThan(answered);
    run(world, world.binaries.colab, [
      'page',
      'patch',
      cardId,
      '--find',
      '"css": "',
      '--replace',
      '"css": ".zz-live-6179{outline:0}',
      '--json',
    ]);
    const editAt = Date.now();
    await expect
      .poll(
        () =>
          frame
            .locator('style')
            .evaluateAll((nodes) =>
              nodes.some((node) => node.textContent?.includes('.zz-live-6179')),
            ),
        { timeout: 30_000 },
      )
      .toBe(true);
    // The measurement #6179 reports.
    console.log(
      `after a membership change the follow drew a component edit ${Date.now() - editAt} ms after it (${Date.now() - membershipAt} ms after the change), opening ${syncOpened - connectionsBefore} page connections`,
    );
    expect(syncOpened - connectionsBefore).toBeLessThanOrEqual(2);
    await expect.poll(() => sync.size, { timeout: 30_000 }).toBe(2);

    // Selection mode, then a click anywhere in the example quotes the whole example.
    await frame.locator('h1').click();
    await page.keyboard.press('c');
    await draft.click();
    const popover = page.getByRole('dialog', { name: 'Annotate selection' });
    await expect(popover).toContainText('button:secondary');
    const input = await annotationInput(popover, agent.name);
    await input.fill(`@${agent.name} Make this the outline variant.`);
    await input.press('Enter');
    await expect.poll(() => agent.received().length).toBe(1);
    const asked = String(agent.received()[0]!.message);
    expect(asked).toContain('button:secondary');
    expect(asked).toContain('Make this the outline variant.');

    // The agent finds the example by its root and patches its live markup and snippet together.
    const read = JSON.parse(
      run(world, world.binaries.colab, [
        'page',
        'read',
        pageId,
        '--grep',
        'data-ds-example="button:secondary"',
        '--context',
        '6',
        '--json',
      ]),
    ) as unknown;
    const strings = (value: unknown): string[] =>
      typeof value === 'string'
        ? [value]
        : value && typeof value === 'object'
          ? Object.values(value).flatMap(strings)
          : [];
    expect(strings(read).join('\n')).toContain('variant="secondary">Draft</brio-button>');
    if (round > 3)
      await page.evaluate(() => void ((globalThis as { probeReplace?: boolean }).probeReplace = true));
    mark('patch');
    run(world, world.binaries.colab, [
      'page',
      'patch',
      pageId,
      '--find',
      '<brio-button variant="secondary">Draft</brio-button>',
      '--replace',
      '<brio-button variant="outline">Draft</brio-button>',
      '--find',
      '&lt;brio-button variant=&quot;secondary&quot;&gt;Draft',
      '--replace',
      '&lt;brio-button variant=&quot;outline&quot;&gt;Draft',
      '--json',
    ]);
    // The patched page is also one of its system's components: the draft recompiles once the edit
    // settles and the frame draws again, so this waits past the in-place update.
    await expect(draft).toHaveAttribute('data-variant', 'outline', { timeout: 20_000 });
    await expect(example.locator('pre')).toContainText(
      '<brio-button variant="outline">Draft</brio-button>',
    );

    // Chat with @agent on the same Design page.
    await page.keyboard.press('Escape');
    const composed = await composeChat(page, agent, 'Which examples use the outline variant?');
    mark('enter');
    const sentAt = Date.now();
    let failure: unknown;
    await sendChat(page, composed).catch((error: unknown) => (failure = error));
    mark(failure ? 'timed out' : 'sent');
    const panel = page.getByTestId('chat-panel');
    const shown = await panel
      .locator('[role="status"], [role="alert"], [data-failure-reference]')
      .allInnerTexts()
      .catch(() => []);
    const left = await panel
      .getByRole('combobox', { name: 'Message' })
      .innerText({ timeout: 1000 })
      .catch(() => 'no composer');
    const from = failure ? sentAt - 8000 : sentAt - 5000;
    console.log(
      `PROBE ${failure ? 'FAIL' : 'PASS'} ${round > 3 ? 'forced' : 'natural'} received=${composed.received()} draft=${left.trim().length} shown=${JSON.stringify(shown)}\n` +
        trace
          .filter(([at]) => at >= from)
          .map(([at, what]) => `PROBE   ${at - sentAt} ${what}`)
          .join('\n'),
    );
    if (failure) throw failure;
    expect(composed.delivered()).toContain('Which examples use the outline variant?');
  });
});
