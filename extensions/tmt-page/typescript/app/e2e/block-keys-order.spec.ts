import { expect, test, type Page } from '@playwright/test';

// #9308: a key takes effect once, in the order it was pressed, however long the saves before it take.
async function open(page: Page, width: number, content: 'plan' | 'spec' = 'plan') {
  await page.setViewportSize({ width, height: 900 });
  await page.goto('/');
  await page.evaluate(async (content) => {
    const path = '/test/structured-page-browser.tsx';
    (await import(path)).mount(content);
  }, content);
  const host = page.locator('#structured-page-fixture');
  if (content === 'spec') return host;
  await host.locator('[data-block-id="p"]').click();
  await page.keyboard.press('End');
  return host;
}
/** The page's texts from the paragraph "p" on: as many as are given. */
const drawn = (page: Page, count: number) =>
  page.evaluate((count) => {
    const blocks = [
      ...document.querySelectorAll<HTMLElement>('#structured-page-fixture [data-block-id]'),
    ];
    const at = blocks.findIndex((block) => block.dataset.blockId === 'p');
    return blocks.slice(at, at + count).map((block) => block.innerText.trim());
  }, count);
/** Every text that the paragraph "p" shows from now on, until the returned function reads them. */
async function watch(page: Page) {
  await page.evaluate(() => {
    const block = document.querySelector<HTMLElement>(
      '#structured-page-fixture [data-block-id="p"]',
    )!;
    const texts = [block.innerText.trim()];
    new MutationObserver(() => texts.push(block.innerText.trim())).observe(block, {
      childList: true,
      subtree: true,
      characterData: true,
    });
    Object.assign(window, { shownTexts: texts });
  });
  return () => page.evaluate(() => (window as unknown as { shownTexts: string[] }).shownTexts);
}
const held = (page: Page, count: number) =>
  expect.poll(() => page.evaluate(() => window.heldCommits())).toBeGreaterThanOrEqual(count);

