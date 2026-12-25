import { expect, test, type Page } from '@playwright/test';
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

/** Every card against its space, and against the page's words before and after it. */
async function apart(page: Page) {
  const frame = page.frameLocator('#ask-page-fixture iframe');
  const spaces = await frame.locator('[data-colab-block-slot]').all();
  const cards = await page.locator('.question-inline:not([data-detached])').all();
  if (!cards.length || cards.length !== spaces.length)
    return `${cards.length} cards, ${spaces.length} spaces`;
  for (const [index, card] of cards.entries()) {
    const box = await card.boundingBox();
    const space = await spaces[index]!.boundingBox();
    if (!box || !space) return 'not drawn';
    const off = Math.max(Math.abs(box.y - space.y), Math.abs(box.height - space.height));
    if (off > 1) return `card ${index} is ${off} px from its space`;
    for (const words of await frame.locator('.before,.after').all()) {
      const other = await words.boundingBox();
      if (other && other.y < box.y + box.height - 1 && other.y + other.height > box.y + 1)
        return `card ${index} is over the page's words`;
    }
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
  await run(page, 'change', Object.values(cases)[0]!.source);
  await together(page, 'first');
  const reports = () => page.evaluate(() => Reflect.get(window, 'slotReports') as number);
  const still = await reports();
  await page.waitForTimeout(500);
  expect(await reports(), 'a page at rest reports nothing').toBe(still);
  await script(
    page,
    `let n=0;globalThis.frames_=0;const step=()=>{frames_++;art.style.height=120+(n=(n+3)%90)+'px';globalThis.turn_=requestAnimationFrame(step)};step()`,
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
