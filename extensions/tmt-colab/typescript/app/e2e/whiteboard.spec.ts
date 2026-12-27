import { expect, test, type Page } from '@playwright/test';
import type { Board } from '../src/board/structure.js';
import { fixturePage, runAsk } from './ask-fixture.js';
import { capturePath } from './captures.js';

/** The whiteboard of a conversation (#9466): drawn on, given, sent, found again, drawn by an agent. */
const LOGIN = `<div style="padding:40px 28px 60px;font:15px/1.5 system-ui">
<h2>Welcome back</h2><p>Email</p><p>Password</p><button>Log in</button></div>`;

const asked: string[] = [];
async function openPage(
  page: Page,
  [width, height]: readonly [number, number],
  structuredMarkup = LOGIN,
) {
  asked.length = 0;
  page.on('request', (request) => {
    if (/^https?:/.test(request.url())) asked.push(request.url());
  });
  await page.setViewportSize({ width, height });
  await page.goto(fixturePage);
  await runAsk(page, 'mount', {
    attachments: true,
    structured: true,
    structuredKind: 'mockup',
    structuredMarkup,
    pageTitle: 'Log in on a phone',
  });
}
const board = (page: Page) => page.getByRole('region', { name: 'Whiteboard' });
const surface = (page: Page) => page.locator('.board-surface');
const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true });
/** The board as an agent reads it. */
const items = async (page: Page) =>
  page.evaluate(async () => {
    const { tmtBoard } = window as unknown as {
      tmtBoard?: { give(): Promise<{ structure: Board }> };
    };
    return tmtBoard ? (await tmtBoard.give()).structure.items : [];
  });
const kinds = async (page: Page) => (await items(page)).map(({ kind }) => kind);
async function stroke(page: Page, points: readonly (readonly [number, number])[]) {
  const box = (await surface(page).boundingBox())!;
  const [first, ...rest] = points.map(([x, y]) => [box.x + x, box.y + y] as const);
  await page.mouse.move(...first!);
  await page.mouse.down();
  for (const point of rest) await page.mouse.move(...point);
  await page.mouse.up();
}
/** As the serve has it: with the places and the colors that `tmt page board draw` gave. */
const agentDraws = (page: Page) => {
  const color = 'blue';
  return runAsk(page, 'agentDraws', {
    by: 'planner',
    items: [
      { id: 'a', kind: 'box', text: 'Log in', at: [320, 80, 150, 58], color, order: 'aA' },
      {
        id: 'b',
        kind: 'box',
        text: 'Back to the page',
        at: [580, 80, 180, 58],
        color,
        order: 'aB',
      },
      { id: 'c', kind: 'arrow', from: 'a', to: 'b', text: 'done', color, order: 'aC' },
    ],
  });
};
/** The first board loads the drawing component, which has nothing to do with what comes onto it. */
const boardIsOpen = (page: Page) => expect(button(page, 'Give to agent')).toBeEnabled();
async function openBoard(page: Page) {
  await button(page, 'Whiteboard').click();
  await boardIsOpen(page);
}
/** Done once Chat stands: a press on a button that still slides in can end beside it (#9547). */
const openChat = async (page: Page) => {
  await page.getByRole('button', { name: /^Chat/ }).first().click();
  await expect(button(page, 'Whiteboard')).toBeVisible();
  await expect(page.locator('[data-side-panel-moving]')).toHaveCount(0);
};
const capture = async (page: Page, name: string) => {
  if (process.env.COLAB_CAPTURE_DIR)
    await page.screenshot({ path: capturePath(`whiteboard-${name}.png`) });
};

