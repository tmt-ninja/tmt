import { mkdirSync, writeFileSync } from 'node:fs';
import { expect, test, type Page } from '@playwright/test';
import { pairBrowser, startDoor } from '../acceptance/harness/browser.js';
import { freePort, run } from '../acceptance/harness/ask.js';
import { disposeActiveWorlds, withWorld } from '../acceptance/harness/with-world.js';

/** What a person sees from the press of a tab until the page rests: empty frames, "Status unknown", words that move. */
const output = process.env.COLAB_FILM_DIR;
test.skip(!output, 'Set COLAB_FILM_DIR');
test.afterEach(disposeActiveWorlds);

type Seen = {
  at: number;
  first: number | null;
  title: number | null;
  words: number;
  status: string;
  busy: string;
};
type Own = Window & { film: { from: number; block: string; seen: Seen[] } };

function watch() {
  const own = window as unknown as Own;
  if (own !== own.top) return;
  own.film = { from: 0, block: '', seen: [] };
  addEventListener('pointerdown', () => (own.film.from ||= performance.now()), true);
  const top = (selector: string) => {
    for (const node of document.querySelectorAll(selector)) {
      const box = node.getBoundingClientRect();
      if (box.height > 0 && box.width > 0) return Math.round(box.top);
    }
    return null;
  };
  const frame = () => {
    const film = own.film;
    if (film.from && film.block) {
      let words = 0;
      for (const node of document.querySelectorAll('[data-block-id]')) {
        const box = node.getBoundingClientRect();
        if (box.height > 0 && box.top < innerHeight && box.bottom > 0) words += 1;
        if (words > 5) break;
      }
      const head = (document.querySelector('.structured-page-stage')?.textContent ?? '').slice(
        0,
        400,
      );
      film.seen.push({
        at: Math.round(performance.now() - film.from),
        first: top(`[data-block-id="${film.block}"]`),
        title: top('.page-mobile-title, h1'),
        words,
        status: /Status unknown|Checking…|Checking status/.exec(head)?.[0] ?? '',
        busy: /Loading[^.…]*…|Opening[^.…]*…/.exec(head)?.[0] ?? '',
      });
    }
    requestAnimationFrame(frame);
  };
  requestAnimationFrame(frame);
}

async function film(
  page: Page,
  sheet: Page,
  name: string,
  block: string,
  act: () => Promise<void>,
) {
  const cdp = await page.context().newCDPSession(page);
  const shots: { at: number; data: string }[] = [];
  cdp.on('Page.screencastFrame', (frame) => {
    shots.push({ at: frame.metadata.timestamp ?? 0, data: frame.data });
    void cdp.send('Page.screencastFrameAck', { sessionId: frame.sessionId }).catch(() => undefined);
  });
  await cdp.send('Page.startScreencast', { format: 'jpeg', quality: 60, everyNthFrame: 1 });
  await page.waitForTimeout(300);
  shots.length = 0;
  await page.evaluate(
    (block) => ((window as unknown as Own).film = { from: 0, block, seen: [] }),
    block,
  );
  await act();
  await expect(page.locator(`[data-block-id="${block}"]`)).toBeVisible({ timeout: 30_000 });
  await page.waitForTimeout(1500);
  const { seen, zero } = await page.evaluate(() => {
    const own = (window as unknown as Own).film;
    const out = { seen: own.seen, zero: (performance.timeOrigin + own.from) / 1000 };
    own.block = '';
    return out;
  });
  await cdp.send('Page.stopScreencast');
  await cdp.detach();
  const different = shots.filter((shot, n) => shot.data !== shots[n - 1]?.data);
  await sheet.setViewportSize({ width: 1960, height: 900 });
  await sheet.setContent(
    `<body style="font:14px sans-serif;margin:4px"><p>${name}</p><div style="display:flex;flex-wrap:wrap;gap:6px">${different
      .slice(0, 24)
      .map(
        (shot) =>
          `<div>${Math.round((shot.at - zero) * 1000)} ms<br><img width="480" src="data:image/jpeg;base64,${shot.data}"></div>`,
      )
      .join('')}</div></body>`,
  );
  await sheet.screenshot({ path: `${output}/${name}.png`, fullPage: true });
  const shown = seen.findIndex((one) => one.first !== null);
  const places = [...new Set(seen.slice(shown).map((one) => one.first))];
  const titles = [...new Set(seen.slice(shown).map((one) => one.title))];
  const empty = seen.filter((one) => one.words === 0);
  const row = {
    name,
    shown: seen[shown]?.at,
    frames: different.length,
    empty: empty.length
      ? `${empty.length} frames, ${empty[0]!.at} to ${empty.at(-1)!.at} ms`
      : 'none',
    'first words at': places.join(' '),
    'title at': titles.join(' '),
    says:
      [...new Set(seen.flatMap((one) => [one.status, one.busy]).filter(Boolean))].join(', ') || '-',
  };
  console.log(`film ${JSON.stringify(row)}`);
  writeFileSync(`${output}/${name}.json`, JSON.stringify({ row, seen }));
}

test('what a person sees when a tab is pressed', async () => {
  test.setTimeout(170_000);
  mkdirSync(output!, { recursive: true });
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'tab-film');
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
              text: `Line ${from + n} of ${title}. ${'Some words to read, 也有中文. '.repeat(5)}`,
            })),
          ),
        );
      return { pageId: made.pageId as string, path: made.path as string, first: ids[0]! };
    };
    const sheet = await browser.context.newPage();
    for (const blocks of [30, 600]) {
      const home = make(`Home ${blocks}`, blocks);
      const other = make(`Other ${blocks}`, blocks);
      const page = await browser.context.newPage();
      await page.addInitScript(watch);
      await page.setViewportSize({ width: 1440, height: 900 });
      const url = new URL(home.path, `${door.address}/`);
      url.searchParams.set('tabs', `-,${other.pageId}`);
      await page.goto(url.href);
      await expect(page.locator('.status.live')).toHaveCount(1);
      await expect(page.locator(`[data-block-id="${home.first}"]`)).toBeVisible();
      await page.waitForTimeout(1500);
      const press = (id: string) => page.locator(`[data-document-tab="${id}"]`).click();
      for (const [name, to] of [
        ['new', other],
        ['back', home],
        ['again', other],
      ] as const) {
        await film(page, sheet, `${blocks}-${name}`, to.first, () => press(to.pageId));
        await page.bringToFront();
      }
      await page.close();
    }
  });
});
