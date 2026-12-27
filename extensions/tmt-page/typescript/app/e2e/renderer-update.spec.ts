import { mkdirSync } from 'node:fs';
import { expect, test, type Frame, type Page } from '@playwright/test';
import { discussionThread } from '../test/comments-region.js';
import { servePageRuntime } from './page-runtime.js';
import { sheetMarkers } from './sheet-markers.js';

/**
 * A source change reaches the open frame in place when the page holds no script (#5022): the same
 * document keeps its own state (a frame-local value, inner scroll, a typed value, an opened
 * details), and the anchors and slots drawn over it are placed again. A script, an inline handler
 * or a layout change still gets a fresh frame, and so does a frame that refuses or does not answer.
 */
const fixture = '/test/ask-page-browser.tsx';
const run = (page: Page, method: string, argument?: unknown) =>
  page.evaluate(
    async ({ fixture, method, argument }) => (await import(fixture))[method](argument),
    { fixture, method, argument },
  );
const iframe = (page: Page) => page.locator('#ask-page-fixture iframe');
const frame = (page: Page) => page.frameLocator('#ask-page-fixture iframe');
async function frameDocument(page: Page): Promise<Frame> {
  const handle = await iframe(page).elementHandle();
  return (await handle!.contentFrame())!;
}
const paragraphs = Array.from(
  { length: 150 },
  (_, index) =>
    `<p id="para-${index}">Paragraph ${index} has its own unique sentence, and enough ordinary words to fill a line.</p>`,
).join('\n');
const long = (options: { color?: string; inserted?: string; extra?: string } = {}) =>
  `<style>p{color:${options.color ?? 'rgb(1, 2, 3)'}}#scroller{height:80px;overflow:auto}</style>
<p id="intro">Intro <tmt-icon id="icon" name="check"></tmt-icon></p>
<div id="scroller">${Array.from({ length: 30 }, (_, index) => `<div>Row ${index}</div>`).join('')}</div>
<input id="field" value="start">
<details id="more"><summary>More</summary><p>Inside the details.</p></details>
${options.extra ?? ''}${paragraphs.replace('<p id="para-1">', `${options.inserted ?? ''}<p id="para-1">`)}`;

/** A long page with three threads (paragraphs 0 to 2), open and ready, with a frame-local mark. */
async function open(page: Page) {
  await page.goto('/');
  await run(page, 'mount', { statusAgents: true });
  await run(page, 'largePage', { paragraphs: 3, threads: 3 });
  await run(page, 'change', long());
  await expect(frame(page).locator('#field')).toBeVisible();
  await expect(sheetMarkers(page)).toHaveCount(3);
  await (await frameDocument(page)).evaluate(() => Object.assign(window, { sameDocument: true }));
  return iframe(page).getAttribute('data-render-id');
}
const sameDocument = async (page: Page) =>
  (await frameDocument(page)).evaluate(
    () => (window as unknown as { sameDocument?: boolean }).sameDocument === true,
  );

