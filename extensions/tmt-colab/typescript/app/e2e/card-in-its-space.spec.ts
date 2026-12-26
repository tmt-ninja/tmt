import { expect, test, type Page } from '@playwright/test';
import { countRenders, quiet } from './component-renders.js';
import { captureForReview, capturePath } from './captures.js';
import { fixturePage, resetAskPage, runAsk as run } from './ask-fixture.js';

// The page keeps a space for each card, and the window around it draws the card there. The two must
// agree after everything that moves the page, however often it moves (#9245).
const ask = (n: number) =>
  `<tmt-question data-id="10000000-0000-4000-8000-0000000000${n}" data-kind="single" data-agent="Agent 1"><p data-question>Question ${n}?</p><p data-question-description>Why it matters.</p><span data-choice>One</span><span data-choice>Two</span></tmt-question>`;
const style =
  '<style>*{box-sizing:border-box}body{margin:0;font:16px/1.5 sans-serif}.wrap{max-width:1100px;margin:auto;padding:0 24px}.column{display:flex;flex-direction:column;gap:24px}.cells{display:grid;grid-template-columns:repeat(3,1fr);gap:12px}footer{display:flex;justify-content:space-between;margin-top:34px;padding:28px 0;border-top:2px solid}#art{height:120px;background:#c2c8c8}</style>';
const html = (body: string) =>
  `<!doctype html><html><head>${style}</head><body>${body}</body></html>`;
const foot = '<footer class="after"><span>END</span><span>OF THE PAGE</span></footer>';

/** Runs in the page's frame, as the page's own script would. */
const script = (page: Page, code: string) =>
  page
    .frameLocator('#ask-page-fixture iframe')
    .locator('body')
    .evaluate((_body, code) => {
      new Function(code)();
    }, code);
const heights = [300, 60, 420, 200, 120, 260];
const redraw = heights.map(
  (height) => (page: Page) => script(page, `art.style.height='${height}px'`),
);

type Case = { source: string; moves: ((page: Page) => Promise<unknown>)[]; group?: true };
const cases: Record<string, Case> = {
  'a page that draws itself again, the question before the footer': {
    source: html(
      `<main><div class="wrap"><h1>Study</h1><div id="art"></div><p class="before">Words.</p>${ask(90)}${foot}</div></main>`,
    ),
    moves: redraw,
  },
  'a question in a box of its own at the end': {
    source: html(
      `<section><div class="wrap"><div id="art"></div><p class="before">Words.</p><div style="padding:0 0 25px">${ask(90)}</div></div></section><p class="after">END</p>`,
    ),
    moves: redraw,
  },
  'a question in a flex column under a grid': {
    source: html(
      `<main class="wrap column"><div class="cells"><div id="art"></div><div>Two</div><div>Three</div></div><p class="before">Words.</p>${ask(90)}${foot}</main>`,
    ),
    moves: redraw,
  },
  'a layout that moves while the page keeps its size': {
    source: html(
      `<main class="wrap"><div id="art"></div><p class="before">Words.</p>${ask(90)}<p class="after">END</p><div id="tail" style="height:320px"></div></main>`,
    ),
    // A rule of a style sheet: neither the DOM nor the size of the page changes.
    moves: [300, 60, 220, 120].map(
      (height) => (page: Page) =>
        script(
          page,
          `document.styleSheets[0].insertRule('#art{height:${height}px!important}',document.styleSheets[0].cssRules.length);document.styleSheets[0].insertRule('#tail{height:${440 - height}px!important}',document.styleSheets[0].cssRules.length)`,
        ),
    ),
  },
  'a movement over time': {
    source: html(
      `<main class="wrap"><div id="art" style="transition:height .4s"></div><p class="before">Words.</p>${ask(90)}${foot}</main>`,
    ),
    moves: redraw,
  },
  'a late image': {
    source: html(
      `<main class="wrap"><div id="art"></div><p class="before">Words.</p>${ask(90)}${foot}</main>`,
    ),
    moves: [
      (page) =>
        script(
          page,
          `const i=new Image();i.src='data:image/svg+xml,'+encodeURIComponent('<svg xmlns="http://www.w3.org/2000/svg" width="300" height="400"/>');art.after(i)`,
        ),
    ],
  },
  'a disclosure pressed often': {
    source: html(
      `<main class="wrap"><details><summary>More</summary><div id="art"></div></details><p class="before">Words.</p>${ask(90)}${foot}</main>`,
    ),
    moves: Array.from(
      { length: 5 },
      () => (page: Page) =>
        page.frameLocator('#ask-page-fixture iframe').locator('summary').click(),
    ),
  },
  'a page that moves while it is not shown': {
    source: html(
      `<main class="wrap"><div id="art"></div><p class="before">Words.</p>${ask(90)}${foot}</main>`,
    ),
    moves: [300, 60, 420, 200].map((height) => async (page: Page) => {
      const show = (display: string) =>
        page
          .locator('#ask-page-fixture')
          .evaluate((node, display) => ((node as HTMLElement).style.display = display), display);
      await show('none');
      await script(page, `art.style.height='${height}px'`);
      await show('');
    }),
  },
  'two groups under a drawing': {
    group: true,
    source: `${style}<div class="wrap" id="art"></div><script>/* own script */</script><p class="before">Words.</p><tmt-questions data-id="20000000-0000-4000-8000-000000000001"><p data-title>First</p>${ask(91)}${ask(92)}${ask(93)}</tmt-questions><section class="after"><h3>Between</h3><p>Words.</p></section><tmt-questions data-id="20000000-0000-4000-8000-000000000002"><p data-title>Second</p>${ask(94)}${ask(95)}${ask(96)}</tmt-questions><p class="after">END</p>`,
    moves: redraw,
  },
};