for (const width of [1440, 390]) {
  test.describe(`with a save on its way at ${width}`, () => {
    test('each Enter makes its line at once, and every letter stays in its own', async ({
      page,
    }) => {
      await open(page, width);
      await page.evaluate(() => window.holdServe(true));
      await page.keyboard.type(' One');
      await held(page, 1);
      await page.keyboard.type(' two');
      await page.keyboard.press('Enter');
      await page.keyboard.type('three');
      await page.keyboard.press('Enter');
      await page.keyboard.press('Enter');
      await page.keyboard.type('four');
      const lines = ['Ship the stack. One two', 'three', '', 'four'];
      // Nothing is answered yet, and the page shows all of it.
      expect(await drawn(page, 4)).toEqual(lines);
      // The typing timer has run out behind them.
      await page.waitForTimeout(1200);
      await page.evaluate(() => window.holdServe(false));
      await page.evaluate(() => window.settleEdits());
      await expect.poll(() => drawn(page, 4)).toEqual(lines);
      expect(await page.evaluate(() => window.serveText('p'))).toBe(lines[0]);
      await page.keyboard.type('!');
      await expect.poll(() => drawn(page, 4)).toEqual([...lines.slice(0, 3), 'four!']);
    });

    // #9445: the page's view from before this tab's own change is nobody's new change.
    test('words taken back from another block stay away while its text is typed on', async ({
      page,
    }) => {
      const host = await open(page, width);
      const editor = host.locator('[data-block-id="p"] [contenteditable="true"]');
      await page.keyboard.type(' One');
      await page.waitForTimeout(1100); // a pause ends the step
      await page.keyboard.type(' Two');
      await expect
        .poll(() => page.evaluate(() => window.serveText('p')))
        .toBe('Ship the stack. One Two');
      await host.locator('[data-block-id="t"]').getByText('Review').click();
      await page.keyboard.press('End');
      await page.keyboard.type(' soon');
      await expect.poll(() => page.evaluate(() => window.serveText('t'))).toBe('Review soon');
      await page.evaluate(() => window.settleEdits());

      await page.evaluate(() => window.holdServe(true));
      await page.keyboard.press('ControlOrMeta+z');
      await page.keyboard.press('ControlOrMeta+z');
      await host.locator('[data-block-id="p"]').click();
      await expect(editor).toHaveText('Ship the stack. One');
      await page.keyboard.press('End');
      const seen = await watch(page);
      await page.keyboard.type(' Th');
      await held(page, 1);
      // The first undo is saved, and its view still has " Two"; the second one is on its way.
      await page.evaluate(() => {
        window.holdServe(false);
        window.holdServe(true);
      });
      await expect.poll(() => page.evaluate(() => window.serveText('t'))).toBe('Review');
      await page.keyboard.type('ree');
      await held(page, 1);
      await page.evaluate(() => window.holdServe(false));
      await page.evaluate(() => window.settleEdits());
      await expect
        .poll(() => page.evaluate(() => window.serveText('p')))
        .toBe('Ship the stack. One Three');
      await expect(editor).toHaveText('Ship the stack. One Three');
      expect((await seen()).filter((text) => text.includes('Two'))).toEqual([]);
      // What was typed is one step.
      await page.keyboard.press('ControlOrMeta+z');
      await expect(editor).toHaveText('Ship the stack. One');
    });

    test('typed letters stay in sight when their block is left and opened again', async ({
      page,
    }) => {
      const host = await open(page, width);
      const editor = host.locator('[data-block-id="p"] [contenteditable="true"]');
      await page.evaluate(() => window.holdServe(true));
      await page.keyboard.type(' One');
      await host.locator('[data-block-id="t"]').getByText('Review').click();
      await host.locator('[data-block-id="p"]').click();
      await expect(editor).toHaveText('Ship the stack. One');
      await page.keyboard.press('End');
      const seen = await watch(page);
      await held(page, 1);
      // Somebody writes in another block: this view does not have " One" yet.
      await page.evaluate(() => window.agentReplace('t', 'Review', 'Check'));
      await expect(host.locator('[data-block-id="t"]')).toContainText('Check');
      await page.keyboard.type(' two');
      await page.evaluate(() => window.agentReplace('p', 'Ship', 'Merge'));
      await page.evaluate(() => window.holdServe(false));
      await page.evaluate(() => window.settleEdits());
      await expect
        .poll(() => page.evaluate(() => window.serveText('p')))
        .toBe('Merge the stack. One two');
      await expect(editor).toHaveText('Merge the stack. One two');
      expect((await seen()).filter((text) => !text.includes(' One'))).toEqual([]);
    });

    // #9376: the new line waits for its save, and its place is after a line that is gone.
    test('a line typed after an Enter stays when somebody deletes the line above it', async ({
      page,
    }) => {
      await open(page, width);
      await page.evaluate(() => window.holdServe(true));
      await page.keyboard.press('Enter');
      await page.keyboard.type('two');
      await held(page, 1);
      await page.evaluate(() => window.agentBatch([{ op: 'delete', id: 'p' }]));
      await expect(page.locator('#structured-page-fixture [data-block-id="p"]')).toHaveCount(0);
      await page.keyboard.type(' three');
      await page.keyboard.press('Enter');
      await page.keyboard.type('four');
      const lines = () =>
        page.locator('#structured-page-fixture [data-block-id]').filter({ hasText: /^(two|four)/ });
      await expect(lines()).toHaveText(['two three', 'four']);
      await page.evaluate(() => window.holdServe(false));
      await page.evaluate(() => window.settleEdits());
      await page.keyboard.type('!');
      await expect(lines()).toHaveText(['two three', 'four!']);
      await page.evaluate(() => window.settleEdits());
      const stored = await page.evaluate(() =>
        window.serveOrder().map((id) => window.serveText(id)),
      );
      expect(stored.filter((text) => text?.match(/^(two|four)/))).toEqual(['two three', 'four!']);
    });

    test('Backspace right after Enter takes the line back', async ({ page }) => {
      await open(page, width);
      await page.evaluate(() => window.holdServe(true));
      await page.keyboard.type(' One');
      await held(page, 1);
      await page.keyboard.press('Enter');
      await page.keyboard.press('Backspace');
      await page.keyboard.type('+');
      expect(await drawn(page, 1)).toEqual(['Ship the stack. One+']);
      await page.evaluate(() => window.holdServe(false));
      await page.evaluate(() => window.settleEdits());
      await expect
        .poll(() => page.evaluate(() => window.serveText('p')))
        .toBe('Ship the stack. One+');
      await expect(page.locator('#structured-page-fixture [data-block-id]')).toHaveCount(4);
    });

    test('a refused Enter gives the text of all its lines back', async ({ page }) => {
      await open(page, width);
      // The answer waits until all is typed: an Enter after it would make a line of its own.
      await page.evaluate(() => window.holdServe(true));
      await page.evaluate(() => window.refuseBatch('missing', 1, true));
      await page.keyboard.press('Enter');
      await page.keyboard.type('three');
      await page.keyboard.press('Enter');
      await page.keyboard.type('four');
      await page.evaluate(() => window.holdServe(false));
      await expect.poll(() => drawn(page, 1)).toEqual(['Ship the stack.threefour']);
      await page.keyboard.type('!');
      await expect
        .poll(() => page.evaluate(() => window.serveText('p')))
        .toBe('Ship the stack.threefour!');
      await expect(page.locator('#structured-page-fixture [data-block-id]')).toHaveCount(4);
    });

    // A change that is refused with others behind it (#9308): nothing typed is lost, it comes back in
    // order, and the person hears of it once.
    const settled = async (page: Page, texts: string[], blocks: number) => {
      await expect.poll(() => drawn(page, texts.length)).toEqual(texts);
      await page.evaluate(() => window.settleEdits());
      expect(await page.evaluate(() => window.serveText('p'))).toBe(texts[0]);
      expect(await drawn(page, texts.length)).toEqual(texts);
      await expect(page.locator('#structured-page-fixture [data-block-id]')).toHaveCount(blocks);
    };
    const behind = async (page: Page, refuse = true) => {
      await open(page, width);
      await page.evaluate(() => window.holdServe(true));
      await page.keyboard.type(' One');
      await held(page, 1);
      // The next one that goes out, which is made below.
      if (refuse) await page.evaluate(() => window.refuseBatch('missing'));
    };
    const answer = (page: Page) => page.evaluate(() => window.holdServe(false));

    test('a refused Enter behind a save gives every later line back', async ({ page }) => {
      await behind(page);
      await page.keyboard.press('Enter');
      await page.keyboard.type('two ');
      await page.waitForTimeout(400);
      await page.keyboard.type('three ');
      await page.keyboard.press('Enter');
      await page.keyboard.type('four');
      await page.waitForTimeout(400);
      await answer(page);
      await settled(page, ['Ship the stack. Onetwo three four'], 4);
      await expect(page.locator('[data-slot="block-toast"]')).toHaveCount(1);
      await page.keyboard.type('!');
      await settled(page, ['Ship the stack. Onetwo three four!'], 4);
    });

    // #9363: the refusal of a line's text comes when an Enter took the editor on already.
    const leftBehind = async (page: Page) => {
      await behind(page);
      await page.keyboard.type(' two');
      // The typing timer runs out: the text waits as a change of its own, before the Enter.
      await page.waitForTimeout(1200);
      await page.keyboard.press('Enter');
      await page.keyboard.type('three');
    };

    /** Only the first save is answered; what was going to be refused is, and the next one waits. */
    const answerOne = async (page: Page) => {
      await page.evaluate(() => {
        window.holdServe(false);
        window.holdServe(true);
      });
      await held(page, 1);
    };

    test('a line whose text is refused after the Enter goes once more by itself', async ({
      page,
    }) => {
      await leftBehind(page);
      await answer(page);
      await settled(page, ['Ship the stack. One two', 'three'], 5);
      await expect(page.locator('[data-slot="block-toast"]')).toHaveCount(0);
    });

    test('a refusal that comes when the page is closed ends the wait, and its draft stays', async ({
      page,
    }) => {
      await leftBehind(page);
      const ended = page.evaluate(() => window.settleEdits().then(() => 'ended'));
      await page.evaluate(() => window.closePage());
      await answer(page);
      expect(await ended).toBe('ended');
      expect(await page.evaluate(() => window.blockDrafts().map(({ value }) => value))).toContain(
        'Ship the stack. One two',
      );
    });

    test('a line that is refused again after the Enter is told, and its draft stays', async ({
      page,
    }) => {
      await leftBehind(page);
      await answerOne(page);
      await page.evaluate(() => window.refuseBatch('unavailable'));
      await answer(page);
      const toast = page.locator('[data-slot="block-toast"]');
      await expect(toast).toHaveCount(1);
      // A tab closed now offers it when the page is opened again.
      expect(await page.evaluate(() => window.blockDrafts().map(({ value }) => value))).toContain(
        'Ship the stack. One two',
      );
      await toast.getByRole('button', { name: 'Retry' }).click();
      await settled(page, ['Ship the stack. One two', 'three'], 5);
      expect(await page.evaluate(() => window.blockDrafts())).toEqual([]);
    });

    test('a refused text that Backspace joined, or a paste went on from, is not lost', async ({
      page,
    }) => {
      await leftBehind(page);
      await page.keyboard.press('Home');
      await page.keyboard.press('Backspace');
      await page.locator('#structured-page-fixture [data-block-id="h"]').click();
      await answer(page);
      await settled(page, ['Ship the stack. One twothree'], 4);

      await page.locator('#structured-page-fixture [data-block-id="p"]').click();
      await page.keyboard.press('End');
      await page.evaluate(() => window.holdServe(true));
      await page.keyboard.type(' four');
      await held(page, 1);
      await page.evaluate(() => window.refuseBatch('missing'));
      await page.keyboard.type(' five');
      await page.waitForTimeout(1200);
      await press(page, 'Paste');
      await page.keyboard.type('six');
      await answer(page);
      await settled(page, ['Ship the stack. One twothree four five甲乙', '丙丁six'], 5);
    });

    test('a refused Backspace gives both lines back after the person went on', async ({ page }) => {
      await open(page, width);
      await page.keyboard.press('Enter');
      await page.keyboard.type('two');
      await page.evaluate(() => window.settleEdits());
      await page.evaluate(() => window.holdServe(true));
      await page.keyboard.type(' a');
      await held(page, 1);
      await page.evaluate(() => window.refuseBatch('missing'));
      await page.keyboard.type('b');
      await page.keyboard.press('Home');
      await page.keyboard.press('Backspace');
      await page.keyboard.type('+');
      await page.locator('#structured-page-fixture [data-block-id="h"]').click();
      await answer(page);
      await settled(page, ['Ship the stack.+', 'two ab'], 5);
    });

    test('a refused cell goes once more, and a refused row comes back with its text', async ({
      page,
    }) => {
      await open(page, width, 'spec');
      const table = page.locator('#structured-page-fixture [data-block-id="table"]');
      const rows = () => page.evaluate(() => window.serveRows('table').map(({ cells }) => cells));
      await table.locator('[data-cell-row="r2"][data-cell-column="use"]').click();
      await page.keyboard.press('End');
      const before = await rows();
      await page.evaluate(() => window.refuseBatch('missing'));
      await page.keyboard.type('+');
      await page.keyboard.press('Tab');
      await expect.poll(async () => (await rows())[1]!.use).toBe(`${before[1]!.use}+`);

      await table.locator('tbody tr').last().locator('[data-cell-column]').last().click();
      await page.evaluate(() => window.refuseBatch('unavailable'));
      await page.keyboard.press('Tab');
      await page.keyboard.type('new');
      const retry = page
        .locator('[data-slot="block-toast"]')
        .getByRole('button', { name: 'Retry' });
      await expect(retry).toHaveCount(1);
      await expect(table.locator('tbody tr')).toHaveCount(before.length);
      await retry.click();
      await expect.poll(async () => Object.values((await rows()).at(-1) ?? {})).toContain('new');
    });

    test('a refused Enter that Backspace took back leaves the letters once', async ({ page }) => {
      await behind(page);
      await page.keyboard.press('Enter');
      await page.keyboard.type('two');
      await page.keyboard.press('Home');
      await page.keyboard.press('Backspace');
      await page.keyboard.type('+');
      await answer(page);
      await settled(page, ['Ship the stack. One+two'], 4);
    });

    test('a refused Enter gives the lines back after the person went on elsewhere', async ({
      page,
    }) => {
      await behind(page);
      await page.keyboard.press('Enter');
      await page.keyboard.type('two');
      await page.keyboard.press('Enter');
      await page.keyboard.type('three');
      await page.locator('#structured-page-fixture [data-block-id="h"]').click();
      await answer(page);
      await settled(page, ['Ship the stack. Onetwothree'], 4);
      await expect(
        page.locator('#structured-page-fixture [data-block-id="h"] [contenteditable="true"]'),
      ).toBeFocused();
    });

    test('many lines behind one save go out in a few batches, and all of them arrive', async ({
      page,
    }) => {
      await behind(page, false);
      const lines = Array.from({ length: 20 }, (_, n) => `line ${n}`);
      for (const line of lines) {
        await page.keyboard.press('Enter');
        await page.keyboard.type(line);
      }
      const texts = ['Ship the stack. One', ...lines];
      expect(await drawn(page, texts.length)).toEqual(texts);
      const before = await page.evaluate(() => window.attempts.length);
      await answer(page);
      await settled(page, texts, 4 + lines.length);
      // At most eight wait, and typing that rests after them is one more.
      expect(await page.evaluate(() => window.attempts.length)).toBeLessThanOrEqual(before + 9);
    });

    test('Enter after bold and after a link keep their marks and lose nothing', async ({
      page,
    }) => {
      await open(page, width);
      await page.evaluate(() => window.holdServe(true));
      await page.keyboard.type(' One');
      await held(page, 1);
      await page.keyboard.type(' **two**');
      await page.keyboard.press('Enter');
      await page.keyboard.type('https://example.com');
      await page.keyboard.press('Enter');
      await page.keyboard.type('four');
      await page.evaluate(() => window.holdServe(false));
      const lines = ['Ship the stack. One two', 'https://example.com', 'four'];
      await expect.poll(() => drawn(page, 3)).toEqual(lines);
      await page.evaluate(() => window.settleEdits());
      await expect.poll(() => page.evaluate(() => window.serveText('p'))).toBe(lines[0]);
      expect(await drawn(page, 3)).toEqual(lines);
    });
  });
}