test('a board whose code does not come says so, and the page stays as it is', async ({ page }) => {
  await openPage(page, [1440, 900]);
  let refused = 0;
  await page.route(/\/dock-[^/]*\.js$/, (route) => {
    refused++;
    return route.abort();
  });
  await openChat(page);
  const box = page.locator('.discussion-region [contenteditable=true]').first();
  await box.fill('Half a sentence');
  await box.evaluate((element) => Object.assign(element, { sameBox: true }));
  await button(page, 'Whiteboard').click();
  const said = page.getByRole('alert').filter({ hasText: 'The whiteboard could not be shown.' });
  await expect(said).toBeVisible();
  expect(refused).toBe(1);
  await capture(page, 'no-code-1440-light');
  // Nothing of the page was drawn again: it is the same message box, with its words.
  expect(await box.evaluate((element) => 'sameBox' in element)).toBe(true);
  await expect(box).toHaveText('Half a sentence');
  await said.getByRole('button', { name: 'Close', exact: true }).click();
  await expect(said).toBeHidden();
  // The browser does not ask for the code again, so a second press says the same.
  await button(page, 'Whiteboard').click();
  await expect(said.getByRole('button', { name: 'Reload', exact: true })).toBeVisible();
  for (const [name, width, theme] of [
    ['no-code-390-light', 390, 'light'],
    ['no-code-390-dark', 390, 'dark'],
    ['no-code-1440-dark', 1440, 'dark'],
  ] as const) {
    await page.setViewportSize({ width, height: 900 });
    await page.evaluate((theme) => (document.documentElement.dataset.theme = theme), theme);
    await capture(page, name);
  }
});

test('a mockup is drawn on with Chat closed, given, sent, and leads back', async ({ page }) => {
  await openPage(page, [1440, 900]);
  await page.locator('.tmt-block-mockup iframe').first().hover();
  await button(page, 'Draw on this').click();
  await boardIsOpen(page);
  await expect.poll(() => kinds(page)).toEqual(['picture']);
  // Chat opens beside it, and both can be used.
  const [dock, chat] = await Promise.all([
    board(page).boundingBox(),
    page.getByRole('complementary', { name: 'Page panel' }).boundingBox(),
  ]);
  expect(dock!.x + dock!.width).toBeLessThanOrEqual(chat!.x);

  const [picture] = await items(page);
  const [x, y, width, height] = await page.evaluate(
    (id) =>
      (
        window as unknown as { tmtBoard: { where(id: string): [number, number, number, number] } }
      ).tmtBoard.where(id),
    picture!.id,
  );
  await stroke(
    page,
    Array.from({ length: 40 }, (_, at) => {
      const turn = (at / 39) * 2 * Math.PI;
      return [
        x + width * (0.5 + 0.62 * Math.cos(turn)),
        y + height * (0.5 + 0.62 * Math.sin(turn)),
      ] as const;
    }),
  );
  await expect
    .poll(async () => (await items(page)).find(({ kind }) => kind === 'mark')?.around)
    .toEqual([picture!.id]);

  await button(page, 'Give to agent').click();
  const waiting = page.getByTestId('attachment-chip').filter({ visible: true });
  await expect(waiting).toHaveCount(1);
  await expect(waiting).toContainText('Board · 2 items');
  const tile = (await waiting.boundingBox())!;
  expect(tile.width).toBeGreaterThan(200);
  await capture(page, 'given');
  // Giving puts it into the message box; only the person sends.
  const sent = page.getByRole('button', { name: /^Preview whiteboard-/ });
  await expect(sent).toHaveCount(0);
  await page.locator('.tmt-side-panel [contenteditable=true]').first().click();
  await page.keyboard.type('Too tight here');
  await page.getByRole('button', { name: /^Send/ }).first().click();
  await expect(sent).toHaveCount(1);

  await button(page, 'Close the whiteboard').click();
  await expect(board(page)).toHaveCount(0);
  await sent.click();
  await expect(board(page)).toBeVisible();
  await expect.poll(async () => (await kinds(page)).sort()).toEqual(['mark', 'picture']);
  const own = new URL(page.url()).host;
  expect(asked.filter((url) => new URL(url).host !== own)).toEqual([]);
});

