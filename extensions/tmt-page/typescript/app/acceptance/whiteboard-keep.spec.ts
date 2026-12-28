import { expect, test, type Page } from '@playwright/test';
import { capturePath } from '../e2e/captures.js';
import { commentsClose } from '../test/comments-region.js';
import { boardPage } from './harness/board-page.js';
import { freePort, pageAddress, run } from './harness/ask.js';
import { pairBrowser, restartColab, startDoor } from './harness/browser.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
import type { AcceptanceWorld } from './harness/world.js';

/** A whiteboard that a person keeps as a page: one board, on its page and in its conversation (#9466). */
test.afterEach(disposeActiveWorlds);

const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true });
const kinds = (page: Page) =>
  page.evaluate(() =>
    (
      (
        window as unknown as { tmtBoard?: { items(): { items: { kind: string }[] } } }
      ).tmtBoard?.items().items ?? []
    ).map(({ kind }) => kind),
  );
const areas = (page: Page) => page.getByRole('button', { name: /^This Chat.s board/ });
const isOpen = (page: Page) =>
  expect(button(page, 'Give to agent')).toBeEnabled({ timeout: 30_000 });
/** Two clicks: a box of its usual size. The board can still slide in, so it waits for its place. */
async function box(page: Page, x: number, y: number) {
  const before = (await kinds(page)).length;
  let last = '';
  await expect
    .poll(
      async () => {
        const now = JSON.stringify(await page.locator('.board-surface').boundingBox());
        const still = now === last;
        last = now;
        return still;
      },
      { intervals: [150] },
    )
    .toBe(true);
  await page.bringToFront();
  await page.locator('.excalidraw-container').focus();
  await page.keyboard.press('2');
  const at = (await page.locator('.board-surface').boundingBox())!;
  await page.mouse.move(at.x + x, at.y + y);
  await page.mouse.down();
  await page.mouse.move(at.x + x + 40, at.y + y + 30);
  await page.mouse.move(at.x + x + 110, at.y + y + 60);
  await page.mouse.up();
  await expect.poll(async () => (await kinds(page)).length).toBe(before + 1);
}
const pagesOf = (world: AcceptanceWorld) =>
  (
    JSON.parse(run(world, world.binaries.colab, ['ls', '--json'])) as {
      pages: { pageId: string; title: string; workNumber?: string }[];
    }
  ).pages;
async function drawn(world: AcceptanceWorld, link: string, width = 1440) {
  const { context } = await pairBrowser(world, 'ann', { talk: true });
  const page = await context.newPage();
  await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
  await page.goto(link);
  await page.getByRole('button', { name: /^Chat/ }).first().click();
  await button(page, 'Whiteboard').click();
  await isOpen(page);
  await box(page, 160, 160);
  await expect(page.getByText('Not stored yet')).toHaveCount(0);
  return page;
}

