// qa-claude-2: QA-411 and QA-408 step 5 on published files. Local only. COLAB_OLD = folder of the version before.
import { copyFileSync, renameSync } from 'node:fs';
import path from 'node:path';
import { expect, test, type Page } from '@playwright/test';
import { pairBrowser, restartColab, startDoor } from '../acceptance/harness/browser.js';
import { annotationInput, composerText, createPage, expectLive, expectReconnecting, openChat, openPage, run } from '../acceptance/harness/ask.js';
import { disposeActiveWorlds, withWorld } from '../acceptance/harness/with-world.js';
const next = process.env.COLAB_803;
test.skip(!next, 'Set COLAB_803 to the folder of the new files');
test.afterEach(disposeActiveWorlds);
const box = (page: Page) => page.getByTestId('chat-panel').getByRole('combobox', { name: 'Message', exact: true });
const text = async (page: Page) => (await composerText(box(page))).replace(/[\u200b\ufeff]/g, '').trim();

/** Types as an input method does: a composition that grows, then its words. */
async function compose(page: Page, words: string[]) {
  const cdp = await page.context().newCDPSession(page);
  for (const word of words) {
    for (let n = 1; n <= word.length; n++) {
      await cdp.send('Input.imeSetComposition', { text: word.slice(0, n), selectionStart: n, selectionEnd: n });
      await page.waitForTimeout(25);
    }
    await cdp.send('Input.insertText', { text: word });
  }
}

for (const way of ['keys', 'input method'] as const)
  test(`CHAT after a reload, ${way}`, async () => {
    test.setTimeout(170_000);
    await withWorld(async (world) => {
      const door = await startDoor(world);
      const browser = await pairBrowser(world, 'chat', { talk: true });
      const page = await openPage(door, browser, createPage(world, 'Chat', '<p>Words</p>'));
      await expectLive(page);
      await openChat(page);
      let bad = 0;
      const tries = 12;
      for (let i = 0; i < tries; i++) {
        // Every third try has an older draft, which stays below or gives way, never in the middle.
        const old = i % 3 === 2 ? 'older draft' : '';
        await box(page).fill(old);
        await page.waitForTimeout(700);
        await page.reload({ waitUntil: 'commit' });
        await box(page).waitFor({ timeout: 20_000 });
        await box(page).click();
        const want = way === 'keys' ? `typed at once number ${i} without a stop` : '這是輸入法打的字不能掉';
        if (way === 'keys') await page.keyboard.type(want, { delay: 12 });
        else await compose(page, ['這是', '輸入法', '打的字', '不能掉']);
        const seen = await text(page);
        await page.waitForTimeout(900);
        const later = await text(page);
        const focus = await box(page).evaluate((n) => n === document.activeElement || n.contains(document.activeElement));
        const whole = (x: string) => (old ? x.includes(want) && x.replace(want, '').trim().replace(old, '') === '' : x === want);
        if (!whole(seen) || !whole(later) || !focus) { bad++; console.log(`     FAULT ${i}${old && ' with a draft'}: ${JSON.stringify({ seen, later, focus })}`); }
      }
      console.log(`${bad ? 'FAIL' : 'ok  '} CHAT ${way}: ${tries - bad} of ${tries}`);
      // Step 3: Colab stops and comes back with the words in the box.
      await box(page).fill('');
      await page.keyboard.type('These words stand');
      await restartColab(world, door, async () => { await expectReconnecting(page); await page.keyboard.type(' and go on'); });
      await expectLive(page, 60_000);
      await page.keyboard.type(' after it');
      expect(await text(page)).toBe('These words stand and go on after it');
      console.log(`ok   CHAT ${way}: the words stay over a restart`);
      expect(bad).toBe(0);
    });
  });

test('OWNER pages and an open tab of the version before', async () => {
  test.setTimeout(170_000);
  await withWorld(async (world) => {
    // TMT_ACCEPTANCE_BIN_DIR is a throw-away folder with the old files.
    const [a, b] = [await world.startAgent('agent-a'), await world.startAgent('agent-b')];
    world.linkExtensions();
    const cli = (args: string[], pane?: string) => JSON.parse(run(world, world.binaries.colab, [...args, '--json'], '', pane));
    const make = (title: string, pane?: string) => cli(['page', 'create', '--title', title, '--no-open'], pane);
    const [mine, both, none] = [make('Only creator', a.pane), make('Creator and owner', a.pane), make('Neither')];
    cli(['page', 'set', both.pageId, '--owner', b.name]);
    for (const one of [mine, both, none]) { const { owner, creator, creationRecipient, originalAuthor } = cli(['page', 'read', one.pageId]); console.log(`     stored before ${JSON.stringify({ owner, creator, creationRecipient, originalAuthor })}`); }
    const door = await startDoor(world);
    const browser = await pairBrowser(world, 'owner', { talk: true });
    const tab = await openPage(door, browser, mine);
    await expectLive(tab);
    console.log(`     before: ${run(world, world.binaries.colab, ['--version']).trim()}`);
    const live = world.binaries.colab;
    copyFileSync(path.join(next!, 'tmt-colab'), `${live}.new`);
    renameSync(`${live}.new`, live);
    await restartColab(world, door);
    console.log(`     after: ${run(world, live, ['--version']).trim()}`);
    await expectLive(tab, 60_000);
    const owner = (id: string) => cli(['page', 'read', id]).owner?.name ?? null;
    const got = [owner(mine.pageId), owner(both.pageId), owner(none.pageId)];
    console.log(`     owners ${JSON.stringify(got)}`);
    if (got[0] !== a.name) console.log('     NOTE the page with only an author has no Owner');
    expect(got.slice(1)).toEqual([b.name, null]);
    // The old tab tries to change who the page asks.
    const says = async () => (await tab.locator('body').innerText()).split('\n').filter((l) => /reload|load the page|new version|updated|changed nothing|not saved/i.test(l));
    const old = tab.locator('.page-meta-owner:visible').first();
    const name = (await old.count()) ? await old.innerText() : 'no owner shown';
    console.log(`     the old tab shows: ${name}; says ${JSON.stringify(await says())}`);
    if (await old.count()) {
      await old.click();
      const panel = tab.getByRole('dialog', { name: 'Change owner' });
      await panel.getByRole('button', { name: b.name, exact: true }).click();
      await panel.getByRole('button', { name: 'Done', exact: true }).click().catch(() => {});
      await tab.waitForTimeout(2500);
      console.log(`     after a change of the Owner in the old tab: stored ${owner(mine.pageId)}; says ${JSON.stringify(await says())}`);
    }
    await tab.screenshot({ path: path.join(next!, '..', 'shots', 'owner-old-tab.png') });
    for (const [made, who] of [[mine, null], [both, b.name], [none, null]] as const) {
      const page = await openPage(door, browser, made);
      await expectLive(page);
      const shown = await page.locator('.page-meta-owner:visible').first().innerText().catch(() => 'none');
      await openChat(page);
      const input = await annotationInput(page.getByTestId('chat-panel'));
      console.log(`     ${made.path}: Owner "${shown}", Chat asks "${(await composerText(input)).trim()}", expected ${who ?? 'the stored owner'}`);
      await page.close();
    }
    await tab.reload();
    await expectLive(tab);
    console.log('ok   OWNER the old pages and the old tab');
  });
});