for (const [computer, app] of [
  ['light', 'dark'],
  ['dark', 'light'],
] as const)
  test(`a mockup comes as it is seen: ${app} here, ${computer} on the computer`, async ({
    page,
  }) => {
    await page.emulateMedia({ colorScheme: computer });
    await page.addInitScript((app) => localStorage.setItem('tmt-ui-theme', app), app);
    await openPage(
      page,
      [1440, 900],
      `<style>body { background: #fff } p { height: 300px }
@media (prefers-color-scheme: dark) { body { background: #101010 } }</style><p>Words</p>`,
    );
    const mockup = page.locator('.tmt-block-mockup iframe').first();
    await mockup.hover();
    await button(page, 'Draw on this').click();
    await boardIsOpen(page);
    await expect.poll(() => kinds(page)).toEqual(['picture']);
    const seen = await mockup
      .contentFrame()
      .locator('body')
      .evaluate((body) =>
        getComputedStyle(body).backgroundColor === 'rgb(255, 255, 255)' ? 'light' : 'dark',
      );
    const drawn = () =>
      page.evaluate(async () => {
        const { tmtBoard } = window as unknown as {
          tmtBoard: { give(): Promise<{ picture: Blob }> };
        };
        const image = await createImageBitmap((await tmtBoard.give()).picture);
        const pen = new OffscreenCanvas(1, 1).getContext('2d')!;
        pen.drawImage(image, image.width / 2, image.height * 0.7, 1, 1, 0, 0, 1, 1);
        return pen.getImageData(0, 0, 1, 1).data[0]! > 128 ? 'light' : 'dark';
      });
    await expect.poll(drawn).toBe(seen);
  });

test('the button stays on a mockup that scrolls under a resting pointer', async ({ page }) => {
  await openPage(page, [1440, 500]);
  const mockup = page.locator('.tmt-block-mockup iframe').first();
  await mockup.hover();
  const draw = button(page, 'Draw on this');
  await expect(draw).toBeVisible();
  await page.mouse.wheel(0, 60);
  await expect
    .poll(async () => {
      const [on, box] = [(await draw.boundingBox())!, (await mockup.boundingBox())!];
      return Math.round(on.y - Math.max(box.y, 60));
    })
    .toBe(8);
});

test('an agent draws beside it in blue, and Undo takes only that back', async ({ page }) => {
  await openPage(page, [1440, 900]);
  await openChat(page);
  await openBoard(page);
  await stroke(page, [
    [80, 80],
    [140, 120],
    [220, 90],
  ]);
  await expect.poll(() => kinds(page)).toEqual(['mark']);
  await agentDraws(page);
  const note = page.getByText('planner added 3 things');
  await expect(note).toBeVisible();
  expect((await items(page)).filter(({ color }) => color === 'blue').map(({ id }) => id)).toEqual([
    'a',
    'b',
    'c',
  ]);
  await capture(page, 'agent');
  // What the person draws after it stays.
  await button(page, 'Pen').click();
  await stroke(page, [
    [80, 400],
    [140, 440],
    [220, 410],
  ]);
  await expect.poll(async () => (await items(page)).length).toBe(5);
  await button(page, 'Undo what planner added').click();
  await expect.poll(() => kinds(page)).toEqual(['mark', 'mark']);
  await expect(note).toHaveCount(0);
});

test('an Undo that the board refuses can be made again', async ({ page }) => {
  await openPage(page, [1440, 900]);
  await openChat(page);
  await openBoard(page);
  await agentDraws(page);
  const note = page.getByText('planner added 3 things');
  await expect(note).toBeVisible();
  await runAsk(page, 'refuseBoardChange', 'COLAB_THREAD_RESOLVED');
  await button(page, 'Undo what planner added').click();
  await expect(button(page, 'Dismiss')).toBeVisible();
  await expect.poll(() => kinds(page)).toEqual(['box', 'box', 'arrow']);
  await button(page, 'Close the whiteboard').click();
  await openBoard(page);
  await button(page, 'Undo what planner added').click();
  await expect.poll(() => kinds(page)).toEqual([]);
  // Taken, so it stays answered.
  await button(page, 'Close the whiteboard').click();
  await openBoard(page);
  await expect(note).toHaveCount(0);
});

test('a board takes the next stroke when the page never heard that its comment was resolved', async ({
  page,
}) => {
  await openPage(page, [1440, 900]);
  await openChat(page);
  await openBoard(page);
  const draw = (y: number) =>
    stroke(page, [
      [160, y],
      [220, y + 40],
      [300, y + 10],
    ]);
  await runAsk(page, 'refuseBoardChange', 'COLAB_THREAD_RESOLVED');
  await draw(200);
  const why = page.getByText('This comment is resolved. Reopen it to draw on its board.');
  await expect(why).toBeVisible();
  expect(await kinds(page)).toEqual([]);
  await draw(300);
  await expect.poll(() => kinds(page)).toEqual(['mark']);
  await expect(why).toHaveCount(0);
});