// The page draws a stored change on top for five seconds, then goes by its view. The line that an
// Enter made is in neither for a while here, with the caret in it.
test('a line that the page does not show yet keeps the caret, and what is typed in it', async ({
  page,
}) => {
  await open(page, 1440);
  await page.evaluate(() => window.delayViews(8_000));
  await page.keyboard.press('Enter');
  await page.keyboard.type('two');
  const line = page.locator('#structured-page-fixture [data-block-id]').filter({ hasText: 'two' });
  const id = await line.getAttribute('data-block-id');
  await expect.poll(() => page.evaluate(() => window.sent.length)).toBeGreaterThan(0);
  await page.waitForTimeout(5_600);
  await page.keyboard.type(' three');
  await expect(line).toHaveText('two three');
  await expect(line.locator('[contenteditable="true"]')).toBeFocused();
  await expect.poll(() => page.evaluate((id) => window.serveText(id!), id)).toBe('two three');
  await expect(line).toHaveText('two three');
  await expect(page.locator('#structured-page-fixture [data-block-id]')).toHaveCount(5, {
    timeout: 12_000,
  });
});

const LETTERS = 'abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ';
/** Keys at random, the same for the same seed. Every letter is another one, and has a key: on a Mac
 * Lexical drops text that comes right after Backspace with no key of its own (#9455). */
