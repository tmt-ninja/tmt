import { readFileSync } from 'node:fs';
import { expect, test, type Page } from '@playwright/test';

// Agents' locks on blocks (#8722): what a person sees, and that nothing on the page moves for it.
const fixture = '/test/ask-page-browser.tsx';
const { record } = JSON.parse(
  readFileSync(new URL('../../../contracts/vectors/edit-lock-v1.json', import.meta.url), 'utf8'),
);
const run = (page: Page, method: string, argument?: unknown) =>
  page.evaluate(
    async ({ fixture, method, argument }) => (await import(fixture))[method](argument),
    { fixture, method, argument },
  );
const lock = (
  blocks: string[],
  { agent = 1, name = 'gui-claude', revision = '1', released = false } = {},
) => ({
  ...record,
  revision,
  released,
  lockId: `40000000-0000-4000-8000-${String(agent).padStart(12, '0')}`,
  holder: { id: `50000000-0000-7000-8000-${String(agent).padStart(12, '0')}`, name },
  target: { blocks },
});

/** Opens a page of blocks and returns their IDs in page order. */
async function open(page: Page, sections = 6, editOutlineText = false): Promise<string[]> {
  await page.route('**/sdk/mount', (route) => route.fulfill({ status: 204 }));
  await page.goto('/test/ask-page-browser.html');
  await run(page, 'mount', {
    structured: true,
    structuredOutline: true,
    editOutlineText,
    outlineSections: sections,
  });
  await expect(
    page.getByRole('heading', { name: `Section ${sections}`, exact: true }),
  ).toBeAttached();
  await page.evaluate(() => {
    const shifts: string[] = [];
    Object.assign(window, { shifts });
    new PerformanceObserver((list) => {
      for (const entry of list.getEntries()) {
        const { value, sources } = entry as PerformanceEntry & {
          value: number;
          sources: { node?: Node }[];
        };
        shifts.push(
          `${value}: ${sources.map(({ node }) => (node as Element | null)?.className ?? node?.textContent).join(', ')}`,
        );
      }
    }).observe({ type: 'layout-shift' });
  });
  return page
    .locator('[data-block-id]')
    .evaluateAll((all) => all.map((node) => (node as HTMLElement).dataset.blockId!));
}
const places = (page: Page) =>
  page.evaluate(() => ({
    scroll: scrollY,
    height: document.documentElement.scrollHeight,
    width: document.documentElement.scrollWidth,
    blocks: [...document.querySelectorAll('[data-block-id]')].map((node) => {
      const { left, top, width, height } = node.getBoundingClientRect();
      return [left, top, width, height];
    }),
  }));
const shifts = (page: Page) =>
  page.evaluate(() => (window as unknown as { shifts: string[] }).shifts);
const frames = (page: Page) => page.getByTestId('block-lock');
const label = (page: Page) => page.locator('.block-lock-who');
/** Each agent's name is on screen once: on its first region in sight, or in the label while none is.
 * The names are all in the clear. */