test('a one-line edit of a script-free page keeps the frame, its state and its overlays', async ({
  page,
}) => {
  const renderId = await open(page);
  const doc = await frameDocument(page);
  await doc.locator('#scroller').evaluate((node) => (node.scrollTop = 200));
  await doc.locator('#field').fill('typed by the reader');
  await doc.locator('#more summary').click();
  await expect(doc.locator('#more')).toHaveAttribute('open', '');
  await expect(doc.locator('#icon svg')).toHaveCount(1);
  const threadId = await sheetMarkers(page).nth(1).getAttribute('data-colab-thread');
  expect(threadId).not.toBeNull();
  const marker = sheetMarkers(page, `[data-colab-thread=${JSON.stringify(threadId)}]`);
  await expect(marker).toHaveCount(1);
  await marker.click();
  const discussion = discussionThread(page);
  await expect(discussion).toBeVisible();
  const openThreadId = await discussion.getAttribute('data-thread-id');
  expect(openThreadId).toBeTruthy();
  await expect(marker).toHaveAttribute('data-colab-selected', '');
  let before: number | undefined;
  await expect
    .poll(async () => {
      before = (await marker.boundingBox())?.y;
      return before;
    })
    .toEqual(expect.any(Number));

  // The open panel makes the sheet narrower than the frame's step to smaller type (#9003), and the
  // browser keeps the same row in view. From here only the edit could move it.
  const scrolled = await doc.locator('#scroller').evaluate((node) => node.scrollTop);
  expect(scrolled).toBeGreaterThan(100);
  const digest = await iframe(page).getAttribute('data-source-digest');
  await run(
    page,
    'change',
    long({ inserted: '<p id="inserted">A new line next to a passage.</p>' }),
  );
  await expect(frame(page).locator('#inserted')).toBeVisible();
  await expect(iframe(page)).not.toHaveAttribute('data-source-digest', digest!);
  await expect(iframe(page)).toHaveAttribute('data-render-id', renderId!);
  expect(await sameDocument(page)).toBe(true);
  expect(await doc.locator('#scroller').evaluate((node) => node.scrollTop)).toBe(scrolled);
  await expect(doc.locator('#field')).toHaveValue('typed by the reader');
  await expect(doc.locator('#more')).toHaveAttribute('open', '');
  // The icon the frame drew stays drawn, and the highlights come back, placed below the new line.
  await expect(doc.locator('#icon svg')).toHaveCount(1);
  await expect(sheetMarkers(page)).toHaveCount(3);
  await expect(marker).toHaveCount(1);
  await expect.poll(async () => (await marker.boundingBox())?.y).toBeGreaterThan(before! + 10);
  await expect(discussion).toHaveAttribute('data-thread-id', openThreadId!);
  await expect(discussion).toBeVisible();
  await expect(marker).toHaveAttribute('data-colab-selected', '');
  await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');

  // A style-only patch: the author's <style> lives in the body and changes in place.
  await run(page, 'change', long({ color: 'rgb(200, 0, 0)' }));
  await expect(doc.locator('#para-5')).toHaveCSS('color', 'rgb(200, 0, 0)');
  await expect(iframe(page)).toHaveAttribute('data-render-id', renderId!);
  expect(await sameDocument(page)).toBe(true);
});

test('removing a run of sibling nodes preserves the following page and frame', async ({ page }) => {
  const renderId = await open(page);
  const doc = await frameDocument(page);
  await run(
    page,
    'change',
    long({ inserted: '<p id="first">One</p><p id="second">Two</p><p id="third">Three</p>' }),
  );
  await expect(doc.locator('#third')).toHaveText('Three');
  await doc.locator('#para-1').evaluate((node) => Object.assign(window, { keptNode: node }));
  await run(page, 'change', long());
  await expect(doc.locator('#first, #second, #third')).toHaveCount(0);
  await expect(doc.locator('#para-1')).toContainText('Paragraph 1');
  expect(
    await doc
      .locator('#para-1')
      .evaluate((node) => node === (window as unknown as { keptNode: Node }).keptNode),
  ).toBe(true);
  await expect(iframe(page)).toHaveAttribute('data-render-id', renderId!);
});

test('in-place updates report frame growth and shrinkage', async ({ page }) => {
  const renderId = await open(page);
  const element = iframe(page);
  const height = async () => (await element.boundingBox())?.height ?? 0;
  await expect.poll(height).toBeGreaterThan(4000);
  const before = await height();
  await run(page, 'change', long({ extra: '<div id="tall" style="height:500px"></div>' }));
  await expect(frame(page).locator('#tall')).toBeVisible();
  await expect.poll(height).toBeGreaterThan(before + 450);
  await expect(element).toHaveAttribute('data-render-id', renderId!);
  await run(page, 'change', long());
  await expect(frame(page).locator('#tall')).toHaveCount(0);
  await expect.poll(async () => Math.abs((await height()) - before)).toBeLessThan(3);
  await expect(element).toHaveAttribute('data-render-id', renderId!);
});

