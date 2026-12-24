import { readFileSync } from 'node:fs';
import { expect, test, type Page } from '@playwright/test';
import { chatAction } from '../test/page-actions.js';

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

for (const [width, theme] of [
  [1440, 'dark'],
  [390, 'light'],
] as const)
  test(`a block changed before its lock leaves its own mark for the region's at ${width} in ${theme}`, async ({
    page,
  }, info) => {
    await open(page, width, theme);
    const own = page.locator(`[data-block-id="${id(2)}"][data-recent-update]`);
    // The marks of the page's first blocks have gone, so the one below is this change's.
    await expect(page.locator('[data-recent-update]')).toHaveCount(0, { timeout: 15_000 });
    const { read } = await watch(page);
    const changed = workPage();
    changed[id(2)]!.text = text('Changed without a lock.');
    await run(page, 'setBlocks', changed);
    await expect(own).toBeVisible();
    await page.screenshot({ path: info.outputPath('1-own-mark.png') });
    await run(page, 'setEditLocks', [lock([id(2), id(5)])]);
    await expect(frames(page)).toHaveCount(1);
    await expect(own).toHaveCount(0);
    await page.screenshot({ path: info.outputPath('2-locked.png') });
    // Block 4 is not locked, but stands in the region, between two blocks that are.
    const again = structuredClone(changed);
    again[id(2)]!.text = text('Changed under the lock.');
    again[id(4)]!.text = text('Changed beside the lock.');
    await run(page, 'setBlocks', again);
    await run(page, 'setEditLocks', [lock([id(2), id(5)], { revision: '2', released: true })]);
    await expect(frames(page).first()).toHaveAttribute('data-updated', 'true');
    await expect(frames(page)).toHaveCount(0);
    const { seen } = await read();
    expect(seen.some((row) => row.own)).toBe(true);
    expect(seen.filter((row) => row.frames.length && row.own)).toEqual([]);
  });

for (const theme of ['light', 'dark'] as const)
  test(`the open outline names the sections two agents are in, in their colours, in ${theme}`, async ({
    page,
  }, info) => {
    await open(page, 1440, theme);
    await run(page, 'setEditLocks', [
      lock([id(2)]),
      lock([id(9), id(12)], { agent: 2, name: 'gui-codex' }),
    ]);
    await expect(frames(page)).toHaveCount(2);
    await page.locator('.page-outline-strip').hover();
    const dots = page.locator('.page-outline-list .page-outline-agent');
    // Section 1 holds both agents, section 11 the second one only.
    await expect(dots).toHaveCount(2);
    await expect(dots.first()).toBeVisible();
    // The list's own fade ends before its colours are read.
    await page.locator('.page-outline-float').evaluate(async (node) => {
      const fades = node
        .getAnimations({ subtree: true })
        .filter((one) => one instanceof CSSTransition);
      await Promise.all(fades.map((one) => one.finished.catch(() => {})));
    });
    const marks = (await page.evaluate(() => ({
      dots: [...document.querySelectorAll('.page-outline-list .page-outline-agent')].map((dot) => [
        dot.closest('button')!.innerText.replace(/\s+/g, ' ').trim(),
        [...new Set(getComputedStyle(dot).backgroundImage.match(/(rgb|color)\([^)]+\)/g))],
      ]),
      frames: [...document.querySelectorAll('.block-lock-dot')].map(
        (dot) => getComputedStyle(dot).backgroundColor,
      ),
    }))) as { dots: [string, string[]][]; frames: string[] };
    await page.screenshot({ path: info.outputPath('outline.png') });
    expect(marks.dots.map(([title]) => title)).toEqual([
      expect.stringContaining('Section 1'),
      expect.stringContaining('Section 11'),
    ]);
    expect(new Set(marks.frames).size).toBe(2);
    expect(new Set(marks.dots[0]![1])).toEqual(new Set(marks.frames));
    expect(marks.dots[1]![1]).toHaveLength(1);
    expect(marks.frames).toContain(marks.dots[1]![1][0]);
  });

test('a region stays around its blocks while the side panel opens, turns round and closes', async ({
  page,
}, info) => {
  await open(page, 1440);
  await run(page, 'setEditLocks', [lock(top45)]);
  await expect(frames(page)).toHaveCount(1);
  const { read } = await watch(page);
  const settle = () => expect(page.locator('[data-side-panel-moving]')).toHaveCount(0);
  const panel = page.locator('.tmt-side-panel[aria-label="Page panel"]');
  await chatAction(page).click();
  await expect(panel).toBeVisible();
  await settle();
  await page.screenshot({ path: info.outputPath('open.png') });
  await chatAction(page).click();
  await chatAction(page).click();
  await settle();
  await expect(panel).toBeVisible();
  await chatAction(page).click();
  await settle();
  await expect(panel).toBeHidden();
  const { seen } = await read();
  expect(seen.filter((row) => row.frames.length !== 1)).toEqual([]);
  expect(seen.filter((row) => row.outside)).toEqual([]);
  expect(Math.max(...seen.map((row) => row.names['gui-claude'] ?? 0))).toBe(1);
});

test('a lock let go without a change fades as it was and never says it updated', async ({
  page,
}) => {
  await open(page, 1440);
  await expect(page.locator('[data-recent-update]')).toHaveCount(0, { timeout: 15_000 });
  const { read } = await watch(page);
  await run(page, 'setEditLocks', [lock([id(2), id(3)])]);
  await expect(frames(page)).toHaveCount(1);
  await run(page, 'setEditLocks', [lock([id(2), id(3)], { revision: '2', released: true })]);
  await expect(frames(page)).toHaveCount(0);
  const { seen } = await read();
  expect(new Set(seen.flatMap((row) => row.frames.map(({ state }) => state)))).toEqual(
    new Set(['working']),
  );
});

test.use({video:'on',permissions:['clipboard-read','clipboard-write']})
for(const width of [1440,390]) test('9057 attack outline '+width,async({page},info)=>{
 await open(page,width)
 await run(page,'setEditLocks',[lock([id(2),id(3)])])
 await expect(frames(page).first()).toBeVisible()
 const b=(n:number)=>page.locator('[data-block-id="'+id(n)+'"]').first()
 await b(1).click({position:{x:48,y:14}})
 const strip=page.locator('.page-outline-strip')
 if(await strip.isVisible())await strip.hover()
 const fs=await import('node:fs')
 let i=0
 for(const key of ['ArrowDown','Control+End','Shift+ArrowDown','Control+c','ArrowDown','ArrowUp','Enter']){
   await page.keyboard.press(key)
   const state=await page.evaluate(()=>({active:document.activeElement?.closest('[data-block-id]')?.getAttribute('data-block-id'),selected:[...document.querySelectorAll('[data-block-id][data-selected]')].map(e=>e.getAttribute('data-block-id')),outline:document.querySelector('.page-outline-list')?.getBoundingClientRect().width,scroll:scrollY}))
   fs.appendFileSync(info.outputPath('outline.jsonl'),JSON.stringify({key,...state,clip:key==='Control+c'?await page.evaluate(()=>navigator.clipboard.readText()):undefined})+'\n')
   await page.screenshot({path:info.outputPath(++i+'-outline.png')})
 }
})