/** Every card against its space, and against the page's words before and after it. Both sides are read
 * in the frame's own coordinates, so a scroll between the two readings changes nothing. */
async function apart(page: Page) {
  const cards = await page.locator('#ask-page-fixture iframe').evaluate((frame) => {
    const origin = frame.getBoundingClientRect();
    return [...document.querySelectorAll('.question-inline:not([data-detached])')].map((card) => {
      const { top, height } = card.getBoundingClientRect();
      return { top: top - origin.top - frame.clientTop, height };
    });
  });
  const { spaces, words } = await page
    .frameLocator('#ask-page-fixture iframe')
    .locator('body')
    .evaluate((body) => {
      const boxes = (selector: string) =>
        [...body.querySelectorAll(selector)].map((node) => {
          const { top, height } = node.getBoundingClientRect();
          return { top, height };
        });
      return { spaces: boxes('[data-colab-block-slot]'), words: boxes('.before,.after') };
    });
  if (!cards.length || cards.length !== spaces.length)
    return `${cards.length} cards, ${spaces.length} spaces`;
  for (const [index, card] of cards.entries()) {
    const space = spaces[index]!;
    const off = Math.max(Math.abs(card.top - space.top), Math.abs(card.height - space.height));
    if (off > 1) return `card ${index} is ${off} px from its space`;
    if (
      words.some(
        ({ top, height }) => top < card.top + card.height - 1 && top + height > card.top + 1,
      )
    )
      return `card ${index} is over the page's words`;
  }
  return 'in place';
}
const together = (page: Page, what: string) =>
  expect.poll(() => apart(page), { message: what, timeout: 10_000 }).toBe('in place');

for (const width of [1440, 390])
  for (const state of ['open', 'folded'] as const)
    test(`a card stands in its space after every move, ${state} at ${width}`, async ({ page }) => {
      test.setTimeout(120_000);
      await page.setViewportSize({ width, height: 900 });
      for (const [name, { source, moves, group }] of Object.entries(cases))
        await test.step(name, async () => {
          if (group && state === 'folded') return;
          await resetAskPage(page);
          await run(page, 'mount', {});
          await run(page, 'change', source);
          await together(page, 'first');
          if (state === 'folded') {
            const card = page.locator('.question-group-card');
            await card.getByText('One', { exact: true }).first().click();
            await card.getByRole('button', { name: /^Send answer/ }).click();
            await expect(card.locator('.answered-strip')).toHaveAttribute('aria-expanded', 'false');
            await together(page, 'answered');
          }
          for (const [index, move] of moves.entries()) {
            await move(page);
            await together(page, `move ${index + 1}`);
          }
        });
    });