test('a selected block and frame height stay aligned as an in-place update paints', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');
  await run(page, 'mount');
  const element = iframe(page);
  const content = frame(page);
  const before =
    '<div id="shift" style="height:0px"></div><p id="selected">Exact selected text</p><div style="height:1100px"></div>';
  await run(page, 'change', before);
  await expect.poll(async () => (await element.boundingBox())?.height ?? 0).toBeGreaterThan(1100);
  const quote = content.locator('#selected');
  await quote.evaluate((node) => {
    const range = document.createRange();
    range.selectNodeContents(node);
    const selection = getSelection()!;
    selection.removeAllRanges();
    selection.addRange(range);
    document.dispatchEvent(new Event('selectionchange'));
  });
  const action = page.getByTestId('selection-ask');
  await expect(action).toBeVisible();
  const actionBefore = (await action.boundingBox())!;
  const heightBefore = (await element.boundingBox())!.height;
  await run(page, 'change', before.replace('height:0px', 'height:180px'));
  await expect(content.locator('#shift')).toHaveAttribute('style', 'height:180px');
  const captureDir = process.env.COLAB_UPDATE_CAPTURE_DIR;
  if (captureDir) mkdirSync(captureDir, { recursive: true });
  // Capture the first rendered state after the changed block arrives, before waiting for geometry.
  await page.screenshot(captureDir ? { path: `${captureDir}/selection-mid-update-1440.png` } : {});
  expect((await element.boundingBox())!.height).toBeGreaterThan(heightBefore + 150);
  expect((await action.boundingBox())!.y).toBeGreaterThan(actionBefore.y + 150);
  await run(page, 'change', before);
  await expect(content.locator('#shift')).toHaveAttribute('style', 'height:0px');
  await expect
    .poll(async () => Math.abs((await element.boundingBox())!.height - heightBefore))
    .toBeLessThan(3);
  await expect
    .poll(async () => Math.abs((await action.boundingBox())!.y - actionBefore.y))
    .toBeLessThan(3);
});

test('an edit next to a question places its slot again in the same frame', async ({ page }) => {
  await page.goto('/');
  await run(page, 'mount');
  await run(page, 'question');
  const card = page.locator('.question-inline').first();
  await expect(card).toBeVisible();
  const renderId = await iframe(page).getAttribute('data-render-id');
  const before = (await card.boundingBox())!.y;
  const source = (await run(page, 'currentSource')) as string;
  await run(
    page,
    'change',
    source.replace('<p>Before the question.</p>', '$&<div style="height:300px">Tall</div>'),
  );
  await expect(frame(page).getByText('Tall', { exact: true })).toBeVisible();
  await expect(iframe(page)).toHaveAttribute('data-render-id', renderId!);
  await expect.poll(async () => (await card.boundingBox())!.y).toBeGreaterThan(before + 250);
});

for (const [name, extra] of [
  ['a script', '<script>window.ran = true;</script>'],
  ['an inline handler', '<button onclick="1">Press</button>'],
]) {
  test(`adding ${name} gets a fresh frame`, async ({ page }) => {
    const renderId = await open(page);
    await run(page, 'change', long({ extra }));
    await expect(iframe(page)).not.toHaveAttribute('data-render-id', renderId!);
    await expect(frame(page).locator('#field')).toBeVisible();
    expect(await sameDocument(page)).toBe(false);
  });
}

test('a layout change gets a fresh frame', async ({ page }) => {
  const renderId = await open(page);
  await run(page, 'setLayout', { layout: 'column' });
  await expect(iframe(page)).not.toHaveAttribute('data-render-id', renderId!);
  await expect(frame(page).locator('#field')).toBeVisible();
  expect(await sameDocument(page)).toBe(false);
});

// The parser makes an attribute that follows a quoted value with no space, so the frame's text
// screen alone would plan a fragment here. The frame checks the parsed run too and answers remount,
// whatever key the parent computed.
for (const [name, added] of [
  ['img', '<p><img src="x"onerror="window.ran=1"></p>'],
  ['quoted title', `<p title='t'onclick="window.ran=1">Click</p>`],
]) {
  test(`the frame refuses an edit that adds a handler right after a quoted value (${name})`, async ({
    page,
  }) => {
    await page.goto('/');
    const result = await page.evaluate(async (added) => {
      const path = '/src/renderer.ts';
      const { mountRenderer } = await import(path);
      const host = document.createElement('div');
      document.body.replaceChildren(host);
      let ready!: () => void;
      const bound = new Promise<void>((resolve) => (ready = resolve));
      const handle = await mountRenderer(host, '<p id="a">one</p>\n<p id="b">two</p>', {
        signal: new AbortController().signal,
        onState: (state: string) => state === 'ready' && ready(),
      });
      await bound;
      const plain = await handle.update('<p id="a">one!</p>\n<p id="b">two</p>');
      const handler = await handle.update(`<p id="a">one!</p>\n${added}\n<p id="b">two</p>`);
      return { plain, handler };
    }, added);
    expect(result).toEqual({ plain: 'applied', handler: 'remount' });
  });
}

