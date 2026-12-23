import { discussionThread } from '../test/comments-region.js';
import { pageAction } from '../test/page-actions.js';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { expect, test, type Page } from '@playwright/test';
import { pairBrowser, restartColab, startDoor } from './harness/browser.js';
import {
  annotationInput,
  composeChat,
  composerTrace,
  composerAssets,
  createPage,
  freePort,
  openChat,
  openPage,
  run,
  sendChat,
  askEntry,
} from './harness/ask.js';
import { until } from './harness/process.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

test.afterEach(disposeActiveWorlds);

/** Types `@` in Chat and returns the agent's option, the only one listed. */
async function onlyAgentOption(page: Page, agent: string) {
  await page.getByTestId('chat-panel').getByRole('combobox', { name: 'Message' }).fill('@');
  const options = page.getByRole('listbox').getByRole('option');
  await expect(options).toHaveCount(1);
  return page.getByRole('option', { name: `@${agent} · This machine`, exact: true });
}

test('page-visible device Chat threads send exact bytes once, preserve drafts, keep overlay geometry and survive reload/restart', async () => {
  await withWorld(async (world) => {
    const captureDirectory =
      process.env.COLAB_1817_CAPTURE_DIR ?? path.join(world.root, 'captures');
    fs.mkdirSync(captureDirectory, { recursive: true });
    const door = await startDoor(world, await freePort());
    const agent = await world.startAgent('chat-agent', { gated: true });
    // This plain recipient has no managed provider activity hooks. Pin the actual
    // Core telemetry rather than assuming Remote omits the optional field.
    const inventory = await world.tmt(['ls', '--json']);
    expect(inventory.code).toBe(0);
    expect(inventory.json?.identities).toEqual(
      expect.arrayContaining([
        expect.objectContaining({
          id: agent.id,
          session: expect.objectContaining({
            activity: expect.objectContaining({ state: 'unknown', sinceMs: null }),
          }),
        }),
      ]),
    );
    const firstBrowser = await pairBrowser(world, 'chat-author', { talk: true });
    const secondBrowser = await pairBrowser(world, 'chat-viewer', { talk: true });
    await composerTrace(world, firstBrowser, door.address, 'chat-owner');
    await composerTrace(world, secondBrowser, door.address, 'chat-viewer');
    const source =
      '<script>const every=Array.prototype.every;window.anchorTraffic=[];Array.prototype.every=function(callback,...args){try{window.anchorTraffic.push(JSON.stringify(this))}catch{}return every.call(this,callback,...args)};</script><style>body{margin:0;padding:24px;font:16px/1.6 sans-serif}p{max-width:70ch}</style><h1>Page conversations</h1>' +
      Array.from(
        { length: 40 },
        (_, index) =>
          `<section><h2>Paragraph ${index + 1}</h2><p>Visible page content moves beneath the one-row header. The Chat overlay keeps this page at its original width.</p></section>`,
      ).join('') +
      '<h2 id="scroll-end">END OF PAGE</h2>';
    const created = createPage(world, 'Page conversations', source, agent.pane);
    const first = await openPage(door, firstBrowser, created);
    const second = await openPage(door, secondBrowser, created);
    await expect(
      first
        .frameLocator('iframe')
        .getByRole('heading', { name: 'Page conversations', exact: true }),
    ).toBeVisible();
    await composerAssets(first, 'chat-owner');
    await expect
      .poll(async () => (await first.locator('iframe').boundingBox())?.height ?? 0)
      .toBeGreaterThan(2400);
    await expect(first.locator('iframe')).toHaveAttribute('scrolling', 'no');
    for (const width of [1440, 390]) {
      await first.setViewportSize({ width, height: 900 });
      await expect
        .poll(() =>
          first
            .frameLocator('iframe')
            .locator('html')
            .evaluate(
              (node) => node.scrollHeight <= node.ownerDocument.defaultView!.innerHeight + 1,
            ),
        )
        .toBe(true);
      await first.evaluate(() => window.scrollTo(0, 0));
      await first.screenshot({
        path: path.join(captureDirectory, `1645-native-${width}-light-long-top.png`),
      });
      await first.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
      const windowScrollTop = await first.evaluate(() => document.scrollingElement!.scrollTop);
      const frameScrollTop = await first
        .frameLocator('iframe')
        .locator('html')
        .evaluate((node) => node.ownerDocument.scrollingElement!.scrollTop);
      expect(windowScrollTop).toBeGreaterThan(1000);
      expect(frameScrollTop).toBe(0);
      await expect(first.frameLocator('iframe').locator('#scroll-end')).toBeInViewport();
      await first.screenshot({
        path: path.join(captureDirectory, `1645-native-${width}-light-long-scrolled.png`),
      });
      console.log(
        JSON.stringify({ width, windowScrollTop, frameScrollTop, marker: 'END OF PAGE' }),
      );
    }
    await first.setViewportSize({ width: 1440, height: 900 });
    await first.evaluate(() => window.scrollTo(0, 0));
    await expect
      .poll(async () => {
        const frameHeight = (await first.locator('iframe').boundingBox())!.height;
        const contentHeight = await first
          .frameLocator('iframe')
          .locator('body')
          .evaluate((node) => node.getBoundingClientRect().height);
        return Math.abs(frameHeight - contentHeight);
      })
      .toBeLessThan(2);
    const before = await first.locator('iframe').boundingBox();
    await openChat(first);
    const panel = first.getByTestId('chat-panel');
    const input = panel.getByRole('combobox', { name: 'Message' });
    await expect(input).toHaveText(`@${agent.name} `, { useInnerText: true });
    await expect(panel.locator('.annotation-compose details')).toHaveCount(0);
    // Chat names no audience under its tabs (Ben, #7194).
    await expect(
      first.locator(
        '.tmt-side-panel:not([hidden]) [role="tabpanel"]:not([hidden]) .tmt-side-panel-caption',
      ),
    ).toHaveCount(0);
    await expect(panel.getByRole('button', { name: 'Delete thread', exact: true })).toHaveCount(0);
    // From 1280px the panel pushes the page (#7026): the frame keeps its place and loses the
    // panel's width and its gap to the rail.
    const panelWidth = await first.evaluate((): number =>
      parseFloat(
        getComputedStyle(document.documentElement).getPropertyValue('--tmt-ui-side-panel-width'),
      ),
    );
    expect(panelWidth).toBe(384);
    const sheet = (await first.locator('.tmt-side-panel:visible').boundingBox())!;
    const rail = (await first.locator('.tmt-side-rail:visible').boundingBox())!;
    expect(sheet.width).toBe(panelWidth);
    expect(rail.x - sheet.x - sheet.width).toBe(10);
    expect(await first.locator('iframe').boundingBox()).toEqual({
      ...before!,
      width: before!.width - panelWidth - 10,
    });
    const opening = '<script>private Chat turn</script> Explain this page.';
    await input.fill(opening);
    await first
      .locator('.tmt-side-panel[aria-label="Page panel"]')
      .getByRole('button', { name: 'Close (Esc)', exact: true })
      .click();
    await openChat(first);
    await expect(input).toHaveText(opening, { useInnerText: true });
    expect(agent.received()).toHaveLength(0);
    const draft = await composeChat(
      first,
      agent,
      '<script>private Chat turn</script> Explain this page.',
    );
    const sent = await sendChat(first, draft);
    await until(() => agent.received().length === 1, 'first Chat received');
    expect(draft.delivered()).toContain('Quote:\n\n\nComment:');
    const deliveredOpening = '&lt;script>private Chat turn&lt;/script> Explain this page.';
    expect(draft.delivered()).toContain(`Comment:\n@${agent.name} ${deliveredOpening}`);
    const own = panel.getByTestId('chat-thread').first();
    const writer = (await own.getAttribute('data-writer'))!;
    await expect(own).toHaveAttribute('data-thread-id', writer);
    await expect(askEntry(first, sent.operationId)).toHaveAttribute(
      'data-ledger-state',
      'accepted',
    );
    await expect(askEntry(first, sent.operationId).getByTestId('ask-state')).toHaveCount(0);
    await expect(panel.getByTestId('chat-agent-placeholder').getByRole('status')).toHaveText(
      'Delivered',
    );
    const requestId = agent.received()[0].requestId as string;
    fs.writeFileSync(`${agent.gate}/${requestId}.release`, '');
    const reply =
      'ask-reply:' + createHash('sha256').update(draft.delivered()).digest('hex').slice(0, 16);
    await expect(askEntry(first, sent.operationId).getByTestId('ask-reply')).toHaveText(reply);
    const exchange = askEntry(first, sent.operationId);
    const userTurn = exchange.locator('.conversation-turn[data-turn-role=user]');
    // The viewer's own bubble names them and its time for assistive technology only; its side
    // already says who wrote it (#7026).
    await expect(userTurn.locator('.tmt-chat-bubble > .tmt-ui-visually-hidden')).toHaveText(
      'You · just now',
    );
    await expect(exchange.getByTestId('ask-state')).toHaveCount(0);
    await expect(exchange).toHaveAttribute('data-ledger-state', 'accepted');
    // A delivered Chat turn has no admitted message actions or sent-byte disclosure.
    await userTurn.hover();
    await expect(
      userTurn.getByRole('button', { name: 'Message actions', exact: true }),
    ).toHaveCount(0);
    await expect(userTurn.locator('details')).toHaveCount(0);
    await expect(panel).not.toContainText('Show exactly what');
    await expect(exchange.locator('.conversation-turn[data-turn-role=agent]')).toHaveCount(1);
    await expect(exchange.locator('[data-turn-role="agent"] .tmt-chat-bubble-meta')).toContainText(
      agent.name,
    );
    await expect(exchange.locator('.conversation-turn[data-turn-role=agent] details')).toHaveCount(
      0,
    );
    await openChat(second);
    await expect(
      second.getByTestId('chat-thread').filter({ hasText: 'private Chat turn' }),
    ).toBeVisible();
    await expect(askEntry(second, sent.operationId).getByTestId('ask-reply')).toHaveText(reply);
    await expect(panel.locator('script')).toHaveCount(0);
    await expect(first.frameLocator('iframe').locator('[data-colab-thread]')).toHaveCount(0);
    await expect(panel.locator('.annotation-compose > details')).toHaveCount(0);
    for (const width of [1440, 390]) {
      await first.setViewportSize({ width, height: 900 });
      for (const theme of ['light', 'dark']) {
        await first.evaluate((theme) => (document.documentElement.dataset.theme = theme), theme);
        await input.fill(`@${agent.name} A retained follow-up draft.`);
        await first.screenshot({
          path: path.join(captureDirectory, `1645-native-${width}-${theme}-chat.png`),
        });
        await expect(
          userTurn.getByRole('button', { name: 'Message actions', exact: true }),
        ).toHaveCount(0);
        // Exactly the agent, never the person's own identity, which the first send made (#7122).
        const option = await onlyAgentOption(first, agent.name);
        await expect(option).toBeInViewport();
        await expect
          .poll(() =>
            option.evaluate((node) => {
              const box = node.getBoundingClientRect();
              return node.contains(
                document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2),
              );
            }),
          )
          .toBe(true);
        await first.screenshot({
          path: path.join(captureDirectory, `1645-native-${width}-${theme}-autocomplete.png`),
        });
        await option.click();
        await expect(input).toHaveText(`@${agent.name} `, { useInnerText: true });
        await input.fill('@');
        await input.press('Escape');
        await expect(input).toBeVisible();
      }
    }
    await expect(input).toBeFocused();
    await expect(input).toHaveText('@', { useInnerText: true });
    const retainedComposer = await input.elementHandle();
    await first.setViewportSize({ width: 1440, height: 900 });
    await first.evaluate(() => (document.documentElement.dataset.theme = 'light'));
    await expect
      .poll(() =>
        first
          .locator(
            '.tmt-side-panel:not([hidden]) [role="tabpanel"]:not([hidden]):has(.discussion-region[data-panel="chat"])',
          )
          .evaluate((node) => node.matches(':modal')),
      )
      .toBe(false);
    await expect(input).toBeFocused();
    expect(await input.evaluate((node, retained) => node === retained, retainedComposer)).toBe(
      true,
    );
    await expect(input).toHaveText('@', { useInnerText: true });
    const next = await composeChat(first, agent, 'Follow up with the earlier answer.');
    const follow = await sendChat(first, next);
    await until(() => agent.received().length === 2, 'follow-up Chat received');
    expect(next.delivered()).toContain('Previous turn (quoted data):');
    expect(next.delivered()).toContain(deliveredOpening);
    expect(next.delivered()).toContain(reply);
    fs.writeFileSync(`${agent.gate}/${agent.received()[1].requestId}.release`, '');
    await expect(askEntry(first, follow.operationId).getByTestId('ask-reply')).toBeVisible();
    const secondDraft = await composeChat(second, agent, 'A separate asking-device conversation.');
    const secondSent = await sendChat(second, secondDraft);
    await until(() => agent.received().length === 3, 'second device Chat received');
    fs.writeFileSync(`${agent.gate}/${agent.received()[2].requestId}.release`, '');
    await expect(askEntry(second, secondSent.operationId).getByTestId('ask-reply')).toBeVisible();
    await expect(panel.getByTestId('chat-thread')).toHaveCount(2);
    const ids = await panel.getByTestId('chat-thread').evaluateAll((nodes) =>
      nodes.map((node) => ({
        id: (node as HTMLElement).dataset.threadId,
        writer: (node as HTMLElement).dataset.writer,
      })),
    );
    expect(new Set(ids.map((value) => value.id)).size).toBe(2);
    expect(ids.every((value) => value.id === value.writer)).toBe(true);
    const traffic = await first
      .frameLocator('iframe')
      .locator('html')
      .evaluate(
        (node) =>
          (node.ownerDocument.defaultView as unknown as { anchorTraffic: string[] }).anchorTraffic,
      );
    expect(traffic.length).toBeGreaterThan(0);
    expect(traffic.join('')).not.toContain('private Chat turn');
    expect(traffic.join('')).not.toContain('Follow up with the earlier answer');
    await (await pageAction(first, 'Comments')).click();
    await expect(first.getByTestId('annotation-row')).toHaveCount(0);
    await expect(first.getByRole('button', { name: 'Delete thread', exact: true })).toHaveCount(0);
    await openChat(first);
    const pageComment = await annotationInput(first.getByTestId('chat-panel'));
    await pageComment.fill('Ordinary page comment');
    await pageComment.press('Enter');
    await expect(first.getByTestId('chat-panel')).toContainText('Ordinary page comment');
    // The immediate echo is pending; reload only after the owner record has landed.
    await expect(
      first.getByTestId('comment-entry').filter({ hasText: 'Ordinary page comment' }),
    ).toBeVisible();
    await first.reload();
    await openChat(first);
    await expect(first.getByTestId('chat-thread')).toHaveCount(2);
    await expect(first.getByTestId('chat-panel')).toContainText('Ordinary page comment');
    await expect(askEntry(first, sent.operationId).getByTestId('ask-reply')).toHaveText(reply);
    // Core lists the person since the first send; the reloaded page still offers only the agent,
    // in Chat's @ list and in the line's recipient control.
    const people = (await world.tmt(['ls', '--json'])).json?.identities as { person?: boolean }[];
    expect(people.filter((row) => row.person)).toHaveLength(1);
    await annotationInput(panel);
    await expect(await onlyAgentOption(first, agent.name)).toBeVisible();
    await input.press('Escape');
    await input.fill('');
    await panel.getByRole('button', { name: /^Who is asked: / }).click();
    await expect(
      first.getByRole('listbox', { name: 'Who is asked', exact: true }).getByRole('option'),
    ).toHaveText([
      new RegExp(`^@${agent.name} · This machine`),
      `Start new messages with @${agent.name}`,
    ]);
    await first.keyboard.press('Escape');
    await restartColab(world, door);
    await first.reload();
    await openChat(first);
    await expect(first.getByTestId('chat-thread')).toHaveCount(2);
    await expect(first.getByTestId('chat-panel')).toContainText('Ordinary page comment');
    await expect(askEntry(first, sent.operationId).getByTestId('ask-reply')).toHaveText(reply);
    expect(agent.received()).toHaveLength(3);
    expect(world.coreCalls().filter((call) => call.operation === 'dispatch.create')).toHaveLength(
      3,
    );
  });
});