function script(seed: number, keys: readonly string[], length: number): string[] {
  let state = seed;
  const next = (below: number) => {
    state = (state * 1103515245 + 12345) % 2147483648;
    return Math.floor((state / 2147483648) * below);
  };
  let letter = 0;
  return Array.from({ length }, () => (next(2) ? LETTERS[letter++]! : keys[next(keys.length)]!));
}
const ANY = [
  'Enter',
  'Enter',
  'Backspace',
  'Home',
  'End',
  'ControlOrMeta+z',
  'ControlOrMeta+Shift+z',
];
const press = (page: Page, key: string) =>
  key === 'Paste'
    ? page.evaluate(() => {
        const clipboardData = new DataTransfer();
        clipboardData.setData('text/plain', '甲乙\n\n丙丁');
        document.activeElement!.dispatchEvent(
          new ClipboardEvent('paste', { clipboardData, bubbles: true, cancelable: true }),
        );
      })
    : page.keyboard.press(key);
/** All the texts of the page, as drawn and as stored. */
const texts = async (page: Page) => {
  await page.evaluate(() => window.settleEdits());
  const both = () =>
    page.evaluate(() =>
      [...document.querySelectorAll<HTMLElement>('#structured-page-fixture [data-block-id]')].map(
        (block) => ({
          drawn: block.innerText.trim(),
          stored: (window.serveText(block.dataset.blockId!) ?? '').trim(),
        }),
      ),
    );
  await expect
    .poll(async () => (await both()).filter(({ drawn, stored }) => stored && drawn !== stored))
    .toEqual([]);
  return (await both()).map(({ drawn }) => drawn);
};