test('a card follows its page through folding, opening and other widths', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(fixturePage);
  await run(page, 'mount', {});
  await run(page, 'change', Object.values(cases)[0]!.source);
  const card = page.locator('.question-group-card');
  await card.getByText('One', { exact: true }).first().click();
  await card.getByRole('button', { name: /^Send answer/ }).click();
  const strip = card.locator('.answered-strip');
  await expect(strip).toHaveAttribute('aria-expanded', 'false');
  for (const [index, move] of redraw.entries()) {
    await strip.click();
    await move(page);
    await together(page, `fold ${index + 1}`);
  }
  for (const width of [1100, 700, 390, 900, 1440]) {
    await page.setViewportSize({ width, height: 900 });
    await together(page, `width ${width}`);
  }
});

for (const kind of ['review', 'reading'] as const)
  test(`a ${kind} stands in its space after every move`, async ({ page }) => {
    await page.goto(fixturePage);
    await run(page, 'mount', { statusAgents: true });
    await run(page, 'detailsSlots', { kind });
    const frame = page.frameLocator('#ask-page-fixture iframe');
    await frame.locator('#outer > summary').click();
    const band = page.locator(`[data-inline-${kind}]`).first();
    await expect(band).toBeVisible();
    const space = frame.locator(
      kind === 'reading'
        ? 'tmt-read > [data-colab-block-slot]'
        : 'tmt-review + [data-colab-block-slot]',
    );
    for (const height of heights) {
      await script(
        page,
        `let art=document.getElementById('art');if(!art){art=document.createElement('div');art.id='art';document.body.prepend(art)};art.style.height='${height}px'`,
      );
      await expect
        .poll(
          async () => {
            const box = await band.boundingBox();
            const kept = await space.first().boundingBox();
            return box && kept ? Math.abs(box.y - kept.y) : Infinity;
          },
          { message: `art ${height}` },
        )
        .toBeLessThanOrEqual(1);
    }
  });

test('a page that never rests costs one report for each drawn frame, and no more', async ({
  page,
}) => {
  await countRenders(page);
  await page.addInitScript(() => {
    const counted = window as typeof window & { slotReports: number };
    counted.slotReports = 0;
    const Original = MessageChannel;
    window.MessageChannel = class extends Original {
      constructor() {
        super();
        this.port1.addEventListener('message', ({ data }: MessageEvent) => {
          if (data?.type === 'colab.render.slots') counted.slotReports++;
        });
      }
    };
  });
  await page.goto(fixturePage);
  await run(page, 'mount', {});
  await run(page, 'change', cases['a layout that moves while the page keeps its size']!.source);
  await together(page, 'first');
  const reports = () => page.evaluate(() => Reflect.get(window, 'slotReports') as number);
  const before = await quiet(page);
  const still = await reports();
  await page.waitForTimeout(500);
  expect(await reports(), 'a page at rest reports nothing').toBe(still);
  // One that only grows gets its own scrolling instead (#5981).
  await script(
    page,
    `let n=0;globalThis.frames_=0;const step=()=>{frames_++;n=(n+3)%90;art.style.height=120+n+'px';tail.style.height=320-n+'px';globalThis.turn_=requestAnimationFrame(step)};step()`,
  );
  await page.waitForTimeout(1000);
  await script(page, 'cancelAnimationFrame(turn_)');
  const drawn = await page
    .frameLocator('#ask-page-fixture iframe')
    .locator('body')
    .evaluate(() => Reflect.get(globalThis, 'frames_') as number);
  const sent = (await reports()) - still;
  expect(sent).toBeGreaterThan(3);
  // The page's own changes also report 100 ms after the last one.
  expect(sent).toBeLessThanOrEqual(drawn + 5);
  await together(page, 'at rest again');
  // Only the card's own box is drawn again with each move. The page around it and its Chat are drawn
  // at most once, when the changed page has come to rest and its passages are read again.
  const after = await quiet(page);
  expect(after.InlineSlotBox! - before.InlineSlotBox!).toBeGreaterThan(3);
  for (const [name, count] of Object.entries(after))
    if (name !== 'InlineSlotBox') expect(count - (before[name] ?? 0), name).toBeLessThanOrEqual(1);
});