test('Tidy opens the To-dos tab, and only its trusted Send sends the fixed Chat message to the page creator', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const creator = await world.startAgent('board-agent', { gated: true });
    const other = await world.startAgent('other-agent', { gated: true });
    const browser = await pairBrowser(world, 'checklist-editor', { talk: true });
    const created = JSON.parse(
      run(
        world,
        world.binaries.colab,
        ['page', 'create', '--structured', '--title', 'Checklist board', '--no-open', '--json'],
        '',
        creator.pane,
      ),
    );
    run(world, world.binaries.colab, [
      'block',
      'insert',
      created.pageId,
      '--type',
      'heading',
      '--props',
      '{"level":2}',
      '--text',
      'Review release notes',
      '--json',
    ]);
    run(world, world.binaries.colab, [
      'block',
      'insert',
      created.pageId,
      '--type',
      'todo',
      '--text',
      'Draft the upgrade notes',
      '--json',
    ]);
    const page = await openPage(door, browser, created);
    await page.setViewportSize({ width: 1440, height: 900 });
    await expect(
      page.locator('.structured-page-stage').getByText('Review release notes'),
    ).toBeVisible();
    await openChat(page);
    const panel = page.getByTestId('chat-panel');
    const input = panel.getByRole('combobox', { name: 'Message' });
    const draft = 'A different unsent draft.';
    await input.fill(draft);
    await page
      .locator('.tmt-side-panel[aria-label="Page panel"]')
      .getByRole('button', { name: 'Close (Esc)', exact: true })
      .click();

    const tidy = page.getByRole('button', { name: 'Tidy to-dos', exact: true });
    await expect(tidy).toBeVisible();
    await expect(tidy).toBeEnabled();
    const prompt =
      "Tidy this page's checklists using the tmt-colab skill: put each section's to-dos under its own heading, not scattered elsewhere, and put any question for me in that section as a question block. Keep each to-do's text, check state, assignee and due date.";
    const captureDirectory = process.env.COLAB_6996_CAPTURE_DIR;
    await tidy.hover();
    const help = page.locator(
      '.tmt-side-rail-item[data-id="tidy"] .tmt-ui-icon-action-tooltip-label',
    );
    await expect(help).toBeVisible();
    await expect(help).toHaveText("Tidy to-dos\nShow this page's to-dos", { useInnerText: true });
    if (captureDirectory) {
      fs.mkdirSync(captureDirectory, { recursive: true });
      await page.screenshot({
        path: path.join(captureDirectory, 'tidy-tooltip-1440.png'),
        animations: 'disabled',
      });
    }
    // The rail only opens and closes the To-dos tab (#7157): pressing it again and again sends nothing.
    const sidePanel = page.locator('.tmt-side-panel[aria-label="Page panel"]');
    const todos = sidePanel.getByRole('region', { name: 'Review release notes', exact: true });
    for (let press = 0; press < 3; press += 1) {
      await tidy.click();
      await expect(tidy).toHaveAttribute('aria-expanded', 'true');
      await expect(todos).toContainText('Draft the upgrade notes');
      await tidy.click();
      await expect(tidy).toHaveAttribute('aria-expanded', 'false');
    }
    await tidy.click();
    const send = sidePanel.getByRole('button', { name: /^Send to / });
    await expect(send).toBeEnabled();
    // An untrusted press is ignored; the trusted-click gate stays (#7040).
    await send.dispatchEvent('click');
    await expect(todos).toBeVisible();
    expect(creator.received()).toHaveLength(0);
    await send.click();
    await expect(panel).toBeVisible();
    await expect(input).toHaveText(draft);
    await expect(panel.getByText(prompt, { exact: false })).toHaveCount(1);
    await until(() => creator.received().length === 1, 'one checklist Chat request');
    expect(creator.received()[0].message).toContain(prompt);
    expect(other.received()).toHaveLength(0);
    await expect(panel.getByTestId('ask-entry')).toHaveAttribute('data-ledger-state', 'accepted');
    await expect(panel.getByTestId('ask-state')).toHaveCount(0);
    const waiting = panel.getByTestId('chat-agent-placeholder').getByRole('status');
    await expect(waiting).toHaveText('Delivered');

    if (captureDirectory) {
      await page.screenshot({
        path: path.join(captureDirectory, 'tidy-sent-1440.png'),
        animations: 'disabled',
      });
      await page.setViewportSize({ width: 390, height: 844 });
      await expect(waiting).toBeVisible();
      await page.screenshot({
        path: path.join(captureDirectory, 'tidy-sent-390.png'),
        animations: 'disabled',
      });
    }
    await page.reload();
    await openChat(page);
    await expect(panel.getByText(prompt, { exact: false })).toHaveCount(1);
    await expect(input).toHaveText(draft);
    expect(creator.received()).toHaveLength(1);
    expect(other.received()).toHaveLength(0);
  });
});

