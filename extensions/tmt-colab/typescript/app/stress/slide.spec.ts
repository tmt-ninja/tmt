import { mkdirSync, writeFileSync } from 'node:fs';
import { expect, test, type Page } from '@playwright/test';
import { pairBrowser, startDoor } from '../acceptance/harness/browser.js';
import { expectLive, freePort, run } from '../acceptance/harness/ask.js';
import { seed } from '../acceptance/harness/tab-world.js';
import { disposeActiveWorlds, withWorld } from '../acceptance/harness/with-world.js';

/** QA-065 on the released files: what the screen shows while the side panel opens and closes. */
const output = process.env.COLAB_SLIDE_DIR;
const THREADS = Number(process.env.COLAB_THREADS ?? 131);
const WIDTHS = (process.env.COLAB_WIDTHS ?? '1440,390').split(',').map(Number);
test.skip(!output, 'Set COLAB_SLIDE_DIR');
test.afterEach(disposeActiveWorlds);

type Place = { at: number; panel: number | null; column: number | null };
type Own = Window & { slide: { places: Place[]; on: boolean; from: number } };

function watch() {
  const own = window as unknown as Own;
  own.slide = { places: [], on: false, from: 0 };
  addEventListener(
    'pointerdown',
    () => {
      if (own.slide.on && !own.slide.from) own.slide.from = performance.now();
    },
    true,
  );
  const frame = () => {
    const seen = own.slide;
    if (seen.on && seen.from) {
      const low = innerWidth < 700;
      const at = (node?: Element | null) => {
        const box = node?.getBoundingClientRect();
        return box && box.width > 0 && box.height > 0 ? Math.round(low ? box.top : box.left) : null;
      };
      const panel = [...document.querySelectorAll('.tmt-side-panel')].find(
        (one) => at(one) !== null,
      );
      seen.places.push({
        at: Math.round(performance.now() - seen.from),
        panel: at(panel),
        column: Math.round(
          document.querySelector('.structured-page-stage')?.getBoundingClientRect().left ?? -1,
        ),
      });
    }
    requestAnimationFrame(frame);
  };
  requestAnimationFrame(frame);
}

async function film(page: Page, sheet: Page, name: string, act: () => Promise<void>) {
  const cdp = await page.context().newCDPSession(page);
  const shots: { at: number; data: string }[] = [];
  cdp.on('Page.screencastFrame', (frame) => {
    shots.push({ at: frame.metadata.timestamp ?? 0, data: frame.data });
    void cdp.send('Page.screencastFrameAck', { sessionId: frame.sessionId }).catch(() => undefined);
  });
  await cdp.send('Page.startScreencast', { format: 'jpeg', quality: 60, everyNthFrame: 1 });
  await page.waitForTimeout(300);
  shots.length = 0;
  await page.evaluate(() => {
    (window as unknown as Own).slide = { places: [], on: true, from: 0 };
  });
  await act();
  await page.waitForTimeout(700);
  const { places, zero } = await page.evaluate(() => {
    const seen = (window as unknown as Own).slide;
    seen.on = false;
    return { places: seen.places, zero: (performance.timeOrigin + seen.from) / 1000 };
  });
  await cdp.send('Page.stopScreencast');
  await cdp.detach();
  const different = shots.filter((shot, n) => shot.data !== shots[n - 1]?.data);
  const width = page.viewportSize()!.width;
  const cell = width < 700 ? 190 : 480;
  await sheet.setViewportSize({ width: width < 700 ? 1560 : 1960, height: 900 });
  await sheet.setContent(
    `<body style="font:14px sans-serif;margin:4px"><p>${name}: ${different.length} different frames</p><div style="display:flex;flex-wrap:wrap;gap:6px">${different
      .slice(0, 24)
      .map(
        (shot) =>
          `<div>${Math.round((shot.at - zero) * 1000)} ms<br><img width="${cell}" src="data:image/jpeg;base64,${shot.data}"></div>`,
      )
      .join('')}</div></body>`,
  );
  await sheet.screenshot({ path: `${output}/${name}.png`, fullPage: true });
  // A frame counts when the panel stands between out of sight and its place.
  const moved = places.filter(
    (one, n) =>
      n > 0 && (one.panel !== places[n - 1]!.panel || one.column !== places[n - 1]!.column),
  );
  const seen = places.map((one) => one.panel).filter((one): one is number => one !== null);
  const place = Math.min(...seen);
  const between = new Set(seen.filter((one) => one > place + 1));
  const columns = new Set(places.map((one) => one.column));
  const row = {
    name,
    shown: different.length,
    between: between.size,
    columns: columns.size,
    first: moved[0]?.at,
    last: moved.at(-1)?.at,
    longest: Math.max(...places.map((one, n) => (n ? one.at - places[n - 1]!.at : one.at))),
  };
  console.log(`slide ${JSON.stringify(row)}`);
  writeFileSync(`${output}/${name}.json`, JSON.stringify({ row, places }));
  return row;
}

