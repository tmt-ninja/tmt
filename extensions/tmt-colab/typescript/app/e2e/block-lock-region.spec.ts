import { readFileSync } from 'node:fs';
import { expect, test, type Page } from '@playwright/test';

// One agent lock is one region with one name (#8818), read in every animation frame.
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

type Block = {
  type: string;
  parent: string;
  pos: string;
  props: Record<string, unknown>;
  text?: { s: string; marks: never[] };
  cells?: Record<string, { s: string; marks: never[] }>;
  deleted?: number;
};
type Blocks = Record<string, Block>;
const id = (n: number) => `80000000-0000-4000-8000-${String(n).padStart(12, '0')}`;
const pos = (n: number) => `V${String(n).padStart(5, '0')}`;
const text = (s: string) => ({ s, marks: [] as never[] });
const paragraph = (at: number, s: string): Block => ({
  type: 'paragraph',
  parent: 'root',
  pos: pos(at),
  props: {},
  text: text(s),
});

/** Blocks as on a real work page, 45 at the top: text, headings, to-dos, a table, cards, questions
 * and mockups. Each stands 100 after the one before, so a block fits between two. */
function workPage(): Blocks {
  const blocks: Blocks = {};
  for (let n = 1; n <= 45; n++) {
    const base = { parent: 'root', pos: pos(n * 100), props: {} };
    blocks[id(n)] =
      n % 10 === 1
        ? { ...base, type: 'heading', props: { level: 2 }, text: text(`Section ${n}`) }
        : n === 5
          ? { ...base, type: 'table', props: { columns: [{ id: 'a', name: 'Part' }] } }
          : n === 14 || n === 34
            ? { ...base, type: 'card', props: { title: `Card ${n}`, collapsible: true } }
            : n === 18 || n === 38
              ? { ...base, type: 'question', props: { kind: 'short' }, text: text(`Ready ${n}?`) }
              : n === 24 || n === 44
                ? {
                    ...base,
                    type: 'mockup',
                    props: { system: 'tmt-gui', markup: '<p>Preview</p>', preset: '390' },
                  }
                : n % 3 === 0
                  ? { ...base, type: 'todo', props: { checked: false }, text: text(`Step ${n}`) }
                  : paragraph(n * 100, `Note ${n}. `.repeat(20));
  }
  for (const [row, value] of ['Lock', 'Change', 'Release'].entries())
    blocks[id(100 + row)] = {
      type: 'row',
      parent: id(5),
      pos: pos(row),
      props: {},
      cells: { a: text(value) },
    };
  for (const card of [14, 34])
    blocks[id(card * 10)] = { ...paragraph(1, `Inside card ${card}.`), parent: id(card) };
  return blocks;
}

/** One batch as Ben saw it: 30 inserts, 40 moves, text changes and deletes. */
function batch(before: Blocks): Blocks {
  const blocks = structuredClone(before);
  // Neighbours change places in twenty pairs.
  for (let n = 1; n <= 40; n += 2) {
    const [a, b] = [blocks[id(n)]!, blocks[id(n + 1)]!];
    [a.pos, b.pos] = [b.pos, a.pos];
  }
  for (let n = 0; n < 30; n++)
    blocks[id(200 + n)] = paragraph(n * 150 + 150, `New ${n}. `.repeat(12));
  for (const n of [2, 17, 32]) blocks[id(n)]!.text = text(`Changed ${n}. `.repeat(25));
  for (const n of [7, 26]) delete blocks[id(n)];
  return blocks;
}

interface Moment {
  phase: string;
  /** Each agent's names that can be read on screen. */
  names: Record<string, number>;
  /** Blocks with a mark of their own. */
  own: number;
  /** Blocks that reach out of the one region around the whole page. */
  outside: number;
  frames: { state: string; tone: string; top: number; height: number }[];
}
interface Shift {
  phase: string;
  layer: boolean;
  value: number;
}
interface Reading {
  phase: string;
  seen: Moment[];
  shifts: Shift[];
  frames: number;
}
/** Reads the marks in every animation frame, and keeps each reading that differs from the last. */
async function watch(page: Page) {
  await page.evaluate(() => {
    const seen: Moment[] = [];
    const shifts: Shift[] = [];
    const state: Reading = { phase: 'before', seen, shifts, frames: 0 };
    Object.assign(window, { regions: state });
    new PerformanceObserver((list) => {
      for (const entry of list.getEntries() as (PerformanceEntry & {
        value: number;
        sources: { node?: Node }[];
      })[])
        shifts.push({
          phase: state.phase,
          value: entry.value,
          layer: entry.sources.some(({ node }) =>
            (node instanceof Element ? node : node?.parentElement)?.closest('.block-lock-layer'),
          ),
        });
    }).observe({ type: 'layout-shift' });
    const look = () => {
      state.frames++;
      const names: Record<string, number> = {};
      for (const node of document.querySelectorAll<HTMLElement>('.block-lock-name')) {
        const { top, bottom, width } = node.getBoundingClientRect();
        if (!width || bottom <= 0 || top >= innerHeight) continue;
        if (!node.checkVisibility({ opacityProperty: true, visibilityProperty: true })) continue;
        const name = /gui-\w+/.exec(node.textContent!)?.[0] ?? node.textContent!;
        names[name] = (names[name] ?? 0) + 1;
      }
      const frames = [...document.querySelectorAll<HTMLElement>('[data-testid="block-lock"]')].map(
        (node) => ({
          state: node.dataset.updated ? 'updated' : 'working',
          tone: node.dataset.tone!,
          top: Math.round(node.getBoundingClientRect().top + scrollY),
          height: Math.round(node.getBoundingClientRect().height),
        }),
      );
      const own = document.querySelectorAll('[data-recent-update]').length;
      const region = document.querySelector('[data-testid="block-lock"]')?.getBoundingClientRect();
      const outside = region
        ? [...document.querySelectorAll('[data-block-id]')].filter((node) => {
            const { top, bottom, height } = node.getBoundingClientRect();
            return height && (top < region.top - 1 || bottom > region.bottom + 1);
          }).length
        : 0;
      const next = { phase: state.phase, names, own, outside, frames };
      const last = seen.at(-1);
      if (JSON.stringify(next) !== JSON.stringify(last)) seen.push(next);
      requestAnimationFrame(look);
    };
    look();
  });
  const phase = (name: string) =>
    page.evaluate((name) => {
      (window as unknown as { regions: Reading }).regions.phase = name;
    }, name);
  const read = () => page.evaluate(() => (window as unknown as { regions: Reading }).regions);
  return { phase, read };
}