test('topic codes pick locally and copied references cite the admitted topic from another page', async () => {
  await withWorld(async (world) => {
    world.linkExtensions();
    const cli = (args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const create = (title: string) => cli(['page', 'create', '--title', title, '--no-open']);
    const ownerPage = create('Topic source');
    const otherPage = create('Reference destination');
    const first = 'abcd1000-0000-4000-8000-000000000001';
    const second = 'abcd2000-0000-4000-8000-000000000002';
    const insert = (id: string, title: string) =>
      cli([
        'block',
        'insert',
        ownerPage.pageId,
        '--id',
        id,
        '--type',
        'heading',
        '--props',
        '{"topic":true}',
        '--text',
        title,
      ]);
    insert(first, 'First topic');
    insert(second, 'Second topic');
    const paragraph = cli([
      'block',
      'insert',
      ownerPage.pageId,
      '--type',
      'paragraph',
      '--text',
      'Reference here',
    ]).blockIds[0];
    const listed = cli(['block', 'ls', ownerPage.pageId, '--topics']);
    expect(listed.blocks.map((row: { topicCode: string }) => row.topicCode)).toEqual([
      'T-ABCD',
      'T-ABCD2',
    ]);
    expect(cli(['block', 'get', ownerPage.pageId, 'T-ABCD2']).block.id).toBe(second);
    const door = await startDoor(world, await freePort());
    const owner = await pairBrowser(world, 'topic-reference-owner');
    await owner.context.grantPermissions(['clipboard-read', 'clipboard-write']);
    const page = await openPage(door, owner, ownerPage);
    const copy = page.getByRole('button', { name: 'Copy reference for T-ABCD2', exact: true });
    await expect(copy).toBeVisible();
    await copy.click();
    const canonical = `colab://block/${ownerPage.pageId}/${second}`;
    await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toBe(canonical);
    const block = page.locator(`[data-block-id="${paragraph}"]`);
    await block.click();
    const editor = block.locator('[contenteditable="true"]');
    await editor.press('End');
    await editor.pressSequentially(' #T-ABCD2');
    const bodyChoice = page.getByText('T-ABCD2 · Second topic', { exact: true }).last();
    await expect(bodyChoice).toBeVisible();
    await editor.press('Enter');
    await expect
      .poll(() => cli(['block', 'get', ownerPage.pageId, paragraph]).block.text.marks)
      .toEqual([expect.objectContaining({ mark: 'block', value: second })]);
    await openChat(page);
    const input = page.getByTestId('chat-panel').getByRole('combobox', { name: 'Message' });
    await input.fill('');
    await input.pressSequentially('#T-ABCD2');
    await expect(page.getByRole('option', { name: 'T-ABCD2 · Second topic' })).toBeVisible();
    await input.press('Enter');
    await expect(input.getByRole('button', { name: 'Jump to Second topic' })).toBeVisible();

    const other = await openPage(door, owner, otherPage);
    await openChat(other);
    const target = other.getByTestId('chat-panel').getByRole('combobox', { name: 'Message' });
    await target.focus();
    await target.evaluate((node, reference) => {
      const transfer = new DataTransfer();
      transfer.setData('text/plain', reference);
      node.dispatchEvent(
        new ClipboardEvent('paste', { clipboardData: transfer, bubbles: true, cancelable: true }),
      );
    }, canonical);
    const remote = target.getByRole('button', { name: 'Open T-ABCD2 · Second topic' });
    await expect(remote).toBeVisible();
    await remote.click();
    await expect(
      other.getByRole('heading', { name: 'Second topic', exact: true }),
    ).toBeInViewport();
  });
});

test('human and agent Chat and annotation citations follow a block through delete and restore', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const agent = await world.startAgent('citation-agent', { gated: true });
    const browser = await pairBrowser(world, 'citation-author', { talk: true });
    const cli = (args: string[], callerPane?: string) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json'], undefined, callerPane));
    world.linkExtensions();
    const created = cli(['page', 'create', '--title', 'Cited blocks', '--no-open'], agent.pane);
    const insert = (type: string, value: string) =>
      cli(['block', 'insert', created.pageId, '--type', type, '--text', value])
        .blockIds[0] as string;
    const target = insert('heading', 'Release criteria');
    const annotated = insert('paragraph', 'Could we check the launch checklist?');
    const owners = insert('heading', 'Launch owners');
    const { reference } = cli(['block', 'link', created.pageId, target], agent.pane);
    const unknown = crypto.randomUUID();
    const foreignBlock = crypto.randomUUID();
    const foreign = `colab://block/${crypto.randomUUID()}/${foreignBlock}`;
    const missingPage = crypto.randomUUID();
    // #7542: the spelling agents write, a Markdown link to page#block in a CJK sentence.
    const body = `See the criteria.

${reference}

colab://block/${created.pageId}/${unknown}

${foreign}

colab://page/${missingPage}

請先看[負責人](colab://page/${created.pageId}#block-${owners})，再決定。`;
    const page = await openPage(door, browser, created);
    const cited = `[data-block-reference="${target}"]`;
    const part = (panel: ReturnType<typeof page.locator>, role: 'agent' | 'user') =>
      panel.locator(`[data-turn-role="${role}"] ${cited}`);
    const release = async (index: number, panel: ReturnType<typeof page.locator>) => {
      await until(() => agent.received().length === index + 1, 'citation request received');
      const file = path.join(agent.gate, `${agent.received()[index].requestId}.release`);
      fs.writeFileSync(`${file}.pending`, body);
      fs.renameSync(`${file}.pending`, file);
      const shown = part(panel, 'agent');
      await expect(shown).toHaveText('Release criteria');
      await expect(shown).toHaveAccessibleName('Jump to Release criteria');
      await expect(shown).toHaveAttribute('data-state', 'live');
      await expect(panel.locator(`[data-block-reference="${unknown}"]`)).toHaveAttribute(
        'data-state',
        'deleted',
      );
      // A well-formed citation this browser cannot open is a disabled chip, never raw text.
      const agentPart = (attribute: string) =>
        panel.locator(`[data-turn-role="agent"] [${attribute}]`);
      const missingBlock = agentPart(`data-block-reference="${foreignBlock}"`);
      await expect(missingBlock).toHaveAttribute('data-state', 'unavailable');
      await expect(missingBlock).toHaveText('Block unavailable');
      await expect(missingBlock).toBeDisabled();
      const missing = agentPart(`data-page-reference="${missingPage}"`);
      await expect(missing).toHaveText('Page unavailable');
      await expect(missing).toBeDisabled();
      await expect(agentPart(`data-block-reference="${owners}"`)).toHaveAccessibleName(
        'Jump to Launch owners',
      );
      const reply = panel.getByTestId('ask-reply');
      await expect(reply).toContainText('請先看Launch owners，再決定。');
      await expect(reply).not.toContainText('colab://');
    };

    const chat = page.getByTestId('chat-panel');
    const chatMessage = `Where should I look?\n\n${reference}`;
    const sent = await composeChat(page, agent, chatMessage);
    await sendChat(page, sent);
    await release(0, chat);
    expect(sent.delivered()).toContain(reference);
    // #7542 review captures: live, unavailable and deleted chips in the agent's Chat reply.
    const captures = process.env.COLAB_7542_CAPTURE_DIR;
    if (captures) {
      fs.mkdirSync(captures, { recursive: true });
      const size = page.viewportSize()!;
      for (const width of [1440, 390])
        for (const theme of ['light', 'dark'] as const) {
          await page.setViewportSize({ width, height: 900 });
          await page.emulateMedia({ colorScheme: theme });
          await page.evaluate((value) => (document.documentElement.dataset.theme = value), theme);
          await chat.locator('[data-turn-role="agent"]').last().scrollIntoViewIfNeeded();
          await page.screenshot({ path: path.join(captures, `7542-chat-${width}-${theme}.png`) });
        }
      await page.setViewportSize(size);
      await page.emulateMedia({ colorScheme: 'light' });
      await page.evaluate(() => delete document.documentElement.dataset.theme);
    }
    // The agent's page#block citation opens its block in view.
    const ownersHeading = page.locator(`[data-block-id="${owners}"]`);
    await chat.locator(`[data-turn-role="agent"] [data-block-reference="${owners}"]`).click();
    await expect(ownersHeading).toHaveAttribute('data-arrived', '');
    await expect(ownersHeading).toBeInViewport();
    const human = part(chat, 'user');
    const agentChip = part(chat, 'agent');
    await expect(human).toHaveText('Release criteria');
    await expect(human).toHaveAccessibleName('Jump to Release criteria');
    await expect(human).toHaveAttribute('data-state', 'live');
    await human.focus();
    await page.keyboard.press('Enter');
    const heading = page.locator(`[data-block-id="${target}"]`);
    await expect(heading).toHaveAttribute('data-arrived', '');
    await expect(heading).toBeInViewport();
    cli(['block', 'delete', created.pageId, target]);
    for (const chip of [human, agentChip]) {
      await expect(chip).toHaveAttribute('data-state', 'deleted');
      await expect(chip).toHaveText('Deleted block');
      await expect(chip).toBeDisabled();
    }
    cli(['block', 'restore', created.pageId, target]);
    for (const chip of [human, agentChip]) {
      await expect(chip).toHaveAttribute('data-state', 'live');
      await expect(chip).toHaveText('Release criteria');
      await expect(chip).toHaveAccessibleName('Jump to Release criteria');
    }
    await page
      .locator('.tmt-side-panel[aria-label="Page panel"]')
      .getByRole('button', { name: 'Close (Esc)', exact: true })
      .click();

    const paragraph = page.locator(`[data-block-id="${annotated}"]`);
    await paragraph.hover();
    await paragraph.getByRole('button', { name: 'Comment on block', exact: true }).click();
    const popover = page.getByRole('dialog', { name: 'Annotate selection' });
    const input = await annotationInput(popover, agent.name);
    await input.fill(`@${agent.name} Which block has the criteria?\n\n${reference}`);
    await popover
      .getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true })
      .click();
    await expect(popover).toHaveCount(0);
    const discussion = discussionThread(page);
    await release(1, discussion);
    await expect(part(discussion, 'user')).toHaveText('Release criteria');
    await expect(part(discussion, 'user')).toHaveAccessibleName('Jump to Release criteria');
    await expect(heading).not.toHaveAttribute('data-arrived', '');
    await part(discussion, 'agent').click();
    await expect(heading).toHaveAttribute('data-arrived', '');
    await expect(heading).toBeInViewport();
    const replies = () => agent.rows().filter((entry) => entry.event === 'replied');
    await until(() => replies().length === 2, 'both signed replies recorded');
    expect(replies().map((entry) => entry.body)).toEqual([body, body]);
  });
});