test('on a phone, Undo goes back to what the person drew', async ({ page }) => {
  await openPage(page, [390, 844]);
  await openChat(page);
  await openBoard(page);
  await stroke(page, [
    [60, 80],
    [120, 120],
    [200, 90],
  ]);
  await expect.poll(() => kinds(page)).toEqual(['mark']);
  /** Whether the stroke lies on the screen. */
  const seen = () =>
    page.evaluate(async () => {
      const { tmtBoard } = window as unknown as {
        tmtBoard: {
          give(): Promise<{ structure: Board; view: { x: number; y: number; zoom: number } }>;
        };
      };
      const { structure, view } = await tmtBoard.give();
      const [x, y, width, height] = structure.items.find(({ kind }) => kind === 'mark')!
        .at as number[];
      const box = document.querySelector('.board-surface')!.getBoundingClientRect();
      return (
        (x! + view.x) * view.zoom >= 0 &&
        (y! + view.y) * view.zoom >= 0 &&
        (x! + width! + view.x) * view.zoom <= box.width &&
        (y! + height! + view.y) * view.zoom <= box.height
      );
    });
  expect(await seen()).toBe(true);
  await agentDraws(page);
  await expect(page.getByText('planner added 3 things')).toBeVisible();
  // A phone has no room for both, so it shows what is new.
  await expect.poll(seen).toBe(false);
  await button(page, 'Undo what planner added').click();
  await expect.poll(() => kinds(page)).toEqual(['mark']);
  await expect.poll(seen).toBe(true);
});

test('a closed board shows that an agent drew on it, until a person says Keep', async ({
  page,
}) => {
  await openPage(page, [1440, 900]);
  await openChat(page);
  await expect(button(page, 'Whiteboard')).toBeVisible();
  await agentDraws(page);
  const marked = button(page, 'Whiteboard, an agent drew on it');
  await expect(marked).toBeVisible();
  await capture(page, 'agent-closed');
  await marked.click();
  const note = page.getByText('planner added 3 things');
  await expect(note).toBeVisible();
  // Nobody has decided yet.
  await button(page, 'Close the whiteboard').click();
  await expect(button(page, 'Whiteboard')).toBeVisible();
  await openBoard(page);
  await expect(note).toBeVisible();
  await button(page, 'Keep').click();
  await expect(note).toHaveCount(0);
  await button(page, 'Close the whiteboard').click();
  await openBoard(page);
  await expect.poll(() => kinds(page)).toEqual(['box', 'box', 'arrow']);
  await expect(note).toHaveCount(0);
});

test('its keys pick the tools, also with Zhuyin, and stay out of Chat', async ({ page }) => {
  await openPage(page, [1440, 900]);
  await openChat(page);
  await openBoard(page);
  const tool = page.locator('.board-canvas');
  const TOOLS = {
    1: 'selection',
    2: 'rectangle',
    3: 'diamond',
    4: 'ellipse',
    5: 'arrow',
    6: 'line',
    7: 'freedraw',
    8: 'text',
    0: 'eraser',
    r: 'rectangle',
    h: 'hand',
  };
  for (const [key, name] of Object.entries(TOOLS)) {
    await page.keyboard.press(key);
    await expect(tool).toHaveAttribute('data-tool', name);
  }
  const chooser = page.waitForEvent('filechooser');
  await page.keyboard.press('9');
  await chooser;
  // An input method gives its own letter for the key; the place of the key decides.
  const session = await page.context().newCDPSession(page);
  for (const [key, code, name] of [
    ['ㄉ', 'Digit2', 'rectangle'],
    ['ㄣ', 'KeyP', 'freedraw'],
  ] as const) {
    for (const type of ['rawKeyDown', 'keyUp'] as const)
      await session.send('Input.dispatchKeyEvent', { type, key, code });
    await expect(tool).toHaveAttribute('data-tool', name);
  }

  const chat = page.locator('.tmt-side-panel [contenteditable=true]').first();
  await expect(board(page)).toHaveAttribute('data-keys', 'true');
  await chat.click();
  await expect(board(page)).not.toHaveAttribute('data-keys');
  await page.keyboard.type('2 boxes');
  await expect(chat).toHaveText('2 boxes');
  await expect(tool).toHaveAttribute('data-tool', 'freedraw');

  // Escape ends one thing at a time: the list, the tool, then the board.
  await button(page, 'Pen').click();
  await page.keyboard.press('?');
  const list = page.getByRole('group', { name: 'Keys of the board' });
  await expect(list).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(list).toHaveCount(0);
  await page.keyboard.press('Escape');
  await expect(tool).toHaveAttribute('data-tool', 'selection');
  // The menu under + closes before the board, too.
  await button(page, 'More to add').click();
  await expect(button(page, 'More to add')).toHaveAttribute('aria-expanded', 'true');
  await page.keyboard.press('Escape');
  await expect(button(page, 'More to add')).toHaveAttribute('aria-expanded', 'false');
  await expect(board(page)).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(board(page)).toHaveCount(0);
});