const scrollMode = (page: Page) =>
  page.locator('#ask-page-fixture iframe').getAttribute('data-scroll-mode');
const moving = (seconds: number) =>
  html(
    `<main class="wrap"><div id="art" style="height:60px;transition:height ${seconds}s"></div><p class="before">Words.</p>${ask(90)}${foot}${'<p>More words.</p>'.repeat(30)}</main>`,
  );
for (const width of [1440, 390])
  test(`a page that grows by its own movement keeps its card at ${width} (#9255)`, async ({
    page,
  }) => {
    test.setTimeout(90_000);
    await page.setViewportSize({ width, height: 900 });
    for (const seconds of [0.3, 0.4, 0.7, 1, 2])
      await test.step(`${seconds} s`, async () => {
        await resetAskPage(page);
        await run(page, 'mount', {});
        await run(page, 'change', moving(seconds));
        await together(page, 'first');
        // The longest time in which the frame did not follow its growing page.
        await page.locator('#ask-page-fixture iframe').evaluate((frame) => {
          const seen = window as typeof window & { still: number };
          seen.still = 0;
          let last = 0;
          new ResizeObserver(() => {
            const now = performance.now();
            if (last) seen.still = Math.max(seen.still, now - last);
            last = now;
          }).observe(frame);
        });
        await script(page, `art.style.height='860px'`);
        await expect
          .poll(() =>
            page
              .frameLocator('#ask-page-fixture iframe')
              .locator('#art')
              .evaluate((art) => art.clientHeight),
          )
          .toBe(860);
        await together(page, 'after the movement');
        expect(await scrollMode(page)).toBe('window');
        const still = await page.evaluate(() => Reflect.get(window, 'still') as number);
        test.info().annotations.push({
          type: 'longest-standstill',
          description: `${seconds} s: ${Math.round(still)} ms`,
        });
        expect(still, 'the frame goes along with its page').toBeLessThan(400);
        await expect
          .poll(() =>
            page
              .frameLocator('#ask-page-fixture iframe')
              .locator('html')
              .evaluate((root) => root.scrollHeight - root.clientHeight),
          )
          .toBeLessThanOrEqual(1);
      });
  });

for (const pace of [200, 320, 400, 500, 700])
  test(`a page that grows by eight presses in a row, one each ${pace} ms, keeps its card (#9432)`, async ({
    page,
  }) => {
    await page.goto(fixturePage);
    await run(page, 'mount', {});
    await run(page, 'change', moving(0));
    await together(page, 'first');
    for (let height = 120; height <= 540; height += 60) {
      await script(page, `art.style.height='${height}px'`);
      await page.waitForTimeout(pace);
    }
    await together(page, 'after the presses');
    expect(await scrollMode(page)).toBe('window');
  });

test('a page that a person opens for longer than a movement lasts keeps its card (#9432)', async ({
  page,
}) => {
  test.setTimeout(60_000);
  await page.goto(fixturePage);
  await run(page, 'mount', {});
  await run(
    page,
    'change',
    html(
      `<main class="wrap"><button onclick="art.style.height=art.clientHeight+40+'px'">Show more</button><div id="art"></div><p class="before">Words.</p>${ask(90)}${foot}</main>`,
    ),
  );
  await together(page, 'first');
  const more = page.frameLocator('#ask-page-fixture iframe').getByRole('button');
  for (const until = Date.now() + 13_000; Date.now() < until;) {
    await more.click();
    await page.waitForTimeout(350);
  }
  await together(page, 'after the presses');
  expect(await scrollMode(page)).toBe('window');
});

const byScript = (step: string) =>
  `<script>const fit=()=>{late.style.height=innerHeight+120+'px'};addEventListener('resize',()=>${step});fit()</script>`;
