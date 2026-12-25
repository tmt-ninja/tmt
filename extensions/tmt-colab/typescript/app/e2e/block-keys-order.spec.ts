import { expect, test, type Page } from '@playwright/test';

// #9280: a key takes effect once, in the order it was pressed, however long the saves before it take.
async function open(page: Page, width: number) {
  await page.setViewportSize({ width, height: 900 });
  await page.goto('/');
  await page.evaluate(async () => {
    const path = '/test/structured-page-browser.tsx';
    (await import(path)).mount('plan');
  });
  const host = page.locator('#structured-page-fixture');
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
      await page.evaluate(() => window.refuseBatch('missing'));
      await page.keyboard.press('Enter');
      await page.keyboard.type('three');
      await page.keyboard.press('Enter');
      await page.keyboard.type('four');
      await expect.poll(() => drawn(page, 1)).toEqual(['Ship the stack.threefour']);
      await page.keyboard.type('!');
      await expect
        .poll(() => page.evaluate(() => window.serveText('p')))
        .toBe('Ship the stack.threefour!');
      await expect(page.locator('#structured-page-fixture [data-block-id]')).toHaveCount(4);
    });

    // A change that is refused with others behind it (#9280): nothing typed is lost, it comes back in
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

/** Keys at random, the same for the same seed. Every letter is another one. */
function script(seed: number, keys: readonly string[], length: number): string[] {
  let state = seed;
  const next = (below: number) => {
    state = (state * 1103515245 + 12345) % 2147483648;
    return Math.floor((state / 2147483648) * below);
  };
  let letter = 0x4e00;
  return Array.from({ length }, () =>
    next(2) ? String.fromCodePoint(letter++) : keys[next(keys.length)]!,
  );
}
const press = (page: Page, key: string) =>
  key === 'Paste'
    ? page.evaluate(() => {
        const clipboardData = new DataTransfer();
        clipboardData.setData('text/plain', '甲乙\n\n丙丁');
        document.activeElement!.dispatchEvent(
          new ClipboardEvent('paste', { clipboardData, bubbles: true, cancelable: true }),
        );
      })
    : key.length === 1
      ? page.keyboard.insertText(key)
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

test('Backspace right after End deletes at the end', async ({ page }) => {
  await open(page, 1440);
  await page.keyboard.press('Home');
  await page.keyboard.insertText('1');
  // Both keys before the browser tells of the caret's move.
  await page.evaluate(() => {
    const editor = document.activeElement!;
    getSelection()!.selectAllChildren(editor);
    getSelection()!.collapseToEnd();
    editor.dispatchEvent(
      new KeyboardEvent('keydown', {
        key: 'Backspace',
        code: 'Backspace',
        keyCode: 8,
        bubbles: true,
        cancelable: true,
      }),
    );
  });
  await expect.poll(() => drawn(page, 1)).toEqual(['1Ship the stack']);
});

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
    const keys = script(
      seed,
      [
        ...['Enter', 'Enter', 'Backspace', 'Home', 'End'],
        ...['ControlOrMeta+z', 'ControlOrMeta+Shift+z', ...more],
      ],
      40,
    );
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