test('it asks no host for a picture that was copied by its address, and opens nothing of its own', async ({
  page,
}) => {
  await openPage(page, [1440, 900]);
  await openChat(page);
  await openBoard(page);
  await button(page, 'Select').click();
  const pastes = (kinds: Record<string, string>) =>
    page.evaluate((kinds) => {
      const clipboardData = new DataTransfer();
      for (const [type, text] of Object.entries(kinds)) clipboardData.setData(type, text);
      document
        .querySelector('.board-surface .excalidraw')!
        .dispatchEvent(
          new ClipboardEvent('paste', { clipboardData, bubbles: true, cancelable: true }),
        );
    }, kinds);
  await page.locator('.board-surface').hover();
  await pastes({
    'text/html': '<p>Before</p><img src="https://pictures.example/a.png"><p>After</p>',
    'text/plain': 'Before After',
  });
  await expect(page.getByText(/^The picture is not on the board/)).toBeVisible();
  await expect.poll(async () => JSON.stringify(await items(page))).toContain('After');
  expect(await kinds(page)).not.toContain('picture');

  // What the component would open over the page: its search, menus, pickers, palette and charts.
  const opened = page.locator(
    '.excalidraw-modal-container > *, .excalidraw [role=dialog], .excalidraw .sidebar, .excalidraw .popover, .excalidraw .context-menu, [data-radix-popper-content-wrapper]',
  );
  await page.keyboard.press('ControlOrMeta+a');
  for (const key of [
    'ControlOrMeta+f',
    's',
    'g',
    'Shift+f',
    'ControlOrMeta+k',
    'ControlOrMeta+/',
    'ControlOrMeta+Shift+e',
    'Alt+/',
  ]) {
    await page.keyboard.press(key);
    await expect(opened.filter({ visible: true }), key).toHaveCount(0);
  }
  await page.locator('.board-surface').click({ button: 'right' });
  await expect(opened.filter({ visible: true })).toHaveCount(0);
  await pastes({ 'text/plain': 'Month\tSold\nMay\t3\nJune\t5' });
  // A table comes as words.
  await expect.poll(async () => JSON.stringify(await items(page))).toContain('June');
  await expect(opened.filter({ visible: true })).toHaveCount(0);
  // The warning is still there. It makes room for the question, and comes back without an answer.
  const warning = page.getByText(/^The picture is not on the board/);
  const give = board(page).getByRole('button', { name: 'Give to agent' });
  const question = board(page).getByRole('group', { name: 'What to give' });
  for (const size of [
    { width: 390, height: 844 },
    { width: 1440, height: 900 },
  ]) {
    await page.setViewportSize(size);
    await expect(warning).toBeVisible();
    await give.click();
    await expect(warning).toHaveCount(0);
    for (const name of ['Whole board', 'Only what I selected'])
      await question.getByRole('button', { name }).click({ trial: true });
    await capture(page, `give-after-warning-${size.width}`);
    await give.click();
    await expect(question).toHaveCount(0);
  }
  await expect(warning).toBeVisible();
  await page.locator('.board-surface').hover();
  await give.click();
  await question.getByRole('button', { name: 'Whole board' }).click();
  await expect(question).toHaveCount(0);
  await expect(warning).toHaveCount(0);
  await board(page)
    .locator('.board-surface')
    .click({ position: { x: 30, y: 300 } });
  // The keys still reach the board.
  await page.keyboard.press('2');
  await expect(page.locator('.board-canvas')).toHaveAttribute('data-tool', 'rectangle');
  expect(asked.filter((url) => !url.startsWith(new URL(page.url()).origin))).toEqual([]);
});

