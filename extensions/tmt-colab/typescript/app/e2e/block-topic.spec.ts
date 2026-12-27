import { expect, test, type Page } from '@playwright/test';
import { reviewScreenshot } from './captures.js';

// #9479: a topic holds its blocks, and keys, mouse and clipboard go over its border as on one page.
const undo = 'ControlOrMeta+z';
const redo = 'ControlOrMeta+Shift+z';
const textEnd = process.platform === 'darwin' ? 'Meta+ArrowDown' : 'Control+End';
const textStart = process.platform === 'darwin' ? 'Meta+ArrowUp' : 'Control+Home';

async function mount(page: Page, width = 1440, guest = false) {
  await page.setViewportSize({ width, height: 900 });
  await page.goto('/');
  await page.evaluate(async (guest) => {
    const path = '/test/structured-page-browser.tsx';
    (await import(path)).mount('topic-blocks', { guest });
  }, guest);
  await expect(block(page, 'billing')).toBeVisible();
}
const block = (page: Page, id: string) =>
  page.locator(`#structured-page-fixture [data-block-id="${id}"]`);
const editor = (page: Page) => page.locator('#structured-page-fixture [contenteditable="true"]');
/** Each drawn block behind the ones it is in. */
const drawn = (page: Page) =>
  page.evaluate(() =>
    [...document.querySelectorAll<HTMLElement>('#structured-page-fixture [data-block-id]')].map(
      (node) => {
        const path = [node.dataset.blockId!];
        for (
          let at = node.parentElement?.closest<HTMLElement>('[data-block-id]');
          at;
          at = at.parentElement?.closest<HTMLElement>('[data-block-id]')
        )
          path.unshift(at.dataset.blockId!);
        return path.join('/');
      },
    ),
  );
const selected = (page: Page) =>
  page.evaluate(() =>
    [
      ...document.querySelectorAll<HTMLElement>(
        '#structured-page-fixture [data-block-id][data-selected]',
      ),
    ].map((node) => node.dataset.blockId!),
  );
const settled = (page: Page) => page.evaluate(() => window.settleEdits());
const text = (page: Page, id: string) => page.evaluate((id) => window.serveText(id), id);
/** The caret is in `id`, at the start or the end of its text. */
async function caretIn(page: Page, id: string, key: string) {
  // Its own words: a title has its code before them.
  await block(page, id)
    .getByText((await text(page, id))!, { exact: true })
    .first()
    .click();
  await expect(block(page, id).locator('[contenteditable="true"]').first()).toBeFocused();
  await page.keyboard.press(key);
}
/** `id` is selected by itself, from the keys. */
async function select(page: Page, id: string) {
  await caretIn(page, id, textEnd);
  await page.keyboard.press('Escape');
  await expect.poll(() => selected(page)).toContain(id);
}

const START = [
  'intro',
  'search',
  'find',
  'details',
  'notes',
  'billing',
  'billing/invoice',
  'billing/audit',
  'billing/box',
  'billing/box/deep',
  'other',
  'outside',
  'old',
];
const without = (...gone: string[]) =>
  START.filter((path) => !path.split('/').some((id) => gone.includes(id)));

