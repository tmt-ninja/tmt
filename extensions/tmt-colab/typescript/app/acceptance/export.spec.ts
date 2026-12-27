import { pageAction } from '../test/page-actions.js';
import { openCard } from '../test/comments-region.js';
import { expect, test, type Page } from '@playwright/test';
import { mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { pairBrowser, startDoor } from './harness/browser.js';
import {
  annotationInput,
  createPage,
  freePort,
  openPage,
  run,
  selectInRenderer,
} from './harness/ask.js';
import { until } from './harness/process.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

// Every ordinary page's export carries its standalone copy (#6077).
const FILES = [
  'page.html',
  'page.standalone.html',
  'conversations.json',
  'conversations.md',
  'manifest.json',
] as const;

/** Every file the parent's Export panel offers, downloaded through the real browser. */
async function browserExport(page: Page): Promise<Record<string, Buffer>> {
  await (await pageAction(page, 'Export page')).click();
  const panel = page.getByRole('region', { name: 'Export page' });
  await expect(panel.getByRole('button', { name: 'Download page.html' })).toBeEnabled();
  const list = panel.getByRole('list', { name: 'Page files', exact: true });
  await expect(list.getByRole('listitem')).toHaveCount(FILES.length);
  const files: Record<string, Buffer> = {};
  for (const name of FILES) {
    const row = list.getByRole('listitem').filter({ hasText: name });
    const action = row.getByRole('button', { name: `Download ${name}`, exact: true });
    await expect(action).toHaveText('Download');
    const pending = page.waitForEvent('download');
    await action.click();
    const received = await pending;
    expect(received.suggestedFilename()).toBe(name);
    expect(await received.failure()).toBeNull();
    files[name] = readFileSync((await received.path())!);
  }
  await expect(panel.getByRole('status')).toContainText('All downloads requested');
  await page.locator('.tmt-ui-drawer[data-panel="export"] .tmt-ui-drawer-header button').click();
  return files;
}

test.afterEach(disposeActiveWorlds);
test('browser and CLI export the same two-writer discussion and Ask conversation', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const agent = await world.startAgent('export-agent');
    const a = await pairBrowser(world, 'export-author', { talk: true });
    const b = await pairBrowser(world, 'export-replier', { talk: true });
    const html =
      '<h1>Export review</h1><p id="quote">A `tick` &amp; <em>🌍 exact quote</em> to discuss.</p>';
    const created = createPage(world, 'Export review', html);
    const first = await openPage(door, a, created);
    const second = await openPage(door, b, created);

    // Each writer explicitly sends one turn in the same anchored conversation.
    const body = '@' + agent.name + ' Please check ``` this & <b>that</b>.\nSecond line.';
    const follow = `@${agent.name} A reply from the second device.`;
    await selectInRenderer(first, '#quote');
    await first.getByTestId('selection-ask').click();
    const opening = await annotationInput(first.locator('.annotation-new'), agent.name);
    await opening.fill(body);
    await opening.press('Enter');
    await until(() => agent.received().length === 1, 'opening annotation delivered');
    const t1 = first.getByTestId('comment-thread').first();
    await expect(t1.getByTestId('ask-reply')).toBeVisible();
    const operationId = (await t1.getByTestId('ask-entry').getAttribute('data-operation-id'))!;
    const messageId = (await t1.getByTestId('comment-entry').getAttribute('data-message-id'))!;
    await (await pageAction(second, 'Comments')).click();
    // Comments opens to its cards (#7089); the thread's card opens it.
    await openCard(second);

    const t2 = second.getByTestId('comment-thread').first();
    await expect(t2).toHaveAttribute('data-anchor', 'attached');
    await expect(
      t2
        .locator(`[data-testid=ask-entry][data-operation-id="${operationId}"]`)
        .getByTestId('ask-reply'),
    ).toBeVisible();
    const reply = await annotationInput(t2, agent.name);
    await reply.fill(follow);
    await reply.press('Enter');
    await until(() => agent.received().length === 2, 'follow-up annotation delivered');
    await expect(t1.getByTestId('comment-entry')).toHaveCount(2);
    await expect(t1.getByTestId('ask-reply')).toHaveCount(2);
    await expect(t2.getByTestId('ask-reply')).toHaveCount(2);
    expect(world.coreCalls().filter((call) => call.operation === 'dispatch.create')).toHaveLength(
      2,
    );

    // Both surfaces export the same authorized view.
    const browser = await browserExport(first);
    const directory = mkdtempSync(path.join(tmpdir(), 'colab-export-'));
    try {
      const exported = JSON.parse(
        run(world, world.binaries.colab, ['export', created.pageId, '--dir', directory, '--json']),
      ) as { directory: string; files: { name: string }[] };
      expect(exported.files.map((file) => file.name)).toEqual([...FILES]);
      const native = Object.fromEntries(
        FILES.map((name) => [name, readFileSync(path.join(exported.directory, name))]),
      );
      // The copy is the same bytes from both: the frame's document around the exact source, with the
      // same build's runtime base and theme.
      for (const name of [
        'page.html',
        'page.standalone.html',
        'conversations.json',
        'conversations.md',
      ] as const)
        expect(browser[name].equals(native[name]), name).toBe(true);
      const manifests = [browser, native].map((files) =>
        JSON.parse(files['manifest.json'].toString('utf8')),
      );
      for (const manifest of manifests) delete manifest.exportedAtMs;
      expect(manifests[0]).toEqual(manifests[1]);
      expect(manifests[0].discussions).toEqual({
        included: true,
        scope: 'current-epoch',
        format: 'tmt-colab-conversations',
        version: 1,
      });

      const conversations = JSON.parse(native['conversations.json'].toString('utf8'));
      expect(conversations.threads).toHaveLength(1);
      const [thread] = conversations.threads;
      expect(thread.anchor.exact).toContain('exact quote');
      // The reply was written after its writer saw the opening comment: causal order, not key order.
      expect(thread.comments.map((c: { body: string }) => c.body)).toEqual([body, follow]);
      expect(thread.comments.map((c: { sequence: string }) => c.sequence)).toEqual(['1', '2']);
      expect(new Set(thread.comments.map((c: { writer: string }) => c.writer)).size).toBe(2);
      expect(new Set(thread.comments.map((c: { deviceName: string }) => c.deviceName))).toEqual(
        new Set(['export-author', 'export-replier']),
      );
      expect(conversations.asks).toHaveLength(2);
      const ask = conversations.asks.find(
        (value: { operationId: string }) => value.operationId === operationId,
      );
      expect(ask).toMatchObject({
        operationId,
        state: 'accepted',
        thread: thread.id,
        messageIds: [messageId],
      });
      expect(ask.reply.body).toMatch(/^ask-reply:[0-9a-f]{16}$/);
      const reading = native['conversations.md'].toString('utf8');
      expect(reading).toContain(ask.reply.body);
      expect(reading).toContain('Second line.');
      // The body's backtick run cannot end its fence.
      expect(reading).toContain('````\n@' + agent.name + ' Please check ``` this');
    } finally {
      rmSync(directory, { recursive: true, force: true });
    }
  });
});

