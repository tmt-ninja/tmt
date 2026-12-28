import { pageAction } from '../test/page-actions.js';
import { expect, test, type Locator, type Page } from '@playwright/test';
import { text } from '../src/strings.js';
import { capturePath } from './captures.js';
import { finishRead, holdRead } from '../test/attachment-page.js';

/**
 * A Source save in flight fences its controls without changing how they look (gui-style.md,
 * Transient states): the Save keeps its idle colours under the pointer, nothing moves, and the
 * Files panel stays enabled but writes nothing until the save has landed.
 */
const fixture = '/test/ask-page-browser.tsx';
const run = (page: Page, method: string, argument?: unknown) =>
  page.evaluate(
    async ({ fixture, method, argument }) => (await import(fixture))[method](argument),
    { fixture, method, argument },
  );
const actions = async (page: Page): Promise<string[]> => (await run(page, 'proof')).actions;

/** The look a capture run uses, `COLAB_LOOK=390:dark`; the assertions hold in every look. */
const appearance = process.env.COLAB_LOOK ?? '1440:light';
async function openSource(page: Page) {
  const [width, scheme] = appearance.split(':');
  await page.setViewportSize({ width: Number(width), height: 900 });
  await page.emulateMedia({ colorScheme: scheme === 'dark' ? 'dark' : 'light' });
  await page.goto('/');
  await run(page, 'mount', { attachments: true });
  await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');
  await (await pageAction(page.locator('#ask-page-fixture'), 'Source')).click();
  await page
    .locator('#source-edit:visible')
    .fill('<p id="selected">Exact selected text, edited</p>');
  return page.getByRole('button', { name: text.save, exact: true });
}
test('shortening the Source viewport keeps the focused line visible before the next keystroke', async ({
  page,
}) => {
  await openSource(page);
  await page.setViewportSize({ width: 390, height: 844 });
  const area = page.locator('#source-edit:visible');
  const source = '<p>One line</p>\n'.repeat(90);
  await area.fill(source);
  await area.pressSequentially('draft');
  const below = () => area.evaluate((el) => el.scrollHeight - el.clientHeight - el.scrollTop);
  const initial = await below();
  expect(initial).toBeLessThan(2 * 19);
  await page.setViewportSize({ width: 390, height: 420 });
  await expect.poll(below).toBeLessThanOrEqual(initial);
  await expect(area).toHaveJSProperty('selectionStart', source.length + 5);
  await expect(area).toBeFocused();
  await expect(area).toHaveValue(source + 'draft');
  await area.press('x');
  await expect(area).toHaveValue(source + 'draftx');
});

const look = (save: Locator) =>
  save.evaluate((node) => {
    const style = getComputedStyle(node);
    const rect = node.getBoundingClientRect();
    const field = document.querySelector('#source-edit')!.getBoundingClientRect();
    return {
      color: style.color,
      background: style.backgroundColor,
      rect: [rect.x, rect.y, rect.width, rect.height],
      field: [field.x, field.y, field.width, field.height],
    };
  });

test('a Source save under the pointer keeps the look and the place of its Save', async ({
  page,
}) => {
  const save = await openSource(page);
  await page.mouse.move(2, 2);
  const idle = await look(save);
  await run(page, 'holdEdit');
  await save.click();
  await expect(save).toHaveAttribute('aria-busy', 'true');
  // The pointer is still over the Save: a fenced action does not tint like an active one.
  const busy = await look(save);
  expect(busy.background).toBe(idle.background);
  expect(busy.color).toBe(idle.color);
  expect(busy.rect).toEqual(idle.rect);
  expect(busy.field).toEqual(idle.field);
  if (process.env.COLAB_CAPTURE_DIR)
    await page.screenshot({
      path: capturePath(`source-save-busy-${appearance.replace(':', '-')}.png`),
    });
  await run(page, 'releaseEdit');
  await expect(save).not.toHaveAttribute('aria-busy', 'true');
});

const note = (name: string) => ({
  name,
  mimeType: 'text/plain',
  buffer: Buffer.from(`bytes of ${name}`),
});
const files = async (page: Page) =>
  (await actions(page)).filter((value) => value.startsWith('files:'));
const open = async (page: Page, panel: 'Files' | 'Source') =>
  (await pageAction(page.locator('#ask-page-fixture'), panel)).click();