for (const width of [1440, 390])
  test.describe(`at ${width}`, () => {
    test('Delete takes what is selected over the border, and the topic stays with the rest', async ({
      page,
    }) => {
      await mount(page, width);
      expect(await drawn(page)).toEqual(START);
      await select(page, 'notes');
      await page.keyboard.press('Shift+ArrowDown');
      await page.keyboard.press('Shift+ArrowDown');
      await expect.poll(() => selected(page)).toEqual(['notes', 'billing', 'invoice']);
      await page.keyboard.press('Delete');
      await expect.poll(() => drawn(page)).toEqual(without('notes', 'invoice'));
      await settled(page);
      expect(await text(page, 'billing')).toBe('');
      expect(await text(page, 'audit')).toBe('Audit the ledger.');
      await page.keyboard.press(undo);
      await expect.poll(() => drawn(page)).toEqual(START);
      await settled(page);
      expect(await text(page, 'billing')).toBe('Billing');
      await page.keyboard.press(redo);
      await expect.poll(() => drawn(page)).toEqual(without('notes', 'invoice'));
    });

    test('a topic selected by itself is all of it, also for the next blocks and for Delete', async ({
      page,
    }) => {
      await mount(page, width);
      await select(page, 'billing');
      const all = ['billing', 'invoice', 'audit', 'box', 'deep'];
      await expect.poll(() => selected(page)).toEqual(all);
      await page.keyboard.press('Shift+ArrowDown');
      await expect.poll(() => selected(page)).toEqual([...all, 'other']);
      await page.keyboard.press('Shift+ArrowUp');
      await page.keyboard.press('Delete');
      await expect.poll(() => drawn(page)).toEqual(without('billing'));
      await page.keyboard.press(undo);
      await expect.poll(() => drawn(page)).toEqual(START);
    });

    test('typing over a selection that begins with its title stays in the topic', async ({
      page,
    }) => {
      await mount(page, width);
      await select(page, 'invoice');
      await page.keyboard.press('Shift+ArrowUp');
      await expect.poll(() => selected(page)).toEqual(['billing', 'invoice']);
      await page.keyboard.type('New');
      await expect(editor(page)).toHaveText('New');
      await settled(page);
      const now = await drawn(page);
      expect(now[6]).toMatch(/^billing\//);
      expect(now.slice(7, 8)).toEqual(['billing/audit']);
      await page.keyboard.press(undo);
      await expect.poll(() => drawn(page)).toEqual(START);
    });

    test('Enter goes on in the topic from its title, and below it from its empty last line', async ({
      page,
    }) => {
      await mount(page, width);
      await page.evaluate(() => window.agentBatch([{ op: 'delete', id: 'box' }]));
      await expect(block(page, 'box')).toHaveCount(0);
      await caretIn(page, 'billing', textEnd);
      await page.keyboard.press('Enter');
      await page.keyboard.type('first');
      await expect(editor(page)).toHaveText('first');
      await expect.poll(async () => (await drawn(page))[6]).toMatch(/^billing\/[^/]+$/);
      await caretIn(page, 'audit', textEnd);
      await page.keyboard.press('Enter');
      await page.keyboard.type('last');
      await page.keyboard.press('Enter');
      await page.keyboard.press('Enter');
      await page.keyboard.type('below');
      await expect(editor(page)).toHaveText('below');
      await settled(page);
      const now = await drawn(page);
      const last = now.findIndex((path) => path === 'billing/audit') + 1;
      expect(now[last]).toMatch(/^billing\/[^/]+$/);
      expect(now[last + 1]).not.toContain('/');
      expect(now[last + 2]).toBe('other');
      expect(await text(page, now[last]!.split('/')[1]!)).toBe('last');
      expect(await text(page, now[last + 1]!)).toBe('below');
    });

    test('Backspace joins the title from the first paragraph only, and never over the end', async ({
      page,
    }) => {
      await mount(page, width);
      await caretIn(page, 'other', textStart);
      await page.keyboard.press('Backspace');
      await expect(editor(page)).toHaveText('Two levels down.');
      await page.keyboard.type('!');
      await settled(page);
      expect(await text(page, 'deep')).toBe('Two levels down.!');
      expect(await drawn(page)).toEqual(START);
      await caretIn(page, 'billing', textStart);
      await page.keyboard.press('Backspace');
      await settled(page);
      expect(await drawn(page), 'the title holds the topic').toEqual(START);
      await page.evaluate(() => window.agentBatch([{ op: 'delete', id: 'invoice' }]));
      await expect(block(page, 'invoice')).toHaveCount(0);
      await caretIn(page, 'audit', textStart);
      await page.keyboard.press('Backspace');
      await expect(editor(page)).toHaveText('BillingAudit the ledger.');
      await page.keyboard.press(undo);
      await expect.poll(() => drawn(page)).toEqual(without('invoice'));
    });

    test('Move up and Move down go into nothing, out of the topic at its ends, and around it', async ({
      page,
    }) => {
      await mount(page, width);
      await select(page, 'invoice');
      await page.keyboard.press('Alt+Shift+ArrowUp');
      const out = ['notes', 'invoice', 'billing', 'billing/audit'];
      await expect.poll(async () => (await drawn(page)).slice(4, 8)).toEqual(out);
      await page.keyboard.press('Alt+Shift+ArrowDown');
      await expect
        .poll(async () => (await drawn(page)).slice(4, 7))
        .toEqual(['notes', 'billing', 'billing/audit']);
      expect((await drawn(page)).indexOf('invoice')).toBe(9);
      await page.keyboard.press(undo);
      await page.keyboard.press(undo);
      await expect.poll(() => drawn(page)).toEqual(START);
    });

    test('a topic that is cut and pasted is the same one, beside a block and in an empty line', async ({
      page,
      context,
    }) => {
      await context.grantPermissions(['clipboard-read', 'clipboard-write']);
      await mount(page, width);
      await select(page, 'billing');
      await page.keyboard.press('ControlOrMeta+x');
      await expect.poll(() => drawn(page)).toEqual(without('billing'));
      await select(page, 'outside');
      await page.keyboard.press('ControlOrMeta+v');
      const topic = START.slice(5, 10);
      const pasted = [...START.slice(0, 5), 'other', 'outside', ...topic, 'old'];
      await expect.poll(() => drawn(page)).toEqual(pasted);
      await settled(page);
      expect(await page.evaluate(() => window.serveProps('billing'))).toEqual({
        code: 'T-8F4A',
        owner: { id: '50000000-0000-4000-8000-000000000001', name: 'design-agent' },
      });
      await page.keyboard.press(undo);
      await page.keyboard.press(undo);
      await expect.poll(() => drawn(page)).toEqual(START);
      // And from a text: an empty line gives its place.
      await select(page, 'billing');
      await page.keyboard.press('ControlOrMeta+x');
      await expect.poll(() => drawn(page)).toEqual(without('billing'));
      await caretIn(page, 'intro', textEnd);
      await page.keyboard.press('Enter');
      await page.keyboard.press('ControlOrMeta+v');
      await expect
        .poll(() => drawn(page))
        .toEqual(['intro', ...topic, ...START.slice(1, 5), ...START.slice(10)]);
    });

    test('a copied topic is a new one with copies of its blocks', async ({ page, context }) => {
      await context.grantPermissions(['clipboard-read', 'clipboard-write']);
      await mount(page, width);
      await select(page, 'billing');
      await page.keyboard.press('ControlOrMeta+c');
      await select(page, 'intro');
      await page.keyboard.press('ControlOrMeta+v');
      await expect.poll(async () => (await drawn(page)).length).toBeGreaterThan(START.length);
      await settled(page);
      const made = (await drawn(page)).slice(1, -(START.length - 1));
      const topic = made[0]!;
      expect(topic).not.toContain('/');
      expect(await page.evaluate((id) => window.serveType(id), topic)).toBe('topic');
      expect(await page.evaluate((id) => window.serveProps(id), topic)).toEqual({});
      const inside = made.slice(1).map((path) => path.split('/'));
      expect(inside.map(([holder]) => holder)).toEqual(inside.map(() => topic));
      const texts = await page.evaluate(
        (ids) => ids.map((id) => window.serveText(id)),
        inside.map(([, id]) => id!),
      );
      expect(texts).toEqual(expect.arrayContaining(['Send the invoices', 'Audit the ledger.']));
      await page.keyboard.press(undo);
      await expect.poll(() => drawn(page)).toEqual(START);
    });

    test('a block is dragged into the topic and out of it', async ({ page }) => {
      test.skip(width === 390, 'a finger moves blocks from the menu');
      await mount(page, width);
      const drag = async (id: string, y: number) => {
        await block(page, id).hover();
        const grip = block(page, id).locator('[data-grip]').first();
        const from = (await grip.boundingBox())!;
        await page.mouse.move(from.x + from.width / 2, from.y + from.height / 2);
        await page.mouse.down();
        await page.mouse.move(from.x + from.width / 2, y, { steps: 8 });
        await page.mouse.up();
      };
      const audit = (await block(page, 'audit').boundingBox())!;
      await drag('outside', audit.y + 2);
      await expect
        .poll(async () => (await drawn(page)).slice(6, 9))
        .toEqual(['billing/invoice', 'billing/outside', 'billing/audit']);
      const other = (await block(page, 'other').boundingBox())!;
      await drag('outside', other.y + other.height - 2);
      await expect.poll(() => drawn(page)).toEqual(START);
    });
  });

test('a topic that lost a block on the clipboard says so, pasted in a text and in another topic', async ({
  page,
}) => {
  for (const [id, below] of [
    ['intro', ''],
    ['intro', '<p>Below it</p>'],
    ['audit', '<p>Below it</p>'],
  ] as const) {
    await mount(page);
    await caretIn(page, id, textEnd);
    await page.evaluate((below) => {
      const data = new DataTransfer();
      data.setData('text/plain', 'Lost topic');
      data.setData(
        'text/html',
        `<section data-tmt-topic="lost" data-tmt-cut data-tmt-left="1"><h2>Lost topic</h2>${below}</section>`,
      );
      document.activeElement!.dispatchEvent(
        new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }),
      );
    }, below);
    await expect(page.getByText('1 block of the topic was not pasted').first()).toBeVisible();
    await expect(page.getByText('Lost topic').first()).toBeVisible();
  }
});