test('on a phone the board and Chat change places and nothing is lost', async ({ page }) => {
  await openPage(page, [390, 844]);
  await openChat(page);
  const chat = page.locator('.discussion-region [contenteditable=true]').first();
  await chat.click();
  await page.keyboard.type('Look at this');
  await openBoard(page);
  await stroke(page, [
    [60, 80],
    [160, 140],
    [260, 90],
  ]);
  await expect.poll(() => kinds(page)).toEqual(['mark']);
  await capture(page, 'phone');
  const change = page.getByRole('group', { name: 'Chat or board' });
  await change.getByRole('button', { name: 'Chat' }).click();
  await expect(board(page)).toBeHidden();
  await expect(chat).toHaveText('Look at this');
  await change.getByRole('button', { name: 'Board', exact: true }).click();
  await expect(board(page)).toBeVisible();
  expect(await kinds(page)).toEqual(['mark']);
  // Every bar stays on the screen.
  const bar = (await page.getByRole('toolbar', { name: 'Drawing tools' }).boundingBox())!;
  expect(bar.x).toBeGreaterThanOrEqual(0);
  expect(bar.x + bar.width).toBeLessThanOrEqual(390);
  await button(page, 'Give to agent').click();
  await expect(chat).toHaveText('Look at this');
  await expect(page.getByTestId('attachment-chip').filter({ visible: true })).toHaveCount(1);
});

test('a smaller window opens the board where something is drawn', async ({ page }) => {
  await openPage(page, [1440, 900]);
  await openChat(page);
  await openBoard(page);
  const { width } = (await surface(page).boundingBox())!;
  await stroke(page, [
    [width - 160, 200],
    [width - 120, 240],
    [width - 60, 210],
  ]);
  await expect.poll(() => kinds(page)).toEqual(['mark']);
  const [{ id } = { id: '' }] = await items(page);
  const where = () =>
    page.evaluate(
      (one) =>
        (
          window as unknown as { tmtBoard?: { where(id: string): number[] | undefined } }
        ).tmtBoard?.where(one),
      id,
    );
  expect((await where())![0]).toBeGreaterThan(390);
  await button(page, 'Close the whiteboard').click();
  await page.setViewportSize({ width: 390, height: 844 });
  await openBoard(page);
  const [left, top, across, down] = (await where())!;
  const small = (await surface(page).boundingBox())!;
  expect(left).toBeGreaterThanOrEqual(0);
  expect(top).toBeGreaterThanOrEqual(0);
  expect(left! + across!).toBeLessThanOrEqual(small.width);
  expect(top! + down!).toBeLessThanOrEqual(small.height);
});