/** A page with one file, a Source draft, and a Source save held in flight; the Files panel open. */
async function savingWithAFile(page: Page) {
  const save = await openSource(page);
  await open(page, 'Files');
  const panel = page.getByTestId('files-panel');
  const chooser = page.waitForEvent('filechooser');
  await panel.getByLabel(text.filesChoose, { exact: true }).click();
  await (await chooser).setFiles([note('first.txt')]);
  await panel.getByRole('button', { name: text.filesAdd, exact: true }).click();
  await expect(panel.getByRole('button', { name: text.attachRemove })).toBeVisible();
  await open(page, 'Source');
  await page.locator('#source-edit:visible').fill('<p id="selected">Edited while files change</p>');
  await run(page, 'holdEdit');
  await save.click();
  await expect(save).toHaveAttribute('aria-busy', 'true');
  await open(page, 'Files');
  return panel;
}
for (const lost of ['taken away', 'unreadable'] as const)
  test(`a file that is ${lost} while a Source save runs ends the whole Add`, async ({ page }) => {
    const panel = await savingWithAFile(page);
    await holdRead(page, 'late.txt');
    const chooser = page.waitForEvent('filechooser');
    await panel.getByLabel(text.filesChoose, { exact: true }).click();
    await (await chooser).setFiles([note('ready.txt'), note('late.txt')]);
    const chips = panel.getByTestId('attachment-chip');
    const add = panel.getByRole('button', { name: text.filesAdd, exact: true });
    const sent = async () =>
      (await actions(page)).filter((value) => /^(attach:upload|files:)/.test(value));
    const before = await sent();
    await add.click();
    await expect(add).toHaveAttribute('aria-busy', 'true');
    if (lost === 'taken away')
      await panel.getByRole('button', { name: 'Remove staged file late.txt' }).click();
    else await finishRead(page, false);
    await expect(panel.getByText(text.filesBlocked.unread)).toBeVisible();
    await expect(chips).toHaveCount(1);
    await run(page, 'releaseEdit', { fail: false });
    expect(await sent()).toEqual(before);
    await expect(chips).toContainText('ready.txt');
    // This Add waits for the same save, so one that had gone on would be here twice.
    await add.click();
    await expect.poll(sent).toEqual([...before, 'attach:upload:ready.txt', 'files:add:ready.txt']);
  });
for (const [began, ended] of [
  ['before it', 'before'],
  ['during it', 'before'],
  ['during it', 'after'],
] as const)
  test(`an Add writes nothing when a Source save that began ${began} fails ${ended} its file is read`, async ({
    page,
  }) => {
    const panel = await savingWithAFile(page);
    await holdRead(page, 'second.txt');
    await attachSecond(page, panel);
    const add = panel.getByRole('button', { name: text.filesAdd, exact: true });
    const sent = async () =>
      (await actions(page)).filter((value) => /^(attach:upload|files:)/.test(value));
    const before = await sent();
    const save = page.getByRole('button', { name: text.save, exact: true });
    if (began === 'during it') {
      await run(page, 'releaseEdit', { fail: false });
      await open(page, 'Source');
      await expect(save).not.toHaveAttribute('aria-busy', 'true');
      await open(page, 'Files');
    }
    await add.click();
    await expect(add).toHaveAttribute('aria-busy', 'true');
    if (began === 'during it') {
      await open(page, 'Source');
      await page.locator('#source-edit:visible').fill('<p id="selected">Edited once more</p>');
      await run(page, 'holdEdit');
      await save.click();
      await expect(save).toHaveAttribute('aria-busy', 'true');
    }
    if (ended === 'after') await finishRead(page);
    await run(page, 'releaseEdit', { fail: true });
    if (began === 'during it') {
      await expect(page.getByText(text.saveNotSaved, { exact: true })).toBeVisible();
      await open(page, 'Files');
    }
    if (ended === 'before') {
      await expect(panel.getByText('Reading…')).toBeVisible();
      await finishRead(page);
    }
    await expect(panel.getByText(text.filesBlocked.source)).toBeVisible();
    expect(await sent()).toEqual(before);
    await expect(panel.getByTestId('attachment-chip')).toHaveCount(1);
    // A new press is a new start: the save that failed does not hold it back.
    await add.click();
    await expect
      .poll(sent)
      .toEqual([...before, 'attach:upload:second.txt', 'files:add:second.txt']);
  });
async function attachSecond(page: Page, panel: Locator) {
  const chooser = page.waitForEvent('filechooser');
  await panel.getByLabel(text.filesChoose, { exact: true }).click();
  await (await chooser).setFiles([note('second.txt')]);
}