for (const [name, css, own, within = 20_000] of [
  ['at once', 'height:calc(100vh + 120px)', '', 5000],
  ['with a transition', 'transition:height .3s;height:calc(100vh + 120px)', ''],
  ['by its script', '', byScript('fit()'), 5000],
  ['by its script, late', '', byScript('setTimeout(fit,200)')],
] as const)
  test(`a page whose height follows the window ${name} gets its own scrolling`, async ({
    page,
  }) => {
    await page.goto(fixturePage);
    await run(page, 'mount', {});
    await run(
      page,
      'change',
      html(`<main class="wrap"><div id="late" style="${css}"></div>${ask(90)}</main>${own}`),
    );
    // One that takes the window's height late looks like a movement, and has 10 s.
    await expect.poll(() => scrollMode(page), { timeout: within }).toBe('frame');
    const height = async () =>
      (await page.locator('#ask-page-fixture iframe').boundingBox())!.height;
    const taken = await height();
    await page.waitForTimeout(500);
    expect(await height()).toBe(taken);
  });

test('a card far below the window is in its space when the reader comes to it', async ({
  page,
}) => {
  await page.goto(fixturePage);
  await run(page, 'mount', {});
  await run(page, 'change', Object.values(cases)[0]!.source);
  await together(page, 'first');
  await script(page, `art.style.height='6000px'`);
  await together(page, 'far away');
  for (const height of [5000, 6200, 4000, 7000]) {
    await page.evaluate(() => scrollTo(0, 0));
    await script(page, `art.style.height='${height}px'`);
    await together(page, `not in view, ${height}`);
    await page.locator('.question-inline').scrollIntoViewIfNeeded();
    await expect(page.locator('.question-inline')).toBeInViewport();
    expect(await apart(page), `scrolled to it, ${height}`).toBe('in place');
  }
});

test('a place wider than the window takes the card away only when it lasts', async ({ page }) => {
  await page.goto(fixturePage);
  await run(page, 'mount', {});
  await run(
    page,
    'change',
    html(
      `<main class="wrap"><div id="art"></div><p class="before">Words.</p><div id="wide">${ask(90)}</div>${foot}</main>`,
    ),
  );
  await together(page, 'first');
  const card = page.locator('.question-inline');
  await card.evaluate((node) => {
    const seen = window as typeof window & { detached: number };
    seen.detached = 0;
    new MutationObserver(() => {
      if (node.hasAttribute('data-detached')) seen.detached++;
    }).observe(node, { attributeFilter: ['data-detached'] });
  });
  const detached = () => page.evaluate(() => Reflect.get(window, 'detached') as number);
  // Too wide for a moment, while it moves.
  await script(
    page,
    `wide.style.width='300%';art.style.height='260px';setTimeout(()=>{wide.style.width='';art.style.height='180px'},150)`,
  );
  await page.waitForTimeout(700);
  await together(page, 'after the moment');
  expect(await detached()).toBe(0);
  await script(page, `wide.style.width='300%';art.style.height='300px'`);
  await expect(card).toHaveAttribute('data-detached', 'true');
  await expect(card).toBeHidden();
  await script(page, `art.style.height='90px'`);
  await page.waitForTimeout(600);
  expect(await detached(), 'it stays away').toBe(1);
  await script(page, `wide.style.width=''`);
  await together(page, 'it fits again');
});

if (captureForReview)
  for (const width of [1440, 390])
    for (const theme of ['light', 'dark'] as const)
      test(`captures ${width} ${theme}`, async ({ page }) => {
        await page.setViewportSize({ width, height: 900 });
        await page.emulateMedia({ colorScheme: theme });
        await page.addInitScript((theme) => {
          document.documentElement.dataset.theme = theme;
        }, theme);
        await page.goto(fixturePage);
        await run(page, 'mount', {});
        await run(page, 'change', Object.values(cases)[0]!.source);
        const card = page.locator('.question-group-card');
        await together(page, 'first');
        const shot = (name: string) =>
          page.screenshot({ path: capturePath(`card-space-${name}-${width}-${theme}.png`) });
        for (const move of redraw) await move(page);
        await together(page, 'open');
        await shot('open');
        await card.getByText('One', { exact: true }).first().click();
        await card.getByRole('button', { name: /^Send answer/ }).click();
        const strip = card.locator('.answered-strip');
        await expect(strip).toHaveAttribute('aria-expanded', 'false');
        for (const move of redraw) await move(page);
        await together(page, 'folded');
        await shot('folded');
        for (const name of ['opening', 'folding']) {
          await strip.click();
          for (let index = 0; index < 6; index++) await shot(`${name}-${index}`);
          await together(page, name);
        }
      });
