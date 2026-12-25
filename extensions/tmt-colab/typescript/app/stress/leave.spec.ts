import { expect, test } from '@playwright/test';
import { pairBrowser, startDoor } from '../acceptance/harness/browser.js';
import { freePort, run } from '../acceptance/harness/ask.js';
import { disposeActiveWorlds, withWorld } from '../acceptance/harness/with-world.js';

test.skip(!process.env.COLAB_LEAVE, 'Set COLAB_LEAVE');
test.afterEach(disposeActiveWorlds);

/** QA-061 on the released files: every way out of a page whose text the browser cannot store. */
test('each way out asks once, stay keeps the text', async () => {
  test.setTimeout(170_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'leave-ways');
    const cli = (...args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const wrong: string[] = [];
    const notes = cli('page', 'create', '--title', 'Notes', '--structured', '--no-open');
    cli('block', 'insert', notes.pageId, '--type', 'paragraph', '--text', 'Notes');
    for (const way of ['tab', 'close', 'back', 'plus', 'stored-tab'] as const) {
      const plan = cli('page', 'create', '--title', `Plan ${way}`, '--structured', '--no-open');
      const id = cli('block', 'insert', plan.pageId, '--type', 'paragraph', '--text', 'Plan')
        .blockIds[0];
      const page = await browser.context.newPage();
      await page.setViewportSize({ width: 1440, height: 900 });
      await page.goto(new URL(notes.path, `${door.address}/`).href);
      await expect(page.locator('[data-block-id]').first()).toBeVisible();
      const address = new URL(plan.path, `${door.address}/`);
      address.searchParams.set('tabs', `-,${notes.pageId}`);
      await page.goto(address.href);
      const block = page.locator(`[data-block-id="${id}"]`);
      const tab = (of: string) => page.locator(`[data-document-tab="${of}"]`);
      await expect(tab(notes.pageId)).toBeVisible();
      if (way !== 'stored-tab')
        await page.evaluate(() => {
          const locks = navigator.locks;
          const request = locks.request.bind(locks);
          Object.defineProperty(locks, 'request', {
            value: (name: string, callback: LockGrantedCallback<unknown>) =>
              name.startsWith('block-drafts:')
                ? Promise.reject(new Error('storage refused'))
                : request(name, callback),
          });
        });
      const asked: string[] = [];
      let stay = true;
      page.on('dialog', async (dialog) => {
        asked.push(`${dialog.type()}: ${dialog.message()}`);
        await (stay ? dialog.dismiss() : dialog.accept());
      });
      const go = async () => {
        if (way === 'tab' || way === 'stored-tab') await tab(notes.pageId).click();
        else if (way === 'close') {
          await tab(plan.pageId).hover();
          await page
            .getByRole('button', { name: new RegExp(`^Close .*Plan ${way}`) })
            .first()
            .click();
        } else if (way === 'plus')
          await page
            .getByRole('button', { name: /new tab|open.*(page|tab)|^\+$/i })
            .filter({ visible: true })
            .first()
            .click();
        else await page.evaluate(() => history.back());
      };
      try {
        await block.click();
        await block.locator('[contenteditable="true"]').press('End');
        await page.keyboard.type(' Friday');
        await go();
        await page.waitForTimeout(1500);
        const kept = (await block.count()) ? await block.innerText({ timeout: 1000 }) : '(left)';
        console.log(
          `leave ${way}: stay: asked ${JSON.stringify(asked)}; the page shows ${kept.trim()}; ${page.url().split('/').pop()?.slice(0, 40)}`,
        );
        if (way === 'stored-tab') {
          if (asked.length || kept !== '(left)') wrong.push(`${way}: asked ${asked.length}`);
        } else if (asked.length > 1) wrong.push(`${way}: asked ${asked.length} times`);
        else if (asked.length === 1 && !kept.includes('Friday'))
          wrong.push(`${way}: the text is gone after stay`);
        else if (!asked.length && kept === '(left)') wrong.push(`${way}: left without a question`);
        if (asked.length === 1) {
          stay = false;
          await go();
          await page.waitForTimeout(1500);
          const left = (await block.count()) === 0;
          console.log(`leave ${way}: leave: asked ${asked.length} in all, left ${left}`);
          if (Number(asked.length) !== 2 || !left)
            wrong.push(`${way}: leave asked ${asked.length - 1}, left ${left}`);
        }
      } catch (error) {
        wrong.push(`${way}: not run: ${String(error).slice(0, 200)}`);
      }
      stay = false;
      await page.close();
    }
    expect(wrong).toEqual([]);
  });
});