for (const [name, replacement] of [
  // The frame answers that the page needs a fresh frame.
  ['refuses', 'applied = false;'],
  // The frame never answers: the parent's deadline mounts afresh.
  ['never answers', 'return;'],
]) {
  test(`a frame that ${name} is replaced by a fresh one with the new source`, async ({ page }) => {
    await page.route('**/renderer.html', async (route) => {
      const response = await route.fetch();
      const body = await response.text();
      const call = 'applied = applySource(v.source);';
      if (!body.includes(call)) throw new Error('The renderer no longer applies sources there');
      await route.fulfill({ response, body: body.replace(call, replacement) });
    });
    const renderId = await open(page);
    await run(page, 'change', long({ inserted: '<p id="inserted">After the fallback.</p>' }));
    await expect(iframe(page)).not.toHaveAttribute('data-render-id', renderId!, {
      timeout: 5000,
    });
    await expect(frame(page).locator('#inserted')).toBeVisible();
    expect(await sameDocument(page)).toBe(false);
  });
}

test('a newer update supersedes an older one, and an oversized source remounts', async ({
  page,
}) => {
  await page.goto('/');
  const results = await page.evaluate(async () => {
    const path = '/src/renderer.ts';
    const { mountRenderer } = await import(path);
    const host = document.createElement('div');
    document.body.replaceChildren(host);
    let ready!: () => void;
    const bound = new Promise<void>((resolve) => (ready = resolve));
    const handle = await mountRenderer(host, '<p id="a">one</p>', {
      signal: new AbortController().signal,
      onState: (state: string) => state === 'ready' && ready(),
    });
    await bound;
    const [older, newer] = await Promise.all([
      handle.update('<p id="a">two</p>'),
      handle.update('<p id="a">three</p>'),
    ]);
    const shown = host.querySelector('iframe')!.dataset.sourceDigest;
    const oversized = await handle.update('x'.repeat(2 * 1024 * 1024 + 1));
    return {
      older,
      newer,
      oversized,
      shown,
      renderId: host.querySelector('iframe')!.dataset.renderId,
    };
  });
  expect(results).toMatchObject({ older: 'superseded', newer: 'applied', oversized: 'remount' });
  // The binding identity stays; the shown source's digest is tracked on its own.
  expect(results.renderId!.endsWith(`:${results.shown}`)).toBe(false);
  await expect(page.frameLocator('iframe').locator('#a')).toHaveText('three');
});

/**
 * The frame marks the question, review and reading blocks the parent admits (`data-colab-*`, and
 * `hidden` on a question's choices). An update keeps those marks through the morph, so the frame
 * clears them itself from a block the parent no longer admits (#5213).
 */
const block = (n: number) => `00000000-0000-4000-8000-${String(n).padStart(12, '0')}`;
const choices = '<span data-choice>Yes</span><span data-choice>No</span>';
const marks = (options: { demoted: boolean }) => {
  const question = (n: number, tag: string, heading: string) =>
    `<${tag} data-id="${block(n)}" data-kind="single" data-agent="Agent 1"><${heading}>Question ${n}?</${heading}>${choices}</${tag}>`;
  const section = (tag: string, n: number, title: boolean, extra = '') =>
    `<${tag} data-id="${block(n)}" data-agent="Agent 1"${extra}><h2${title ? ' data-title' : ''}>Section ${n}</h2><p>Body ${n}.</p></${tag}>`;
  const why = ' data-why="Read before approving"';
  return `<h1>Frame marks</h1>
${question(1, 'tmt-question', 'p data-question')}
${question(2, options.demoted ? 'div' : 'tmt-question', 'p data-question')}
${question(3, 'tmt-question', options.demoted ? 'p' : 'p data-question')}
${section('tmt-review', 4, true)}
${section('tmt-review', 5, !options.demoted)}
${section('tmt-read', 6, true, why)}
${section('tmt-read', 7, !options.demoted, why)}`;
};
/** The frame-set attributes on the block with this id, and its choices that are `hidden`. */
const marksOn = (page: Page, n: number) =>
  frameDocument(page).then((doc) =>
    doc.evaluate((id) => {
      const el = document.querySelector(`[data-id="${id}"]`)!;
      return {
        attributes: [...el.attributes]
          .map((a) => a.name)
          .filter((n) => n.startsWith('data-colab-')),
        hidden: el.querySelectorAll('[data-choice][hidden]').length,
      };
    }, block(n)),
  );