async function namesApart(page: Page, agents: string[]) {
  const names = await page.locator('.block-lock-who, .block-lock-chip:visible').all();
  const said = (await Promise.all(names.map((name) => name.innerText()))).join(' ');
  for (const agent of agents) expect(said.split(agent), agent).toHaveLength(2);
  expect(names.length).toBeGreaterThan(0);
  const boxes = await Promise.all(names.map(async (name) => (await name.boundingBox())!));
  for (const [at, a] of boxes.entries())
    for (const b of boxes.slice(at + 1))
      expect(
        a.x + a.width <= b.x ||
          b.x + b.width <= a.x ||
          a.y + a.height <= b.y ||
          b.y + b.height <= a.y,
      ).toBe(true);
}
for (const width of [1440, 390])
  test(`locked blocks are framed with the agent's name and move nothing at ${width}`, async ({
    page,
  }, info) => {
    await page.setViewportSize({ width, height: 900 });
    const ids = await open(page);
    const before = await places(page);
    // One lock is one region: the free block between its blocks belongs to it (#8818).
    await run(page, 'setEditLocks', [lock([ids[0], ids[1], ids[3]])]);
    await expect(frames(page)).toHaveCount(1);
    await expect(frames(page).first()).toContainText('gui-claude');
    await expect(label(page)).toHaveCount(0);
    for (const [index, covered] of [[0, ids.slice(0, 4)]] as const) {
      const frame = (await frames(page).nth(index).boundingBox())!;
      for (const id of covered) {
        const box = (await page.locator(`[data-block-id="${id}"]`).boundingBox())!;
        expect(frame.y).toBeLessThan(box.y);
        expect(frame.y + frame.height).toBeGreaterThan(box.y + box.height);
        expect(frame.x).toBeLessThanOrEqual(box.x);
        expect(frame.x + frame.width).toBeGreaterThanOrEqual(box.x + box.width);
      }
    }
    await namesApart(page, ['gui-claude']);
    expect(await places(page)).toEqual(before);
    await page.screenshot({ path: info.outputPath(`locked-${width}.png`) });
    // The lock grows, a second agent joins, and both let go.
    await run(page, 'setEditLocks', [
      lock(ids.slice(0, 4), { revision: '2' }),
      lock([ids[5]], { agent: 2, name: 'gui-codex' }),
    ]);
    await expect(frames(page)).toHaveCount(2);
    const tones = await frames(page).evaluateAll((all) =>
      all.map((node) => getComputedStyle(node).borderTopColor),
    );
    expect(new Set(tones).size).toBe(2);
    expect(await places(page)).toEqual(before);
    await namesApart(page, ['gui-claude', 'gui-codex']);
    await page.screenshot({ path: info.outputPath(`two-agents-${width}.png`) });
    await run(page, 'setEditLocks', [
      lock(ids.slice(0, 4), { revision: '3', released: true }),
      lock([ids[5]], { agent: 2, name: 'gui-codex', revision: '2', released: true }),
    ]);
    await expect(frames(page)).toHaveCount(0);
    expect(await places(page)).toEqual(before);
    expect(await shifts(page)).toEqual([]);
  });

test('a click in a locked block asks once, and typing is never held back', async ({
  page,
}, info) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const ids = await open(page);
  await run(page, 'setEditLocks', [lock([ids[1]])]);
  await expect(frames(page)).toHaveCount(1);
  const target = page.locator(`[data-block-id="${ids[1]}"]`);
  await target.click({ position: { x: 200, y: 20 } });
  const question = page.getByRole('group', { name: 'gui-claude is changing this' });
  await expect(question).toBeVisible();
  await page.screenshot({ path: info.outputPath('question.png') });
  await question.getByRole('button', { name: 'Edit anyway' }).click();
  await expect(question).toHaveCount(0);
  await target.click({ position: { x: 240, y: 20 } });
  await expect(question).toHaveCount(0);
});