test('the side panel is seen on its way', async () => {
  test.setTimeout(350_000);
  mkdirSync(output!, { recursive: true });
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'the-mac', { talk: true });
    const colab = (args: string[], input?: string) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json'], input));
    const make = (title: string, blocks: number) => {
      const made = colab(['page', 'create', '--title', title, '--no-open']);
      const ids = Array.from({ length: blocks }, () => crypto.randomUUID());
      for (let from = 0; from < blocks; from += 200)
        colab(
          ['block', 'batch', made.pageId, '--file', '-'],
          JSON.stringify(
            ids.slice(from, from + 200).map((id, n) => ({
              op: 'insert',
              type: 'paragraph',
              id,
              text: `Line ${from + n} of ${title}. ${'Some words to read, 也有中文. '.repeat(6)}`,
            })),
          ),
        );
      return { ...made, ids };
    };
    const small = make('Small', 4);
    const large = make('Large', 400);
    const sheet = await browser.context.newPage();
    const page = await browser.context.newPage();
    // 131 threads, made by the page itself: no command makes a person's comment.
    await page.goto(new URL(large.path, `${door.address}/`).href);
    await expectLive(page);
    const began = Date.now();
    const made = await seed(page, THREADS, 1, 1);
    console.log(`slide threads ${made.made} in ${Math.round((Date.now() - began) / 1000)} s`);
    expect(made.made).toBe(THREADS);
    await page.addInitScript(watch);
    await page.emulateMedia({ reducedMotion: 'no-preference' });
    for (const width of WIDTHS) {
      await page.setViewportSize({ width, height: 900 });
      for (const one of [small, large]) {
        const size = one === small ? 'small' : 'large';
        const url = new URL(one.path, `${door.address}/`);
        if (width > 700)
          url.searchParams.set('tabs', ['-', (one === small ? large : small).pageId].join(','));
        await page.goto(url.href);
        await page.bringToFront();
        await expectLive(page);
        await expect(page.locator(`[data-block-id="${one.ids[0]}"]`)).toBeVisible();
        await page.waitForTimeout(1500);
        for (const panel of width > 700
          ? ['Chat', 'Comments', 'Resources']
          : ['Chat', 'Comments']) {
          const button = page
            .locator('.tmt-side-rail, .tmt-action-bar, body')
            .getByRole('button', { name: new RegExp(`^${panel}`) })
            .filter({ visible: true })
            .first();
          const tag = `${width}-${size}-${panel}`;
          await film(page, sheet, `${tag}-open`, () => button.click());
          await page.bringToFront();
          if (width > 700) await film(page, sheet, `${tag}-close`, () => button.click());
          else
            await film(page, sheet, `${tag}-close`, () =>
              page
                .getByRole('button', { name: /^Close/ })
                .filter({ visible: true })
                .first()
                .click(),
            );
          await page.bringToFront();
          await expect(page.locator('.tmt-side-panel:not([hidden])')).toHaveCount(0);
          if (panel === 'Chat' && width > 700) {
            const box = (await button.boundingBox())!;
            const press = () => page.mouse.click(box.x + box.width / 2, box.y + box.height / 2);
            for (const wait of [15, 45])
              for (const from of ['closed', 'open']) {
                // Bare presses at one place: a locator's own checks take longer than the slide.
                await film(page, sheet, `${tag}-turned-${from}-${wait}`, async () => {
                  await press();
                  await page.waitForTimeout(wait);
                  await press();
                });
                await page.bringToFront();
                await expect(page.locator('.tmt-side-panel:not([hidden])')).toHaveCount(
                  from === 'open' ? 1 : 0,
                );
                await press();
                await page.waitForTimeout(500);
              }
            await page.bringToFront();
            await expect(page.locator('.tmt-side-panel:not([hidden])')).toHaveCount(0);
          }
        }
        if (width > 700) {
          // Right after a tab change.
          const other = one === small ? large : small;
          await page.locator(`[data-document-tab="${other.pageId}"]`).click();
          await expect(page.locator(`[data-block-id="${other.ids[0]}"]`)).toBeVisible();
          const chat = page
            .locator('.tmt-side-rail')
            .getByRole('button', { name: /^Chat/ })
            .first();
          await film(
            page,
            sheet,
            `${width}-after-tab-to-${one === small ? 'large' : 'small'}-open`,
            () => chat.click(),
          );
          await page.bringToFront();
          // The page keeps an open panel; the next one starts without.
          await chat.click();
          await expect(page.locator('.tmt-side-panel:not([hidden])')).toHaveCount(0);
          await page.waitForTimeout(500);
        }
      }
    }
  });
});