for (const [seed, more] of [
  [3, []],
  [17, []],
  [29, []],
  [58, []],
  [8, ['Tab', 'Shift+Tab', 'Paste']],
  [36, ['Tab', 'Shift+Tab', 'Paste']],
] as [number, string[]][])
  test(`random keys ${seed} leave the same page with and without a wait between them`, async ({
    page,
  }) => {
    const keys = script(seed, [...ANY, ...more], 40);
    const play = async (waits: boolean) => {
      await open(page, 1440);
      for (const [n, key] of keys.entries()) {
        if (!waits && n % 10 === 0)
          await page.evaluate((hold) => window.holdServe(hold), n % 20 === 0);
        await press(page, key);
        if (waits) await page.evaluate(() => window.settleEdits());
      }
      await page.evaluate(() => window.holdServe(false));
      return texts(page);
    };
    const expected = await play(true);
    expect(await play(false), keys.join(' ')).toEqual(expected);
  });

for (const seed of [5, 23, 41, 77])
  test(`random keys ${seed} lose and repeat no letter through refusals and a reconnect`, async ({
    page,
  }) => {
    const keys = script(seed, ['Enter', 'Enter', 'Home', 'End'], 40);
    await open(page, 1440);
    const before = (await texts(page)).join('');
    for (const [n, key] of keys.entries()) {
      if (n % 10 === 0) await page.evaluate((hold) => window.holdServe(hold), n % 20 === 0);
      if (n === 7 || n === 31) await page.evaluate(() => window.refuseBatch('missing'));
      if (n === 18 || n === 24) await page.evaluate((away) => window.reconnect(away), n === 18);
      await press(page, key);
    }
    await page.evaluate(() => window.holdServe(false));
    const sorted = (text: string) => [...text.replace(/\s/g, '')].sort().join('');
    const typed = keys.filter((key) => key.length === 1).join('');
    expect(sorted((await texts(page)).join('')), keys.join(' ')).toBe(sorted(before + typed));
  });