for (const width of [1440, 390]) {
  for (const action of ['unlocked', 'click', 'Enter', 'visitor'] as const) {
    test(`QA-071 immediate typing at ${width} with ${action}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 });
      let id: string;
      if (action === 'visitor') {
        // Visitor pages receive no agent lock frames. They must take the first key directly.
        await page.goto('/test/guest-browser.html');
        id = await page.evaluate(() => window.guestPage.blocks.intro);
      } else {
        id = (await open(page, 4, true))[1]!;
        if (action !== 'unlocked') {
          await run(page, 'setEditLocks', [lock([id])]);
          await expect(frames(page)).toHaveCount(1);
        }
      }
      const block = page.locator(`[data-block-id="${id}"]`);
      await block.click({ position: { x: 76, y: 16 } });
      const editor = block.locator('[contenteditable="true"]');
      await expect(editor).toBeFocused();
      const { before, offset } = await editor.evaluate((node) => {
        const selection = getSelection()!;
        const prefix = document.createRange();
        prefix.setStart(node, 0);
        prefix.setEnd(selection.focusNode!, selection.focusOffset);
        return { before: node.textContent!, offset: prefix.toString().length };
      });
      expect(offset).toBeGreaterThan(0);
      expect(offset).toBeLessThan(before.length);
      const edit = page.getByRole('button', { name: 'Edit anyway' });
      if (action === 'visitor' || action === 'unlocked') await expect(edit).toHaveCount(0);
      else if (action === 'click') await edit.click();
      else {
        await edit.focus();
        await page.keyboard.press('Enter');
      }
      // No refocus, extra click or readiness wait between activation and typing.
      await page.keyboard.type('NEW');
      const expected = before.slice(0, offset) + 'NEW' + before.slice(offset);
      await expect(edit).toHaveCount(0);
      expect(await editor.textContent()).toBe(expected);
      await expect(editor).toBeFocused();
      await expect
        .poll(() =>
          action === 'visitor'
            ? page.evaluate((id) => window.guestPage.text(id), id)
            : run(page, 'savedParagraph', id),
        )
        .toBe(expected);
    });
  }
}

test('who chose to wait is told when the agent is done', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const ids = await open(page);
  await run(page, 'setEditLocks', [lock([ids[1]])]);
  await expect(frames(page)).toHaveCount(1);
  await page.locator(`[data-block-id="${ids[1]}"]`).click({ position: { x: 200, y: 20 } });
  await page.getByRole('button', { name: 'Wait until it is done' }).click();
  const told = page.getByText('gui-claude is done with the blocks you waited for.');
  await expect(told).toHaveCount(0);
  await run(page, 'setEditLocks', [lock([ids[1]], { revision: '2', released: true })]);
  await expect(frames(page)).toHaveCount(0);
  await expect(told).toBeVisible();
});

test('ten quick changes read as one calm change, then as just updated', async ({ page }, info) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const ids = await open(page);
  await page.evaluate(() => {
    const seen: string[] = [];
    Object.assign(window, { seen });
    const note = () => {
      const now = [...document.querySelectorAll<HTMLElement>('[data-testid="block-lock"]')]
        .map((node) => (node.dataset.updated ? 'updated' : 'working'))
        .join(' ');
      if (now !== seen.at(-1)) seen.push(now);
      requestAnimationFrame(note);
    };
    note();
  });
  // The first lock also loads the layer.
  await run(page, 'setEditLocks', [lock([ids[1]])]);
  await expect(frames(page)).toHaveCount(1);
  let revision = 1;
  for (let change = 0; change < 10; change++) {
    const target = [ids[1 + (change % 3)]];
    await run(page, 'setEditLocks', [lock(target, { revision: String(++revision) })]);
    await run(page, 'editBlock', { id: target[0], text: `Changed ${change}` });
    await run(page, 'setEditLocks', [
      lock(target, { revision: String(++revision), released: true }),
    ]);
  }
  await page.screenshot({ path: info.outputPath('quick.png') });
  await expect(frames(page)).toHaveAttribute('data-updated', 'true');
  await expect(frames(page)).toHaveText('Updated just now · gui-claude');
  await page.screenshot({ path: info.outputPath('updated.png') });
  await expect(frames(page)).toHaveCount(0);
  await expect(page.locator('[data-recent-update]')).toHaveCount(0);
  expect(await page.evaluate(() => (window as unknown as { seen: string[] }).seen)).toEqual([
    '',
    'working',
    'updated',
    '',
  ]);
});

for (const theme of ['light', 'dark'] as const)
  test(`a frame taller than the window keeps its name in sight in ${theme}`, async ({
    page,
  }, info) => {
    await page.addInitScript((value) => localStorage.setItem('tmt-ui-theme', value), theme);
    await page.emulateMedia({ colorScheme: theme });
    await page.setViewportSize({ width: 1440, height: 500 });
    const ids = await open(page);
    await run(page, 'setEditLocks', [lock(ids.slice(0, 8))]);
    await expect(frames(page)).toHaveCount(1);
    expect((await frames(page).boundingBox())!.height).toBeGreaterThan(500);
    await page.evaluate(() => window.scrollTo(0, 700));
    await expect(frames(page).getByText('is changing this')).toBeInViewport({ ratio: 1 });
    // One name, and it stands beside the column, not on the text.
    await expect(label(page)).toBeHidden();
    const beside = async () => {
      const name = (await page.locator('.block-lock-chip').boundingBox())!;
      const frame = (await frames(page).boundingBox())!;
      return { gap: name.x - frame.x - frame.width, end: name.x + name.width };
    };
    expect((await beside()).gap).toBeGreaterThan(0);
    expect((await beside()).end).toBeLessThan(1440);
    await page.screenshot({ path: info.outputPath(`tall-${theme}.png`) });
    // Without room beside the column the name stays in the window.
    await page.setViewportSize({ width: 980, height: 500 });
    await expect.poll(async () => (await beside()).gap).toBeLessThan(0);
    await expect(page.locator('.block-lock-chip')).toBeInViewport({ ratio: 1 });
    // On a phone it stands below the outline's bar.
    await page.setViewportSize({ width: 390, height: 844 });
    await page.evaluate(() => window.scrollTo(0, 700));
    await expect
      .poll(async () => {
        const name = (await page.locator('.block-lock-chip').boundingBox())!;
        const bar = (await page.locator('.page-outline').boundingBox())!;
        return bar.y > 0 && name.y >= bar.y + bar.height;
      })
      .toBe(true);
    await expect(page.locator('.block-lock-chip')).toBeInViewport({ ratio: 1 });
    await page.screenshot({ path: info.outputPath(`tall-390-${theme}.png`) });
    await page.setViewportSize({ width: 1440, height: 500 });
    await page.evaluate(() => window.scrollTo(0, 0));
    await expect(label(page)).toHaveCount(0);
    await namesApart(page, ['gui-claude']);
  });

for (const theme of ['light', 'dark'] as const)
  for (const width of [1440, 390])
    test(`eight places far apart stay readable at ${width} in ${theme}, and the label goes to them`, async ({
      page,
    }, info) => {
      await page.setViewportSize({ width, height: 900 });
      await page.addInitScript((value) => localStorage.setItem('tmt-ui-theme', value), theme);
      await page.emulateMedia({ colorScheme: theme });
      const ids = await open(page, 36);
      const every = ids.filter((_, at) => at % 6 === 0).slice(0, 8);
      expect(every).toHaveLength(8);
      await run(page, 'setEditLocks', [
        lock(every.slice(0, 4)),
        lock(every.slice(4), { agent: 2, name: 'gui-codex' }),
      ]);
      await expect(frames(page)).toHaveCount(8);
      await expect(label(page)).toHaveText('gui-codex is changing 4 blocks');
      await namesApart(page, ['gui-claude', 'gui-codex']);
      // Each colour drawn over what is behind it, as the screen mixes them.
      const { dark, ratios } = await page.evaluate(() => {
        const context = document.createElement('canvas').getContext('2d')!;
        const pixel = (colours: string[]) => {
          for (const colour of colours) {
            context.fillStyle = colour;
            context.fillRect(0, 0, 1, 1);
          }
          return [...context.getImageData(0, 0, 1, 1).data].slice(0, 3);
        };
        const light = (rgb: number[]) => {
          const [r, g, b] = rgb.map((value) => {
            const part = value / 255;
            return part <= 0.03928 ? part / 12.92 : ((part + 0.055) / 1.055) ** 2.4;
          });
          return 0.2126 * r! + 0.7152 * g! + 0.0722 * b!;
        };
        const paper = getComputedStyle(document.body).backgroundColor;
        const text = getComputedStyle(document.querySelector('[data-block-id] p')!).color;
        const ratio = (ink: string, ...behind: string[]) => {
          const [a, b] = [light(pixel([...behind, ink])), light(pixel(behind))];
          return (Math.max(a, b) + 0.05) / (Math.min(a, b) + 0.05);
        };
        return {
          dark: light(pixel([paper])) < 0.1,
          ratios: [...document.querySelectorAll('[data-testid="block-lock"]')].flatMap((frame) => {
            const tint = getComputedStyle(frame.querySelector('.block-lock-tint')!).backgroundColor;
            const name = getComputedStyle(frame.querySelector('.block-lock-chip')!);
            return [ratio(text, paper, tint), ratio(name.color, paper, name.backgroundColor)];
          }),
        };
      });
      expect(dark).toBe(theme === 'dark');
      expect(ratios).toHaveLength(16);
      expect(Math.min(...ratios)).toBeGreaterThanOrEqual(4.5);
      await page.screenshot({ path: info.outputPath(`eight-${width}-${theme}.png`) });
      await label(page).click();
      await expect(frames(page).nth(4)).toBeInViewport();
      // Scrolling settles first: the names change while it runs.
      await expect
        .poll(() =>
          page.evaluate(async () => {
            const from = scrollY;
            for (let n = 0; n < 5; n++) await new Promise(requestAnimationFrame);
            return scrollY === from;
          }),
        )
        .toBe(true);
      await namesApart(page, ['gui-claude', 'gui-codex']);
      // No region is in sight at the end of the page: the label speaks for both, and leads back.
      await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
      await expect(label(page)).toHaveText('gui-claude and 1 more are changing 8 blocks');
      await expect(label(page)).toBeInViewport({ ratio: 1 });
      await expect(page.locator('.block-lock-chip:visible')).toHaveCount(0);
      await page.screenshot({ path: info.outputPath(`none-in-sight-${width}-${theme}.png`) });
      await label(page).click();
      await expect(page.locator('.block-lock-chip:visible').first()).toBeInViewport();
    });

for (const width of [1440, 980, 760])
  test(`the label stays under the page's bar and off the names at ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 700 });
    const ids = await open(page);
    await run(page, 'setEditLocks', [
      lock([ids[0]]),
      lock([ids[4]], { agent: 2, name: 'gui-codex' }),
    ]);
    await expect(frames(page)).toHaveCount(2);
    // In small steps past both frames: wherever it is shown it is in the clear.
    let seen = 0;
    for (let y = 0; y <= 900; y += 20) {
      await page.evaluate(async (to) => {
        window.scrollTo(0, to);
        for (let n = 0; n < 3; n++) await new Promise(requestAnimationFrame);
      }, y);
      const { who, bar, chips } = await page.evaluate(() => {
        const box = (node: Element) => {
          const { left, top, right, bottom } = node.getBoundingClientRect();
          return { left, top, right, bottom };
        };
        const label = document.querySelector('.block-lock-who');
        return {
          who: label && box(label),
          bar: label ? parseFloat(getComputedStyle(label).top) - 8 : 0,
          chips: [...document.querySelectorAll('.block-lock-chip')]
            .filter((chip) => getComputedStyle(chip).visibility === 'visible')
            .map(box),
        };
      });
      if (!who) continue;
      seen++;
      expect(who.top, `at ${y}`).toBeGreaterThanOrEqual(bar);
      expect(who.right, `at ${y}`).toBeLessThanOrEqual(width);
      for (const chip of chips)
        expect(
          who.right <= chip.left ||
            chip.right <= who.left ||
            who.bottom <= chip.top ||
            chip.bottom <= who.top,
          `at ${y}`,
        ).toBe(true);
    }
    expect(seen).toBeGreaterThan(10);
  });

test('a frame on one list item leaves the next one clear', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const ids = await open(page);
  await run(page, 'setEditLocks', [lock([ids[2]])]);
  await expect(frames(page)).toHaveCount(1);
  const frame = (await frames(page).boundingBox())!;
  const box = (await page.locator(`[data-block-id="${ids[3]}"] input`).boundingBox())!;
  expect(frame.y + frame.height).toBeLessThanOrEqual(box.y);
});