test('a guest who deletes or types over a whole topic is told so, and nothing is drawn or sent', async ({
  page,
}) => {
  await mount(page, 1440, true);
  const told = page.getByText('You can move this block, but not copy or delete it.');
  for (const key of ['Delete', 'x']) {
    await select(page, 'billing');
    await page.keyboard.press('Shift+ArrowDown');
    await expect.poll(() => selected(page)).toContain('other');
    await page.keyboard.press(key);
    await expect(told.first()).toBeVisible();
    expect(await drawn(page)).toEqual(START);
    await page.keyboard.press('Escape');
  }
  await settled(page);
  expect(await page.evaluate(() => window.sent)).toEqual([]);
  // What is in the topic is a guest's to delete as anywhere.
  await select(page, 'audit');
  await page.keyboard.press('Delete');
  await expect.poll(() => drawn(page)).toEqual(without('audit'));
});

test('letters being composed at both ends of a topic keep Enter and Backspace', async ({
  page,
}) => {
  await mount(page);
  const ime = await page.context().newCDPSession(page);
  const compose = async (id: string, key: string, before: string, after: string) => {
    await caretIn(page, id, key);
    await ime.send('Input.imeSetComposition', { text: 'ㄓㄨ', selectionStart: 2, selectionEnd: 2 });
    for (const [name, code] of [
      ['Backspace', 8],
      ['Enter', 13],
    ] as const) {
      const init = {
        key: name,
        code: name,
        windowsVirtualKeyCode: 229,
        nativeVirtualKeyCode: code,
      };
      await ime.send('Input.dispatchKeyEvent', { type: 'rawKeyDown', ...init });
      await ime.send('Input.dispatchKeyEvent', { type: 'keyUp', ...init });
    }
    await ime.send('Input.insertText', { text: '中' });
    await settled(page);
    expect(await text(page, id)).toBe(`${before}中${after}`);
    expect(await drawn(page)).toEqual(START);
  };
  await compose('billing', textEnd, 'Billing', '');
  await compose('billing', textStart, '', 'Billing中');
  await compose('deep', textEnd, 'Two levels down.', '');
  await compose('other', textStart, '', 'Other work');
});