test('an update clears the frame marks from blocks the parent no longer admits', async ({
  page,
}) => {
  await page.goto('/');
  await run(page, 'mount');
  await run(page, 'change', marks({ demoted: false }));
  await expect(frame(page).locator('[data-colab-question]')).toHaveCount(3);
  await expect(frame(page).locator('[data-colab-review]')).toHaveCount(2);
  await expect(frame(page).locator('[data-colab-reading]')).toHaveCount(2);
  const renderId = await iframe(page).getAttribute('data-render-id');
  await (await frameDocument(page)).evaluate(() => Object.assign(window, { sameDocument: true }));
  const admitted = [1, 4, 6];
  const before = await Promise.all(admitted.map((n) => marksOn(page, n)));
  expect((await marksOn(page, 3)).hidden).toBe(2);
  expect(before[0].hidden).toBe(2);

  // Question 2 becomes a plain div; questions 3, review 5 and reading 7 lose the heading the parent
  // admits them by, and stay what they were otherwise.
  await run(page, 'change', marks({ demoted: true }));
  await expect(frame(page).locator('[data-colab-question]')).toHaveCount(1);
  await expect(frame(page).locator('[data-colab-review]')).toHaveCount(1);
  await expect(frame(page).locator('[data-colab-reading]')).toHaveCount(1);
  await expect(iframe(page)).toHaveAttribute('data-render-id', renderId!);
  expect(await sameDocument(page)).toBe(true);

  for (const n of [2, 3, 5, 7])
    expect(await marksOn(page, n)).toEqual({ attributes: [], hidden: 0 });
  // What is still admitted keeps exactly the marks it had, and the choices a question hides stay hidden.
  expect(await Promise.all(admitted.map((n) => marksOn(page, n)))).toEqual(before);
});

test('a first utility class added by a live edit gets a fresh frame with the compiler, and later edits stay in place', async ({
  page,
}) => {
  // The page \`open\` draws has no utility class, so its frame binds without the Tailwind compiler
  // (#6077); the fixture's earlier pages may have cached the runtime for the tab.
  await servePageRuntime(page);
  const renderId = await open(page);
  await run(
    page,
    'change',
    long({ extra: '<div id="laid" class="flex gap-2 p-4"><span>a</span><span>b</span></div>' }),
  );
  // Its first utility class needs the compiler: a fresh frame that styles it.
  await expect(iframe(page)).not.toHaveAttribute('data-render-id', renderId!);
  await expect(frame(page).locator('#laid')).toHaveCSS('padding-top', '16px');
  await expect(frame(page).locator('#laid')).toHaveCSS('display', 'flex');
  expect(await sameDocument(page)).toBe(false);
  // That frame keeps the compiler, so a further utility edit applies in place and is styled.
  await (await frameDocument(page)).evaluate(() => Object.assign(window, { sameDocument: true }));
  const compiledId = await iframe(page).getAttribute('data-render-id');
  await run(
    page,
    'change',
    long({ extra: '<div id="laid" class="grid gap-4 p-2"><span>a</span><span>b</span></div>' }),
  );
  await expect(frame(page).locator('#laid')).toHaveCSS('padding-top', '8px');
  await expect(frame(page).locator('#laid')).toHaveCSS('display', 'grid');
  await expect(iframe(page)).toHaveAttribute('data-render-id', compiledId!);
  expect(await sameDocument(page)).toBe(true);
});