test('frames follow their blocks when the window changes size, and rest under reduced motion', async ({
  page,
}) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await page.setViewportSize({ width: 1440, height: 900 });
  const ids = await open(page);
  await run(page, 'setEditLocks', [lock([ids[0], ids[1]])]);
  await expect(frames(page)).toHaveCount(1);
  for (const width of [900, 390, 1440]) {
    await page.setViewportSize({ width, height: 900 });
    await expect
      .poll(async () => {
        const [frame, first, last] = await Promise.all([
          frames(page).boundingBox(),
          page.locator(`[data-block-id="${ids[0]}"]`).boundingBox(),
          page.locator(`[data-block-id="${ids[1]}"]`).boundingBox(),
        ]);
        return [
          first!.y - frame!.y,
          first!.x - frame!.x,
          frame!.y + frame!.height - last!.y - last!.height,
        ].every((gap) => gap >= 0 && gap <= 15);
      })
      .toBe(true);
  }
  const moving = await page.evaluate(
    () =>
      document
        .getAnimations()
        .filter((move) =>
          ((move.effect as KeyframeEffect).target as Element | null)?.closest('.block-lock-layer'),
        ).length,
  );
  expect(moving).toBe(0);
});

test('nothing on the page is watched before the first lock and after the last', async ({
  page,
}) => {
  await page.addInitScript(() => {
    const live = new Set<object>();
    Object.assign(window, { live });
    for (const name of ['ResizeObserver', 'MutationObserver', 'IntersectionObserver'] as const) {
      const { observe, disconnect } = window[name].prototype;
      window[name].prototype.observe = function (this: object, ...args: unknown[]) {
        live.add(this);
        return (observe as (...args: unknown[]) => void).apply(this, args);
      };
      window[name].prototype.disconnect = function (this: object) {
        live.delete(this);
        return disconnect.apply(this as never);
      };
    }
  });
  const live = () => page.evaluate(() => (window as unknown as { live: Set<object> }).live.size);
  await page.setViewportSize({ width: 1440, height: 900 });
  const ids = await open(page);
  const before = await live();
  await run(page, 'setEditLocks', [lock([ids[0]])]);
  await expect(frames(page)).toHaveCount(1);
  expect(await live()).toBeGreaterThan(before);
  await run(page, 'setEditLocks', [lock([ids[0]], { revision: '2', released: true })]);
  await expect(frames(page)).toHaveCount(0);
  await expect.poll(live).toBe(before);
});