test('what every tool draws comes back from the kept items alone', async ({ page }) => {
  await openPage(page, [1440, 900]);
  await openChat(page);
  await openBoard(page);
  const kept = () =>
    page.evaluate(() => (window as unknown as { tmtBoard: { items(): Board } }).tmtBoard.items());
  const press = (key: string) => page.keyboard.press(key);
  const draw = async (key: string, points: readonly (readonly [number, number])[]) => {
    await press(key);
    await stroke(page, points);
  };
  const count = async (many: number) =>
    expect.poll(async () => (await kept()).items.length).toBe(many);
  await draw('2', [
    [60, 60],
    [200, 130],
  ]);
  await draw('3', [
    [320, 50],
    [480, 150],
  ]);
  await draw('4', [
    [60, 260],
    [200, 340],
  ]);
  await count(3);
  // Joined at both ends, away from the middle; then one with a loose end that goes up and left.
  await draw('5', [
    [203, 75],
    [260, 80],
    [330, 100],
  ]);
  await draw('5', [
    [600, 300],
    [560, 280],
    [500, 220],
  ]);
  await draw('6', [
    [560, 420],
    [600, 400],
    [700, 340],
  ]);
  await draw('7', [
    [300, 260],
    [340, 300],
    [380, 250],
    [420, 320],
  ]);
  await count(7);
  await press('8');
  const box = (await surface(page).boundingBox())!;
  await page.mouse.click(box.x + 300, box.y + 420);
  await page.keyboard.type('Two words');
  await press('Escape');
  await press('n');
  await expect(page.locator('textarea.excalidraw-wysiwyg')).toBeFocused();
  await page.keyboard.type('A note');
  await press('Escape');
  await count(9);
  await draw('f', [
    [40, 480],
    [240, 620],
  ]);
  await count(10);
  // By hand, turned, larger, in a group and another color: one selection of each.
  await press('1');
  await page.mouse.click(box.x + 60, box.y + 90);
  await button(page, 'Drawn by hand').click();
  await button(page, 'blue').click();
  await page.keyboard.press('ControlOrMeta+a');
  await page.keyboard.press('ControlOrMeta+g');
  // Escape lets go of the selection first; the board stays.
  await press('Escape');
  await expect(page.locator('.board-style')).toHaveCount(0);
  await expect(board(page)).toBeVisible();

  const before = await kept();
  expect(before.items.map(({ kind }) => kind).toSorted()).toEqual(
    ['arrow', 'arrow', 'box', 'box', 'box', 'frame', 'line', 'mark', 'note', 'words'].toSorted(),
  );
  expect(before.items.find(({ hand }) => hand)).toMatchObject({ kind: 'box', color: 'blue' });
  await capture(page, 'drawn-first');
  await page.evaluate((board) => {
    const { tmtBoard } = window as unknown as { tmtBoard: { draw(board: Board): void } };
    tmtBoard.draw({ board: 1, items: [] });
    tmtBoard.draw(board);
  }, before);
  await expect.poll(kept).toEqual(before);
  await capture(page, 'drawn-again');
  // Once more, so that nothing wanders a little each time it is opened.
  await page.evaluate(
    (board) =>
      (window as unknown as { tmtBoard: { draw(board: Board): void } }).tmtBoard.draw(board),
    await kept(),
  );
  await expect.poll(kept).toEqual(before);
});

for (const [width, scheme] of [
  [1440, 'light'],
  [1440, 'dark'],
  [390, 'light'],
  [390, 'dark'],
] as const)
  test(`a board is kept as a page at ${width}, ${scheme}`, async ({ page }) => {
    await page.emulateMedia({ colorScheme: scheme });
    await openPage(page, [width, 844]);
    await openChat(page);
    await openBoard(page);
    const areas = page.getByRole('button', { name: /^This Chat.s board/ });
    const name = page.getByRole('textbox', { name: 'Name of the page' });
    const keep = button(page, 'Keep');
    await areas.click();
    await expect(keep).toBeDisabled();
    await name.fill('Checkout, first idea');
    await name.press('Enter');
    await expect(page.getByRole('alert')).toHaveText('Draw something first.');
    // The name is still there for the next press.
    await expect(name).toHaveValue('Checkout, first idea');
    await areas.click();
    await stroke(page, [
      [80, 180],
      [140, 220],
      [220, 190],
    ]);
    await expect.poll(() => kinds(page)).toEqual(['mark']);
    await areas.click();
    await name.fill('Checkout, first idea');
    await capture(page, `keep-${width}-${scheme}`);
    await runAsk(page, 'boardHolds', 'board-keep');
    await keep.click();
    // The answer takes long. The list of areas was put away and opened again in the meantime.
    const busy = button(page, 'Keeping…');
    await expect(busy).toBeDisabled();
    await areas.click();
    await expect(busy).toHaveCount(0);
    await areas.click();
    await expect(busy).toBeDisabled();
    await expect(name).toHaveValue('Checkout, first idea');
    await runAsk(page, 'boardReleases');
    const link = page.getByRole('link', { name: 'Open the page' });
    await expect(page.locator('.board-keep').getByText('Kept as TMT-321')).toBeVisible();
    await expect(link).toHaveAttribute('href', /00000000-0000-4000-8000-0000000000aa$/);
    await expect(name).toHaveCount(0);
    await capture(page, `kept-${width}-${scheme}`);
    await areas.click();
    // The board says it without its list, where there is room.
    await expect(page.getByRole('link', { name: 'Kept as TMT-321' })).toBeVisible({
      visible: width > 760,
    });
    await capture(page, `kept-open-${width}-${scheme}`);
  });