async function open(page: Page, width: number, theme = 'light') {
  await page.addInitScript((value) => localStorage.setItem('tmt-ui-theme', value), theme);
  await page.emulateMedia({ colorScheme: theme as 'light' | 'dark' });
  await page.setViewportSize({ width, height: 900 });
  await page.route('**/sdk/mount', (route) => route.fulfill({ status: 204 }));
  await page.goto('/test/ask-page-browser.html');
  await run(page, 'mount', { structured: true });
  await run(page, 'setBlocks', workPage());
  await expect(page.locator(`[data-block-id="${id(45)}"]`)).toBeAttached();
  await expect(page.locator(`[data-block-id="${id(18)}"]`)).toBeAttached();
}
const frames = (page: Page) => page.getByTestId('block-lock');
const top45 = Array.from({ length: 45 }, (_, n) => id(n + 1));

for (const [width, theme] of [
  [1440, 'light'],
  [980, 'dark'],
  [390, 'light'],
] as const)
  test(`a whole page locked and rewritten in one batch stays one region with one name at ${width} in ${theme}`, async ({
    page,
  }, info) => {
    await open(page, width, theme);
    const { phase, read } = await watch(page);
    const shot = (name: string) => page.screenshot({ path: info.outputPath(`${name}.png`) });
    await phase('lock');
    await run(page, 'setEditLocks', [lock(top45)]);
    await expect(frames(page).first()).toBeVisible();
    await shot('1-locked');
    // The outline marks every section with a locked block; a phone's bar has one mark.
    const marks = (state: string) =>
      page.locator(
        width > 900
          ? `.page-outline-bar[data-agent="${state}"], .page-outline-list [data-agent="${state}"]`
          : `.page-outline [data-agent="${state}"]`,
      );
    await expect(marks('working').first()).toBeVisible();
    await phase('batch');
    await run(page, 'setBlocks', batch(workPage()));
    await expect(page.locator(`[data-block-id="${id(229)}"]`)).toBeAttached();
    await shot('2-batch');
    await phase('release');
    await run(page, 'setEditLocks', [lock(top45, { revision: '2', released: true })]);
    await expect(frames(page).first()).toHaveAttribute('data-updated', 'true');
    await expect(marks('updated').first()).toBeVisible();
    await shot('3-updated');
    await expect(frames(page)).toHaveCount(0);
    await expect(page.locator('.page-outline [data-agent]')).toHaveCount(0);
    const { seen, shifts, frames: count } = await read();
    await info.attach('frames', { body: JSON.stringify({ count, seen, shifts }, null, 1) });
    const most = {
      regions: Math.max(...seen.map((row) => row.frames.length)),
      names: Math.max(...seen.map((row) => Math.max(0, ...Object.values(row.names)))),
    };
    expect(most).toEqual({ regions: 1, names: 1 });
    // The blocks were new on the page just before the lock: no mark of theirs stands in the region.
    expect(seen.filter((row) => row.frames.length && row.own)).toEqual([]);
    // The region holds every block in the frame that draws them.
    expect(seen.filter((row) => row.outside)).toEqual([]);
    // It appears once, and stays until it has faded.
    const states = seen.map((row) => row.frames[0]?.state ?? '');
    expect(states.filter((state, at) => state !== states[at - 1])).toEqual([
      '',
      'working',
      'updated',
      '',
    ]);
    // The region turns to "updated" where it is.
    const [working, updated] = ['working', 'updated'].map((state) =>
      seen.filter((row) => row.frames[0]?.state === state),
    );
    const { top, height } = working!.at(-1)!.frames[0]!;
    for (const row of updated!) expect(row.frames[0]).toMatchObject({ top, height });
    // Only the batch itself moves blocks; no mark ever counts as moved.
    expect(shifts.filter((row) => row.layer || row.phase !== 'batch')).toEqual([]);
  });