test('an archived topic is selected as one line, by the keys and by a click, and takes no letters', async ({
  page,
}) => {
  await mount(page);
  await caretIn(page, 'outside', textEnd);
  await page.keyboard.press('ArrowDown');
  await expect.poll(() => selected(page)).toEqual(['old']);
  await expect(editor(page)).toHaveCount(0);
  await page.keyboard.press('ArrowUp');
  await expect(editor(page)).toHaveText('Not in any topic.');
  await block(page, 'old').getByText('Earlier plan', { exact: true }).click();
  await expect(block(page, 'old').locator('[contenteditable="true"]')).toHaveCount(0);
  await page.keyboard.type('x');
  await settled(page);
  expect(await text(page, 'old')).toBe('Earlier plan');
  expect(await drawn(page)).toEqual(START);
});

test('the pointer that goes from a block in a topic up to its title gets the handle of the topic', async ({
  page,
}) => {
  await mount(page);
  const handle = (id: string) => block(page, id).locator('> [data-slot="block-handle"]');
  await block(page, 'invoice').getByText('Send the invoices').hover();
  await expect(handle('invoice')).toBeVisible();
  await block(page, 'billing').getByText('Billing', { exact: true }).hover();
  await expect(handle('billing')).toBeVisible();
  await expect(handle('invoice')).toHaveCount(0);
});

