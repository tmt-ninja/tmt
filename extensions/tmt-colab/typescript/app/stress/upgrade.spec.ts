import { execFile } from 'node:child_process';
import { copyFileSync, existsSync, renameSync } from 'node:fs';
import path from 'node:path';
import { promisify } from 'node:util';
import { expect, test, type Page } from '@playwright/test';
import {
  pairBrowser,
  restartColab,
  restartRemote,
  startDoor,
} from '../acceptance/harness/browser.js';
import {
  annotationInput,
  composerText,
  expectLive,
  expectReconnecting,
  freePort,
  openChat,
  openPage,
  run,
} from '../acceptance/harness/ask.js';
import { disposeActiveWorlds, withWorld } from '../acceptance/harness/with-world.js';

/** TMT_ACCEPTANCE_BIN_DIR is a throw-away folder with the old files; COLAB_NEXT holds the new ones. */
const next = process.env.COLAB_NEXT;
test.skip(!next, 'Set COLAB_NEXT to the folder of the new release');
test.afterEach(disposeActiveWorlds);

// Both files must contain #9037 (.759): an older page with 50 changes ends at the first new Colab.
for (const changes of [20, 55])
  test(`open pages with ${changes} changes live through the new core, the new Colab and the new Remote`, async () => {
    test.setTimeout(280_000);
    await withWorld(async (world) => {
      const live = path.dirname(world.binaries.colab);
      const put = (...names: string[]) => {
        for (const name of names) {
          if (!existsSync(`${next}/${name}`)) throw new Error(`no ${name}`);
          copyFileSync(`${next}/${name}`, `${live}/${name}.new`);
          renameSync(`${live}/${name}.new`, `${live}/${name}`);
          console.log(`now ${run(world, `${live}/${name}`, ['--version']).trim()}`);
        }
      };
      for (const name of ['tmt', 'tmt-remote', 'tmt-colab'])
        console.log(`old ${run(world, `${live}/${name}`, ['--version']).trim()}`);
      const door = await startDoor(world, await freePort());
      if (process.env.COLAB_STORE) {
        // As on the owner's Mac: the page store is on, turned on with the files that run now.
        await restartColab(world, door, async () => {
          run(world, world.binaries.colab, ['settings', 'page-store', 'on', '--json']);
        });
        const { pageStore } = JSON.parse(run(world, world.binaries.colab, ['settings', '--json']));
        expect(pageStore.state).toBe('on');
        console.log('ok   the page store is on');
      }
      const address = door.address;
      const browser = await pairBrowser(world, 'the-mac', { talk: true });
      const colab = (args: string[], input?: string) =>
        JSON.parse(run(world, world.binaries.colab, [...args, '--json'], input));
      const made = ['One', 'Two', 'Three', 'Four'].map((title) =>
        colab(['page', 'create', '--title', title, '--no-open']),
      );
      const created = made[0];
      const [typed, quoted] = [crypto.randomUUID(), crypto.randomUUID()];
      const insert = (id: string, text: string, page = created.pageId) =>
        colab(
          ['block', 'batch', page, '--file', '-'],
          JSON.stringify([{ op: 'insert', type: 'paragraph', id, text }]),
        );
      insert(typed, 'start');
      insert(quoted, 'Quote this');
      for (const [n, one] of made.slice(1).entries())
        insert(crypto.randomUUID(), `Body ${n + 2}`, one.pageId);

      const writer = await openPage(door, browser, created);
      const reader = await openPage(door, browser, created);
      const open = [writer, reader];
      const moves: string[] = [];
      for (const page of open) {
        await expectLive(page);
        page.on('framenavigated', (frame) => {
          if (frame === page.mainFrame()) moves.push(frame.url());
        });
      }
      // A tab opened before the upgrade, which goes to other pages after each step (.778 with an older Remote).
      const walker = await browser.context.newPage();
      await walker.setViewportSize({ width: 1440, height: 900 });
      const walk = new URL(created.path, `${door.address}/`);
      walk.searchParams.set('tabs', ['-', ...made.slice(1).map((one) => one.pageId)].join(','));
      await walker.goto(walk.href);
      await expectLive(walker);
      const wrong: string[] = [];
      const goes = async (when: string, to: number, reload = false) => {
        try {
          if (reload) await walker.reload();
          await walker.locator(`[data-document-tab="${made[to].pageId}"]`).locator('button').first().click({ timeout: 10_000 });
          await expect(walker.getByText(`Body ${to + 1}`, { exact: true })).toBeVisible({ timeout: 20_000 });
          console.log(`ok   the tab from before goes to another page: ${when}`);
        } catch {
          const says = (await walker.locator('main').innerText().catch(() => 'nothing')).replace(/\s+/g, ' ').slice(0, 260);
          console.log(`     fault ${when}: the page does not open: ${says}`);
          wrong.push(when);
        }
      };
      const end = process.platform === 'darwin' ? 'Meta+ArrowRight' : 'End';
      const block = (page: Page, id: string) => page.locator(`[data-block-id="${id}"]`);
      await reader.bringToFront();
      await block(reader, quoted).click();
      await reader.keyboard.press(end);
      for (const _ of 'this') await reader.keyboard.press('Shift+ArrowLeft');
      await reader.getByRole('button', { name: 'Annotate', exact: true }).click();
      const comment = await annotationInput(
        reader.getByRole('dialog', { name: 'Annotate selection' }),
      );
      await comment.fill('An open comment 留言');
      await writer.bringToFront();
      await openChat(writer);
      const chat = await annotationInput(writer.getByTestId('chat-panel'));
      await chat.fill('A Chat draft 草稿');
      for (let i = 0; i < changes; i++) insert(crypto.randomUUID(), `Change ${i}`);
      for (const page of open)
        await expect(page.getByText(`Change ${changes - 1}`, { exact: true })).toBeVisible();
      await block(writer, typed).click();
      await writer.keyboard.press(end);
      let whole = 'start';
      const type = async (text: string) => {
        whole += text;
        await writer.keyboard.type(text);
      };
      const same = async (when: string) => {
        for (const page of open) await expectLive(page, 90_000);
        for (const page of open)
          await expect(block(page, typed)).toHaveText(whole, { timeout: 30_000 });
        await expect
          .poll(() => colab(['block', 'get', created.pageId, typed]).block.base, {
            timeout: 30_000,
          })
          .toBe(whole);
        expect(await composerText(comment)).toBe('An open comment 留言');
        expect(await composerText(chat)).toBe('A Chat draft 草稿');
        expect(moves).toEqual([]);
        console.log(
          `ok   ${when}: both pages are live, every letter is there once, both drafts too`,
        );
      };

      // 1. As the Mac is now: the new core and Remote files, the old door and the old Colab still run.
      await type(' a');
      put('tmt', 'tmt-remote');
      await type(' b');
      await same('new core beside the old door and Colab');

      // 2. The new Colab.
      await type(' c');
      put('tmt-colab');
      let began = Date.now();
      await restartColab(world, door, async () => {
        for (const page of open) await expectReconnecting(page);
        await type(' d');
      });
      for (const page of open) await expectLive(page, 60_000);
      console.log(`     live ${Date.now() - began} ms after the stop`);
      await type(' e');
      await same('new Colab');
      await goes('new Colab, old Remote', 1);
      await goes('new Colab, old Remote, loaded again', 2, true);
      if (process.env.COLAB_STORE)
        expect(JSON.parse(run(world, world.binaries.colab, ['settings', '--json'])).pageStore.state).toBe('on');

      // 3. The new door on the old address.
      began = Date.now();
      await restartRemote(world, door);
      await type(' f');
      for (const page of open) await expectLive(page, 90_000);
      console.log(`     live ${Date.now() - began} ms after the door ended`);
      expect(door.address).toBe(address);
      await type(' g');
      await same('new Remote, same address');
      await goes('new Colab and new Remote', 3);
      await goes('new Colab and new Remote, loaded again', 1, true);
      await walker.close();
      const fresh = await openPage(door, browser, made[1]);
      await expectLive(fresh);
      await expect(fresh.getByText('Body 2')).toBeVisible();
      console.log('ok   the paired browser opens another page without pairing again');
      await fresh.close();

      // 4. Tabs in another order.
      const ids = made.map((one) => one.pageId as string);
      const url = new URL(created.path, `${door.address}/`);
      url.searchParams.set('tabs', ['-', ...ids.slice(1)].join(','));
      const page = await browser.context.newPage();
      await page.setViewportSize({ width: 1440, height: 900 });
      await page.goto(url.href);
      await expectLive(page);
      const tabs = page.getByRole('tablist', { name: 'Open pages' }).getByRole('tab');
      const order = () =>
        page
          .locator('[data-document-tab]')
          .evaluateAll((all) => all.map((one) => one.getAttribute('data-document-tab')));
      await expect(tabs).toHaveCount(4);
      expect(await order()).toEqual(ids);
      const boxes = await tabs.evaluateAll((all) =>
        all.map((one) => one.getBoundingClientRect().x),
      );
      const step = boxes[1]! - boxes[0]!;
      const y = (await tabs.first().boundingBox())!.y + 10;
      const drag = async (from: number, places: number, escape = false) => {
        await page.mouse.move(boxes[from]! + 40, y);
        await page.mouse.down();
        await page.mouse.move(boxes[from]! + 40 + places * step, y, { steps: 8 });
        if (escape) await page.keyboard.press('Escape');
        await page.mouse.up();
      };
      await drag(0, 2);
      const [a, b, c, d] = ids as [string, string, string, string];
      await expect.poll(order).toEqual([b, c, a, d]);
      await drag(1, 2, true);
      await expect.poll(order).toEqual([b, c, a, d]);
      await expect(page.locator(`[data-document-tab="${c}"]`)).toHaveAttribute(
        'aria-selected',
        'true',
      );
      await expectLive(page);
      await expect(page.getByText('Body 3')).toBeVisible();
      await page.locator(`[data-document-tab="${c}"]`).focus();
      await page.keyboard.press('Control+Shift+ArrowRight');
      await expect.poll(order).toEqual([b, a, c, d]);
      await page.reload();
      await expectLive(page);
      expect(await order()).toEqual([b, a, c, d]);
      await drag(3, -3);
      await expect.poll(order).toEqual([d, b, a, c]);
      await expectLive(page);
      await expect(page.getByText('Body 4')).toBeVisible();
      console.log(
        'ok   tabs: drag right and left, Escape, keyboard, reload; the pressed page opens',
      );
      await page.close();

      // 5. A backup while a person types.
      await writer.bringToFront();
      await block(writer, typed).click();
      await writer.keyboard.press(end);
      const folder = path.join(world.root, 'backup');
      const copied = promisify(execFile)(world.binaries.colab, ['backup', folder, '--json'], {
        cwd: world.workspace,
        env: world.env(),
      }).then(({ stdout }) => stdout.trim().slice(0, 300));
      let slowest = 0;
      for (const letter of ' typed during the backup') {
        const at = Date.now();
        await type(letter);
        slowest = Math.max(slowest, Date.now() - at);
      }
      console.log(`     backup: ${await copied}; slowest key ${slowest} ms`);
      expect(slowest).toBeLessThan(1_000);
      await same('backup while typing');
      await writer.reload();
      await expectLive(writer);
      await expect(block(writer, typed)).toHaveText(whole);
      console.log('ok   and after a reload');
      expect(wrong, 'every step lets a tab from before go on').toEqual([]);
    });
  });