// What makes the copy is in the late chunk (`src/dialogs.ts`), so first paint does not carry it.
test('Export says to reload when an upgrade took its code away, and works after that', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const person = await pairBrowser(world, 'export-late');
    const created = createPage(world, 'Late export', '<h1>Late export</h1>');
    let gone = true;
    let asked = 0;
    await person.context.route(/\/(?:colab-module-)?dialogs-[\w-]+\.js$/, (route) => {
      asked++;
      return gone ? route.fulfill({ status: 404, body: '' }) : route.continue();
    });
    const page = await openPage(door, person, created);
    await (await pageAction(page, 'Export page')).click();
    // The panel comes from that chunk too, so a dialog says it in the panel's place.
    const missing = page.getByRole('dialog', { name: 'This could not be opened' });
    await expect(missing.getByRole('status')).toContainText('reload the page');
    const panel = page.getByRole('region', { name: 'Export page' });
    await expect(panel).toHaveCount(0);
    expect(asked).toBeGreaterThan(0);
    gone = false;
    await missing.getByRole('button', { name: 'Reload' }).click();
    await expect(missing).toHaveCount(0);
    await (await pageAction(page, 'Export page')).click();
    await expect(panel.getByRole('button', { name: 'Download page.html' })).toBeEnabled();
  });
});