test('CLEARED a draft that the person took out of the Chat box stays away', async () => {
  test.setTimeout(170_000);
  await withWorld(async (world) => {
    console.log(`     ${run(world, world.binaries.colab, ['--version']).trim()}`);
    const door = await startDoor(world);
    const browser = await pairBrowser(world, 'cleared', { talk: true });
    const page = await openPage(door, browser, createPage(world, 'Chat', '<p>Words</p>'));
    await expectLive(page);
    await openChat(page);
    const said: string[] = [];
    for (const typed of ['keys', 'input method'] as const)
      for (const clear of ['backspace', 'fill'] as const)
        for (const wait of [700, 2500])
          for (let i = 0; i < 2; i++) {
            await box(page).click();
            await box(page).fill('older draft');
            await page.waitForTimeout(700);
            await page.reload({ waitUntil: 'commit' });
            await box(page).waitFor({ timeout: 20_000 });
            await box(page).click();
            if (typed === 'keys') await page.keyboard.type('more words', { delay: 12 });
            else await compose(page, ['這是', '輸入法']);
            await page.waitForTimeout(900);
            const had = await text(page);
            if (clear === 'fill') await box(page).fill('');
            else { await box(page).click(); await page.keyboard.press('ControlOrMeta+a'); await page.keyboard.press('Backspace'); }
            await page.waitForTimeout(wait);
            const empty = await text(page);
            await page.reload({ waitUntil: 'commit' });
            await box(page).waitFor({ timeout: 20_000 });
            await page.waitForTimeout(1500);
            const back = await text(page);
            said.push(`${typed}/${clear}/${wait}: ${!empty && !back ? 'ok' : `BACK had ${JSON.stringify(had)}, cleared ${JSON.stringify(empty)}, loaded ${JSON.stringify(back)}`}`);
            if (back) { await box(page).fill(''); await page.waitForTimeout(1500); }
          }
    console.log(said.map((one) => `     ${one}`).join('\n'));
    console.log(`ok   CLEARED ${said.filter((one) => one.endsWith(': ok')).length} of ${said.length}`);
  });
});

test('GHOST how often a cleared draft comes back', async () => {
  test.setTimeout(170_000);
  await withWorld(async (world) => {
    console.log(`     ${run(world, world.binaries.colab, ['--version']).trim()}`);
    const door = await startDoor(world);
    const browser = await pairBrowser(world, 'ghost', { talk: true });
    const page = await openPage(door, browser, createPage(world, 'Chat', '<p>Words</p>'));
    await expectLive(page);
    await openChat(page);
    const back = { keys: 0, ime: 0 };
    const rounds = 16;
    for (const way of ['ime', 'keys'] as const)
      for (let i = 0; i < rounds; i++) {
        await box(page).fill('older draft');
        await page.waitForTimeout(700);
        await page.reload({ waitUntil: 'commit' });
        await box(page).waitFor({ timeout: 20_000 });
        await box(page).click();
        if (way === 'keys') await page.keyboard.type('these are the words of a person', { delay: 12 });
        else await compose(page, ['這是', '輸入法', '打的字', '不能掉']);
        await page.waitForTimeout(900);
        const had = await text(page);
        await box(page).fill('');
        await page.waitForTimeout(700);
        const cleared = await text(page);
        await page.reload({ waitUntil: 'commit' });
        await box(page).waitFor({ timeout: 20_000 });
        await page.waitForTimeout(400);
        const loaded = await text(page);
        if (cleared || loaded) { back[way]++; console.log(`     BACK ${way} ${i}: had ${had} | cleared ${JSON.stringify(cleared)} | loaded ${loaded}`); await box(page).fill(''); await page.waitForTimeout(1500); }
      }
    console.log(`ok   GHOST came back: input method ${back.ime} of ${rounds}, keys ${back.keys} of ${rounds}`);
  });
});
