import { expect, test } from '@playwright/test';
import { mkdirSync } from 'node:fs';
import { pairBrowser, startDoor } from './harness/browser.js';
import {
  annotationInput,
  createPage,
  freePort,
  openChat,
  openPage,
  recipientLine,
  run,
} from './harness/ask.js';
import { until } from './harness/process.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

test.afterEach(disposeActiveWorlds);
test('visible mentions fan out one recorded Chat turn to live and offline saved agents without replay', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const alpha = await world.startAgent('mention-alpha');
    const beta = await world.startAgent('mention-beta');
    const offline = await world.startAgent('mention-offline');
    const created = createPage(
      world,
      'Mention routing',
      '<h1>Mention routing</h1><p>Review this shared page with the creator or an offline saved agent.</p><h2>Delivery checks</h2><ul><li>One comment, several recipients.</li><li>Offline agents retain inbox delivery.</li></ul>',
      alpha.pane,
    );
    world.tmux(['kill-pane', '-t', offline.pane]);
    const browser = await pairBrowser(world, 'mention-author', { talk: true });
    const page = await openPage(door, browser, created);
    await openChat(page);
    const panel = page.getByTestId('chat-panel');
    const input = panel.getByRole('combobox', { name: 'Message', exact: true });
    await expect(input).toHaveText(`@${alpha.name} `, { useInnerText: true });
    const captures = process.env.COLAB_MENTION_NATIVE_CAPTURE_DIR;
    async function capture(state: 'online' | 'offline') {
      if (!captures) return;
      mkdirSync(captures, { recursive: true });
      const chip = input.locator('.agent-chip');
      await expect(chip).toHaveAttribute('data-state', state);
      // Presence alone is not working activity. Idle composer mentions show the name.
      await expect(chip).not.toHaveAttribute('data-activity', 'working');
      await expect(chip.locator('.agent-chip-icon')).toHaveCount(0);
      await expect(chip.locator('.agent-chip-name')).toBeVisible();
      await expect(chip).toHaveCSS('border-radius', '10px');
      await expect(chip).toHaveCSS('border-top-width', '1px');
      for (const width of [1440, 390]) {
        await page.setViewportSize({ width, height: 844 });
        for (const theme of ['light', 'dark']) {
          await page.evaluate((theme) => (document.documentElement.dataset.theme = theme), theme);
          await expect(chip).toBeInViewport();
          await page.screenshot({ path: `${captures}/native-${width}-${theme}-${state}.png` });
        }
      }
    }
    await capture('online');
    await input.getByRole('button', { name: /^Remove mention:/ }).press('Enter');
    await expect(input.locator('.agent-chip')).toHaveCount(0);
    await expect(input).toHaveText(' ', { useInnerText: true });
    expect(world.coreCalls().filter((call) => call.operation === 'dispatch.create')).toHaveLength(
      0,
    );
    await input.fill(
      `@${alpha.name} @${beta.name} @${alpha.name} @${offline.name} <script>Keep exact bytes.</script>`,
    );
    await expect(recipientLine(panel)).toHaveText(
      `Send to ${alpha.name}, ${beta.name}, ${offline.name} (offline) · Enter to send`,
    );
    await input.press('Enter');
    await until(
      () => alpha.received().length === 1 && beta.received().length === 1,
      'one actual delivery to each live agent',
    );
    const entries = panel.getByTestId('ask-entry');
    await expect(entries).toHaveCount(3);
    await expect(panel.getByTestId('comment-entry')).toHaveCount(1);
    const ids = await entries.evaluateAll((nodes) =>
      nodes.map((node) => (node as HTMLElement).dataset.operationId),
    );
    expect(new Set(ids).size).toBe(3);
    await expect(panel.getByTestId('ask-reply')).toHaveCount(2);
    // The Sends are dispatched one after another and only the live agents' deliveries were awaited
    // above: wait until all three are accepted and dispatched, so the offline inbox read below
    // asserts durable state and not whether the last dispatch had landed yet.
    await expect(panel.locator('[data-testid=ask-entry][data-ledger-state=accepted]')).toHaveCount(
      3,
    );
    expect(world.coreCalls().filter((call) => call.operation === 'dispatch.create')).toHaveLength(
      3,
    );
    const pending = JSON.parse(
      run(world, world.binaries.tmt, ['inbox', '--identity', offline.id, '--json']),
    ) as { items: { requestId: string; preview: string; remoteDevice: string }[] };
    expect(pending.items).toHaveLength(1);
    expect(pending.items[0].requestId).toMatch(/^req_[0-9a-f-]+$/);
    const item = pending.items[0];
    expect(item.remoteDevice).toBe('mention-author');
    const { exchange } = JSON.parse(
      run(world, world.binaries.tmt, [
        'x',
        'show',
        item.requestId,
        '--incoming',
        '--identity',
        offline.id,
        '--json',
      ]),
    ) as { exchange: { remoteDevice: string; prompt: { message: string } } };
    expect(exchange.remoteDevice).toBe('mention-author');
    expect(exchange.prompt.message).toContain('<script>Keep exact bytes.</script>');
    expect(exchange.prompt.message).not.toContain('[remote: mention-author]');
    expect(item.preview).toBe([...exchange.prompt.message].slice(0, 160).join(''));
    for (const agent of [alpha, beta]) {
      expect(agent.received()[0].message).toContain('[remote: mention-author]\n');
      expect(agent.received()[0].message).toContain('&lt;script>Keep exact bytes.&lt;/script>');
    }
    await page.reload();
    await openChat(page);
    await expect(page.getByTestId('ask-entry')).toHaveCount(3);
    await expect(page.getByTestId('comment-entry')).toHaveCount(1);
    expect(alpha.received()).toHaveLength(1);
    expect(beta.received()).toHaveLength(1);
    expect(world.coreCalls().filter((call) => call.operation === 'dispatch.create')).toHaveLength(
      3,
    );
    // The default mention is there from the page's record; fill only after its chip is.
    const plain = await annotationInput(panel, alpha.name);
    if (captures) {
      await plain.fill('');
      await plain.pressSequentially(`@${offline.name}`);
      await expect(page.getByRole('listbox')).toBeVisible();
      await plain.press('Enter');
      await capture('offline');
    }
    await plain.fill('@missing This is a comment.');
    await expect(recipientLine(panel)).toHaveText(
      'Comment only · No agent named @missing. This posts as a comment.',
    );
    await plain.press('Enter');
    await expect(page.getByTestId('comment-entry')).toHaveCount(2);
    expect(world.coreCalls().filter((call) => call.operation === 'dispatch.create')).toHaveLength(
      3,
    );
    expect(alpha.received()).toHaveLength(1);
    expect(beta.received()).toHaveLength(1);
  });
});