for (const operation of ['add', 'remove'] as const) {
  for (const fails of [false, true]) {
    test(`${operation} during a Source save ${fails ? 'that fails writes nothing' : 'waits then applies once'}`, async ({
      page,
    }) => {
      const panel = await savingWithAFile(page);
      await attachSecond(page, panel);
      if (operation === 'remove') {
        await panel
          .getByTestId('file-row')
          .getByRole('button', { name: text.attachRemove })
          .click();
        await page.getByRole('button', { name: text.filesRemoveConfirm, exact: true }).click();
      } else {
        const add = panel.getByRole('button', { name: text.filesAdd, exact: true });
        await add.click();
        await expect(add).toHaveAttribute('aria-busy', 'true');
        expect(await add.evaluate((node) => (node as HTMLButtonElement).disabled)).toBe(false);
        await add.focus();
        await expect(add).toBeFocused();
        await add.press('Enter');
      }
      expect(await files(page)).toEqual(['files:add:first.txt']);
      await run(page, 'releaseEdit', { fail: fails });
      if (fails) {
        await expect(panel.getByRole('button', { name: text.filesAdd, exact: true })).toBeEnabled();
        await open(page, 'Source');
        await expect(page.getByText(text.saveNotSaved, { exact: true })).toBeVisible();
        expect(await files(page)).toEqual(['files:add:first.txt']);
      } else {
        await expect
          .poll(() => files(page))
          .toEqual([
            'files:add:first.txt',
            operation === 'add' ? 'files:add:second.txt' : 'files:remove:1',
          ]);
      }
    });
  }
}
for (const fail of [true,false]) test('QA430 Source settles before slow file, failure='+fail, async({page})=>{
  const panel=await savingWithAFile(page);
  await holdRead(page,'late.txt');
  const chooser=page.waitForEvent('filechooser');
  await panel.getByLabel(text.filesChoose,{exact:true}).click();
  await (await chooser).setFiles([note('ready.txt'),note('late.txt')]);
  const add=panel.getByRole('button',{name:text.filesAdd,exact:true});
  const sent=async()=> (await actions(page)).filter(a=>/^(attach:upload|files:)/.test(a));
  const before=await sent();
  await expect(panel.getByText('Reading…')).toBeVisible();
  await add.click();
  await expect(add).toHaveAttribute('aria-busy','true');
  await run(page,'releaseEdit',{fail});
  await expect(panel.getByText('Reading…')).toBeVisible();
  expect(await sent()).toEqual(before);
  await finishRead(page,true);
  await expect.poll(async()=> (await sent()).length>before.length || await panel.getByText(text.filesBlocked.source).isVisible()).toBe(true);
  await page.screenshot({path:process.env.RUNNER_TEMP+'/qa430-source-first-'+fail+'.png'});
  console.log('Source first failure='+fail,await sent());
  if(fail){
    expect(await sent()).toEqual(before);
    await expect(panel.getByText(text.filesBlocked.source)).toBeVisible();
    await expect(panel.getByTestId('attachment-chip')).toHaveCount(2);
  }else{
    await expect.poll(async()=>(await sent()).filter(a=>a.startsWith('attach:upload:'))).toEqual(['attach:upload:first.txt','attach:upload:ready.txt','attach:upload:late.txt']);
    await expect(panel.getByTestId('attachment-chip')).toHaveCount(0);
  }
});

for (const timing of ['ended','pending']) test('QA430 Source started after Add and failed, '+timing,async({page})=>{
  const save=await openSource(page);
  await open(page,'Files');
  const panel=page.getByTestId('files-panel');
  await holdRead(page,'second.txt');
  await attachSecond(page,panel);
  const add=panel.getByRole('button',{name:text.filesAdd,exact:true});
  await expect(panel.getByText('Reading…')).toBeVisible();
  await add.click();
  await expect(add).toHaveAttribute('aria-busy','true');
  await open(page,'Source');
  await run(page,'holdEdit');
  await save.click();
  await expect(save).toHaveAttribute('aria-busy','true');
  if(timing==='ended'){
    await run(page,'releaseEdit',{fail:true});
    await expect(page.getByText(text.saveNotSaved,{exact:true})).toBeVisible();
  }
  await open(page,'Files');
  await expect(panel.getByText('Reading…')).toBeVisible();
  await finishRead(page,true);
  if(timing==='pending'){
    await expect(panel.getByText('Reading…')).toHaveCount(0);
    await run(page,'releaseEdit',{fail:true});
  }
  await expect.poll(async()=> (await files(page)).length>0 || await panel.getByText(text.filesBlocked.source).isVisible()).toBe(true);
  console.log('Save started later '+timing,await actions(page));
  await page.screenshot({path:process.env.RUNNER_TEMP+'/qa430-started-later-'+timing+'.png'});
  expect(await files(page)).toEqual([]);
  await expect(panel.getByTestId('attachment-chip')).toContainText('second.txt');
});