test('a board that is kept has a page, a number and one drawing', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const link = boardPage(world, door.address);
    const ann = await drawn(world, link);

    await test.step('Keep makes the page, and the conversation says which', async () => {
      await areas(ann).click();
      await ann.getByRole('textbox', { name: 'Name of the page' }).fill('Checkout, first idea');
      await button(ann, 'Keep').click();
      await expect(ann.getByRole('link', { name: 'Open the page' })).toBeVisible();
    });
    const page = pagesOf(world).find(({ title }) => title === 'Checkout, first idea')!;
    expect(page.workNumber).toMatch(/^[A-Z]+-\d+$/);
    await expect(ann.getByText(`Kept as ${page.workNumber}`).first()).toBeVisible();

    const bob = await ann.context().newPage();
    await test.step('the page is that board, under its own name in the tabs', async () => {
      await bob.setViewportSize({ width: 1440, height: 900 });
      await bob.goto(new URL(pageAddress(page), link).href);
      await isOpen(bob);
      await expect(
        bob.getByRole('heading', { name: 'Checkout, first idea' }).first(),
      ).toBeVisible();
      await expect(bob.locator(`[data-document-tab="${page.pageId}"]:visible`)).toContainText(
        'Checkout, first idea',
      );
      expect(await kinds(bob)).toEqual(['box']);
    });

    await test.step('nothing lies on it or beside it, with Chat closed, open, and after an outline', async () => {
      const outlined = JSON.parse(
        run(world, world.binaries.colab, ['create', '--title', 'Plan', '--no-open', '--json']),
      ) as { pageId: string; workNumber: string };
      for (const heading of ['Scope', 'Steps', 'Open questions'])
        run(world, world.binaries.colab, [
          'block',
          'insert',
          outlined.pageId,
          '--type',
          'heading',
          '--text',
          heading,
        ]);
      const chat = bob.locator('.discussion-region [contenteditable=true]').first();
      const look = async (state: string, width: number) => {
        // Both slide: they are measured where they come to rest.
        let last = '';
        const places = () =>
          bob.evaluate(() => {
            const at = (selector: string) => {
              const all = [...document.querySelectorAll(selector)].map((one) =>
                one.getBoundingClientRect(),
              );
              const seen = all.find(({ width, height }) => width > 0 && height > 0);
              return seen && [seen.left, seen.top, seen.right, seen.bottom].map(Math.round);
            };
            return {
              board: at('.board-surface'),
              tools: at('.tmt-side-rail'),
              panel: at('.tmt-side-panel'),
            };
          });
        await expect
          .poll(
            async () => {
              const now = JSON.stringify(await places());
              const still = now === last;
              last = now;
              return still;
            },
            { intervals: [250] },
          )
          .toBe(true);
        const { board, tools, panel } = JSON.parse(last) as Record<string, number[] | undefined>;
        // On a phone an open Chat covers the page. Otherwise the board ends beside or above both.
        if (board && (width > 760 || !panel))
          for (const other of [tools, panel])
            if (other)
              expect(board[2]! <= other[0]! || board[3]! <= other[1]!, `${state}: ${last}`).toBe(
                true,
              );
        for (const colorScheme of ['dark', 'light'] as const) {
          if (!process.env.COLAB_CAPTURE_DIR) break;
          await bob.emulateMedia({ colorScheme });
          await bob.screenshot({
            path: capturePath(`whiteboard-kept-page-${state}-${width}-${colorScheme}.png`),
            animations: 'disabled',
          });
        }
      };
      for (const width of [1440, 390]) {
        await bob.setViewportSize({ width, height: width === 390 ? 844 : 900 });
        // As it opens there: a window that only gets smaller keeps its place on the board.
        await bob.reload();
        await isOpen(bob);
        await look('closed', width);
        await bob.getByRole('button', { name: /^Chat/ }).first().click();
        await expect(chat).toBeVisible();
        await look('chat', width);
        // The window keeps that Chat is open, also over a reload.
        await commentsClose(bob, 'empty').click();
        await expect(chat).toBeHidden();
      }
      await bob.setViewportSize({ width: 1440, height: 900 });
      await bob.goto(new URL(pageAddress(outlined), link).href);
      await expect(bob.getByText('Open questions').first()).toBeVisible();
      await bob.getByRole('button', { name: 'Open outline column' }).click();
      await look('outline-before', 1440);
      await bob.goBack();
      await isOpen(bob);
      await look('after-outline', 1440);
    });

    await test.step('what is drawn on one is on the other', async () => {
      await box(bob, 420, 160);
      await expect.poll(() => kinds(ann)).toHaveLength(2);
      await areas(ann).click();
      await box(ann, 160, 420);
      await expect.poll(() => kinds(bob)).toHaveLength(3);
    });

    await test.step('the link goes there, and a reload still knows it', async () => {
      await ann.reload();
      await button(ann, 'Whiteboard').click();
      await isOpen(ann);
      await ann.getByRole('link', { name: `Kept as ${page.workNumber}` }).click();
      await expect(
        ann.getByRole('heading', { name: 'Checkout, first idea' }).first(),
      ).toBeVisible();
      await isOpen(ann);
      expect(await kinds(ann)).toHaveLength(3);
    });
  });
});