for (const width of [1440, 390])
  test(`marking a heading as a topic says so, and its Undo takes back only that, at ${width}`, async ({
    page,
  }) => {
    await mount(page, width);
    const handle = async (item: string) => {
      await select(page, 'search');
      await page.keyboard.press('Shift+F10');
      await page.getByRole('menuitem', { name: item }).click();
    };
    const line = page.getByText('Marked as topic', { exact: true });
    const marked = async () => {
      await handle('Mark as topic');
      await expect(page.getByRole('dialog')).toHaveCount(0);
      await expect(line).toBeVisible();
      await expect.poll(() => drawn(page)).toContain('search/find');
    };
    // The title stands at the bottom, where the line comes.
    await block(page, 'search').evaluate((node) => {
      document.body.style.paddingBlock = '100vh';
      node.scrollIntoView({ block: 'end' });
    });
    await marked();
    const at = async (what: ReturnType<Page['locator']>) => (await what.boundingBox())!;
    const title = await at(block(page, 'search').getByRole('heading', { level: 2 }).first());
    expect(title.y + title.height).toBeLessThanOrEqual((await at(line)).y);
    expect(title.y).toBeGreaterThan(0);
    await page.getByRole('button', { name: /^Undo/ }).click();
    await expect.poll(() => drawn(page)).toEqual(START);
    await expect(line).toHaveCount(0);

    // Typing after it is the latest step, so the line goes: its Undo would take back the letters.
    await marked();
    await caretIn(page, 'intro', textEnd);
    await page.keyboard.type('x');
    await expect(line).toHaveCount(0);
    await page.keyboard.press('Escape');
    await page.keyboard.press(undo);
    await expect.poll(() => drawn(page)).toContain('search/find');
    await page.keyboard.press(undo);
    await expect.poll(() => drawn(page)).toEqual(START);
  });

for (const [width, theme] of [
  [390, 'light'],
  [390, 'dark'],
  [1440, 'light'],
  [1440, 'dark'],
] as const)
  test(`"Updated just now" stays clear of the handle at ${width} ${theme} (#9558)`, async ({
    page,
  }) => {
    await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
    await mount(page, width);
    // Where the note is, from the right end of its block, and the handle's box when it shows.
    const places = (id: string) =>
      block(page, id).evaluate((node) => {
        const box = node.getBoundingClientRect();
        const note = getComputedStyle(node, '::after');
        const handle = [...node.children].find((child) => child.matches('.tmt-block-handle'));
        const at = handle?.getBoundingClientRect();
        const right = box.right - parseFloat(note.right);
        return {
          note: { right: Math.round(right), left: Math.round(right - parseFloat(note.width)) },
          handle: at?.width ? { left: Math.round(at.left), right: Math.round(at.right) } : null,
          box: { left: Math.round(box.left), right: Math.round(box.right) },
        };
      });
    const change = async (id: string, turn: number) => {
      await page.evaluate(
        ([id, turn]) => {
          const text = window.serveText(id as string)!;
          window.agentReplace(id as string, text, `${text.replace(/ \d$/, '')} ${turn}`);
        },
        [id, turn] as const,
      );
      await expect(block(page, id)).toHaveAttribute('data-recent-update', 'Updated just now');
    };
    for (const id of ['intro', 'billing']) {
      await page.mouse.move(0, 0);
      await change(id, 1);
      const without = await places(id);
      expect(without.handle).toBeNull();
      await block(page, id).locator('h2, p').first().click();
      await page.keyboard.press('Escape');
      // A topic is selected with all it holds.
      await expect.poll(async () => (await selected(page))[0]).toBe(id);
      await change(id, 2);
      const both = await places(id);
      expect(both.handle).not.toBeNull();
      expect(both.note).toEqual(without.note);
      expect(both.note.left).toBeGreaterThanOrEqual(both.box.left);
      // With a gutter the handle is in it and the note stays at the block's end.
      if (width === 390) expect(both.note.right).toBeLessThanOrEqual(both.handle!.left - 4);
      else {
        expect(both.handle!.right).toBeLessThanOrEqual(both.box.left);
        expect(both.note.right).toBe(both.box.right);
      }
      await reviewScreenshot(page, `9558-${id}-${width}-${theme}.png`);
      await page.keyboard.press('Escape');
    }
  });
