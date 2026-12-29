import { expect, test } from '@playwright/test';
import { text } from '../src/strings.js';
import { commentsClose, commentsRegion, discussionThread } from '../test/comments-region.js';
import { backToComments } from '../test/comments-region.js';
import { commentsAction, commentsStatus, selectThread, sidePanelAtRest } from '../test/page-actions.js';
import { pairBrowser, startDoor } from './harness/browser.js';
import { annotationInput, createPage, freePort, openPage, selectInRenderer } from './harness/ask.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
test.afterEach(disposeActiveWorlds);
const ROUNDS = Number(process.env.ROUNDS ?? 5);
const SLOW = Number(process.env.SLOW ?? 1);
for (const kind of (process.env.SLOW === '1' ? ['reopened'] : ['long-move', 'long-move-rest']))
  test(`press a marker after closing: ${kind}`, async () => {
    test.setTimeout(900_000);
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const agent = await world.startAgent('marker-agent');
      const a = await pairBrowser(world, 'marker-author', { talk: true });
      const paragraphs = Array.from({ length: 40 }, (_, i) => `<section><h2>Paragraph ${i + 1}</h2><p>Words of the page.</p></section>`).join('');
      const created = createPage(world, 'Marker', `<style>body{margin:0;padding:24px 48px 24px 24px;font:16px/1.6 sans-serif}</style><h1>Marker</h1><p id="quote">An exact quote for review.</p>${paragraphs}`, agent.pane);
      let seen: string[] = [];
      a.context.on('console', (m) => { if (/^PROBE/.test(m.text())) seen.push(m.text().slice(6, 1600)); });
      await a.context.addInitScript(() => {
        const say = (what: string) => console.log(`PROBE ${Math.round(performance.timeOrigin + performance.now()) % 1000000} ${self === top ? 'page' : 'frame'} ${what}`);
        for (const type of ['pointerdown', 'pointerup', 'click', 'focusin'])
          document.addEventListener(type, (e) => { const t = e.target as Element; say(`${type} ${t.tagName} ${t.getAttribute('aria-label') ?? ''} ${t.closest('[data-colab-thread]') ? 'MARKER' : ''} ${e.isTrusted}`);
          if (type === 'pointerdown' && self === top) { const p = e as PointerEvent; say(`AT ${p.clientX},${p.clientY} ` + document.elementsFromPoint(p.clientX, p.clientY).slice(0, 7).map((n) => { const b = n.getBoundingClientRect(); return `${n.tagName}.${String(n.getAttribute('class')).slice(0, 60)}[${Math.round(b.x)},${Math.round(b.y)},${Math.round(b.width)}x${Math.round(b.height)}]`; }).join(' < ') + ' HTML ' + t.outerHTML.slice(0, 200) + ' IN ' + (t.parentElement?.outerHTML.slice(0, 200) ?? '')); }
        }, true);
        if (self === top) {
          let last = '';
          new MutationObserver(() => {
            const p = document.querySelector('.tmt-side-panel:not([hidden])');
            const now = JSON.stringify([location.hash.slice(0, 40), !!p, p?.getAttribute('class'), document.querySelector('[data-testid=comments-panel]')?.getAttribute('data-view'), !!document.querySelector('[data-testid=comment-thread]'), document.querySelectorAll('iframe').length]);
            if (now !== last) { last = now; say(`look ${now}`); }
          }).observe(document, { subtree: true, childList: true, attributes: true });
        }
      });
      const page = await openPage(door, a, created);
      await page.setViewportSize({ width: 1440, height: 900 });
      await selectInRenderer(page, '#quote');
      await page.getByTestId('selection-ask').click();
      const compose = page.locator('.annotation-new');
      const input = await annotationInput(compose, agent.name);
      await input.fill(`@${agent.name} Please explain this.`);
      await compose.getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true }).click();
      const t1 = discussionThread(page);
      await expect(t1.getByTestId('ask-reply')).toHaveCount(1, { timeout: 30_000 });
      const marker = page.frameLocator('iframe').locator('[data-colab-thread]');
      await expect(marker).toHaveCount(1);
      if (SLOW > 1) { const cdp = await a.context.newCDPSession(page); await cdp.send('Emulation.setCPUThrottlingRate', { rate: SLOW }); }
      const threadId = (await t1.getAttribute('data-thread-id'))!;
      let lost = 0;
      for (let round = 1; round <= ROUNDS; round++) {
        if (await backToComments(page).isVisible()) await backToComments(page).click();
        await expect(commentsStatus(page)).toHaveAccessibleName(/^Comments \(\d+\)/);
        if (!(await commentsRegion(page).isVisible())) await (await commentsAction(page)).click();
        await sidePanelAtRest(page);
        await selectThread(page, threadId);
        await commentsRegion(page).getByRole('button', { name: text.threadResolve, exact: true }).click();
        const reopen = commentsRegion(page).getByRole('button', { name: text.threadReopen, exact: true });
        if (round === 1) {
          await reopen.waitFor({ timeout: 10_000 }).catch(async () => console.log(`NOREOPEN ${(await commentsRegion(page).innerText()).slice(0, 1500)}`));
        }
        await reopen.click({ timeout: 15_000 }).catch(async (e) => { console.log(`NOREOPEN round ${round}\n${seen.slice(-14).join('\n')}\nPANEL ${(await commentsRegion(page).innerText()).slice(0, 600)}`); throw e; });
        if (kind === 'reopened-seen') await expect(marker).toHaveCount(1);
        seen = [];
        if (kind.startsWith('long')) await page.evaluate(() => { for (const n of [document.documentElement, ...document.querySelectorAll<HTMLElement>('.tmt-side-panel')]) n.style.setProperty('--tmt-ui-motion-base', '1500ms'); });
        await commentsClose(page, 'discussion').click();
        if (kind === 'long-move-rest') await sidePanelAtRest(page);
        await marker.click({ timeout: 15_000 });
        try {
          await expect(t1).toBeVisible();
        } catch {
          lost++;
          const box = await marker.boundingBox();
          console.log(`LOST ${kind} round ${round} marker ${JSON.stringify(box)}\n${seen.join('\n')}`);
          await sidePanelAtRest(page); await marker.click();
          await expect(t1).toBeVisible();
          console.log(`second press opened it`);
        }
        await page.waitForTimeout((round * 37) % 400);
      }
      console.log(`TOTAL ${kind} ${lost} of ${ROUNDS} lost`);
      expect(lost).toBe(0);
    });
  });