for (const width of [390, 1440])
  test(`the page of a kept board is in sight as it opens at ${width}`, async () => {
    test.setTimeout(120_000);
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const link = boardPage(world, door.address);
      const ann = await drawn(world, link, width);
      await areas(ann).click();
      await ann.getByRole('textbox', { name: 'Name of the page' }).fill('Checkout, first idea');
      await button(ann, 'Keep').click();
      await ann.getByRole('link', { name: 'Open the page' }).click();
      await expect(ann).toHaveTitle(/Checkout, first idea/);
      await isOpen(ann);
      for (const colorScheme of ['dark', 'light'] as const) {
        if (!process.env.COLAB_CAPTURE_DIR) break;
        await ann.emulateMedia({ colorScheme });
        await ann.screenshot({
          path: capturePath(`whiteboard-keep-opened-${width}-${colorScheme}.png`),
          animations: 'disabled',
        });
      }
      // A phone's Chat covers the whole page, so it stays behind; a wide screen keeps it beside.
      const chat = ann.locator('.tmt-side-panel:visible');
      await expect(chat).toHaveCount(width === 390 ? 0 : 1);
      expect(await kinds(ann)).toEqual(['box']);
      const seen = () =>
        ann.locator('.board-surface').evaluate((board) => {
          const { left, top, width, height } = board.getBoundingClientRect();
          return board.contains(document.elementFromPoint(left + width / 2, top + height / 2));
        });
      await expect.poll(seen).toBe(true);
    });
  });

test('a serve that is killed while a board is kept leaves one board and at most one page', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const link = boardPage(world, door.address);
    const ann = await drawn(world, link);
    await areas(ann).click();
    const name = ann.getByRole('textbox', { name: 'Name of the page' });
    await name.fill('Checkout, first idea');
    // The name goes out and the serve dies: before the mark, between it and the page, or after both.
    await button(ann, 'Keep').click();
    await door.colab.kill();
    await restartColab(world, door);
    // The tab asks again by itself.
    // CI keeps no picture of a failure, so this names what the page shows in place of the link.
    await expect
      .poll(async () => (await ann.locator('.board-dock').allInnerTexts()).join(' | '), {
        timeout: 60_000,
      })
      .toContain('Open the page');
    expect(await kinds(ann)).toEqual(['box']);
    const made = pagesOf(world).filter(({ title }) => title === 'Checkout, first idea');
    expect(made).toHaveLength(1);
    await expect(ann.getByRole('link', { name: 'Open the page' })).toHaveAttribute(
      'href',
      new RegExp(made[0]!.pageId),
    );
  });
});
for (const phone of [true]) test('QA416 keep '+(phone?'empty then phone':'offline then close'), async()=>{
 await withWorld(async world=>{
  const door=await startDoor(world,await freePort());
  const link=boardPage(world,door.address);
  const {context}=await pairBrowser(world,'case',{talk:true});
  const p=await context.newPage();
  await p.setViewportSize({width:phone?390:1440,height:900});
  await p.goto(link);
  await p.getByRole('button',{name:/^Chat/}).first().click();
  await button(p,'Whiteboard').click();
  await isOpen(p);
  const title=phone?'Pocket board':'Offline board';
  const name=p.getByRole('textbox',{name:'Name of the page'});
  if(phone){
    await areas(p).click();
    await name.fill(title);
    await name.press('Enter');
    await expect(p.getByText(/Draw something first/)).toBeVisible();
    await expect(name).toHaveValue(title);
    await areas(p).click();
  }
  const keep=async()=>{
    await box(p,130,190);
    await areas(p).click();
    await name.fill(title);
    await name.press('Enter');
    if(!phone) await button(p,'Close the whiteboard').click();
  };
  if(phone) await keep(); else await restartColab(world,door,keep);
  const made=()=>pagesOf(world).filter(row=>row.title===title);
  await expect.poll(()=>made().length,{timeout:45000}).toBe(1);
  const row=made()[0]!;
  expect(row.workNumber).toMatch(/^[A-Z]+-\d+$/);
  if(phone){
    await expect(p.locator('.board-keep').getByText('Kept as '+row.workNumber)).toBeVisible();
    await p.getByRole('link',{name:'Open the page'}).click();
  } else await p.goto(new URL(pageAddress(row),link).href);
  await isOpen(p);
  await expect(p.getByRole('heading',{name:title}).first()).toBeVisible();
  await expect.poll(()=>kinds(p)).toEqual(['box']);
  await p.screenshot({path:capturePath(title+'.png')});
  if(phone){
    const exposed=()=>p.evaluate(()=>!!document.elementFromPoint(innerWidth/2,innerHeight/2)?.closest('.board-surface'));
    try {await expect.poll(exposed,{timeout:10000,intervals:[250,500,1000]}).toBe(true);}
    finally {await p.screenshot({path:capturePath('phone-settled.png')});}
  }
  expect(made()).toHaveLength(1);
 });
});
