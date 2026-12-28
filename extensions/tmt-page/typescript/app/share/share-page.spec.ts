import { expect, test, type Page } from '@playwright/test';
import { createHash, randomBytes, randomUUID } from 'node:crypto';
import { readFileSync } from 'node:fs';
import {
  addFiles,
  block,
  draws,
  paragraphs,
  pasteAfter,
  Service,
  shown,
  SignIn,
  typeAtEnd,
  visitor,
  whole,
} from './service.js';
import { slowLine, typedLines, typeLines } from '../acceptance/harness/slow-line.js';

const [INTRO, SECOND, HTML, PLAIN] = Array.from({ length: 4 }, () => randomUUID());
/** Code on the page that looks for the address in every place a frame can name. */
const SPY = `<pre id="found">looking</pre><script>
  const places = { own: () => location.href, base: () => document.baseURI,
    referrer: () => document.referrer, parent: () => parent.location.href,
    hash: () => parent.location.hash, top: () => top.location.href,
    page: () => parent.document.URL, session: () => JSON.stringify(sessionStorage),
    local: () => JSON.stringify(localStorage), name: () => window.name };
  setTimeout(() => (document.getElementById('found').textContent = 'done ' +
    Object.entries(places).map(([name, read]) => {
      try { return name + '=' + read(); } catch { return name + ' refused'; }
    }).join(' ')), 300);
</script>`;

class Published extends Service {
  readonly page = randomUUID();
  /** Publishes the page and returns its links. */
  async publish() {
    const link = (edit: boolean) => {
      const secret = randomBytes(32);
      return {
        url: `${this.base}/${this.page}#${secret.toString('base64url')}`,
        given: {
          id: randomUUID(),
          hash: createHash('sha256').update(secret).digest('base64url'),
          edit,
          kind: 'browser',
        },
      };
    };
    const [edit, view] = [link(true), link(false)];
    const block = (pos: string, type: string, more: object) => ({
      type,
      parent: 'root',
      pos,
      props: {},
      ...more,
    });
    const whole = JSON.stringify({
      title: 'Plan',
      blocks: {
        [INTRO]: block('B', 'paragraph', { text: { s: 'Start.', marks: [] } }),
        [SECOND]: block('C', 'paragraph', { text: { s: 'More.', marks: [] } }),
        [HTML]: block('D', 'mockup', { props: { markup: SPY } }),
        // Without code of its own it is drawn by the other, slimmer renderer.
        [PLAIN]: block('E', 'mockup', { props: { markup: '<p id="plain">Plain.</p>' } }),
      },
      addresses: [edit.given, view.given],
    });
    // The service takes a page only from the request that it was told of before.
    const receipt = createHash('sha256').update(whole).digest('hex');
    await this.owner('POST', `pages/${this.page}/stage`, JSON.stringify({ receipt }));
    const form = new FormData();
    form.append('page', whole);
    await this.owner('POST', `pages/${this.page}`, form);
    return { edit, view };
  }
  /** The text of each block in the page's order, as whoever shares takes it home. */
  async texts(): Promise<string[]> {
    const { blocks } = (await this.owner('GET', `pages/${this.page}`)) as {
      blocks: Record<string, { deleted?: number; pos: string; text?: { s: string } }>;
    };
    return Object.values(blocks)
      .filter(({ deleted }) => deleted === undefined)
      .sort((a, b) => (a.pos < b.pos ? -1 : 1))
      .map(({ text }) => text?.s ?? '');
  }
}

/** The names of what this browser keeps for itself. */
const kept = (page: Page) =>
  page.evaluate(
    () =>
      new Promise<string>((resolve, reject) => {
        const open = indexedDB.open('tmt-colab');
        open.onerror = () => reject(open.error);
        open.onsuccess = () => {
          const keys = open.result.transaction('keys').objectStore('keys').getAllKeys();
          keys.onerror = () => reject(keys.error);
          keys.onsuccess = () => {
            open.result.close();
            resolve(keys.result.join('\n'));
          };
        };
      }),
  );

let service: Published;
test.beforeEach(async () => {
  service = new Published();
  await service.start();
});
test.afterEach(() => service.stop());

test('two people edit one page, one reads, and a kill loses nothing', async ({ browser }) => {
  const { edit, view } = await service.publish();
  const [sam, kim, reader] = await Promise.all([
    visitor(browser, edit.url),
    visitor(browser, edit.url),
    visitor(browser, view.url),
  ]);
  await expect(block(reader, INTRO)).toContainText('Start.', { timeout: 5_000 });
  await expect(reader.getByRole('banner')).toContainText('View only');
  await typeAtEnd(sam, INTRO, ' From Sam.');
  for (const page of [kim, reader])
    await expect(block(page, INTRO)).toContainText('Start. From Sam.', { timeout: 2_000 });
  await typeAtEnd(kim, SECOND, ' From Kim.');
  await expect(block(sam, SECOND)).toContainText('More. From Kim.', { timeout: 2_000 });

  await service.kill();
  await expect(sam.getByText('Reconnecting…')).toBeVisible();
  // Typed while nobody answers.
  await typeAtEnd(sam, INTRO, ' Offline.');
  await service.start();
  for (const page of [sam, kim, reader]) {
    await expect(page.getByText('Reconnecting…')).toHaveCount(0, { timeout: 20_000 });
    await expect(block(page, INTRO)).toContainText('Start. From Sam. Offline.', {
      timeout: 10_000,
    });
    await expect(block(page, SECOND)).toContainText('More. From Kim.');
  }
});

test('a visitor adds a picture and a file, which others see and download after a kill', async ({
  browser,
}) => {
  const { edit, view } = await service.publish();
  const [sam, reader] = await Promise.all([visitor(browser, edit.url), visitor(browser, view.url)]);
  await expect(block(sam, SECOND)).toContainText('More.');
  await addFiles(sam, 'point.png', { name: 'notes.txt', said: 'From Sam.' });
  for (const page of [sam, reader]) {
    await expect.poll(() => draws(page, 'point.png'), { timeout: 10_000 }).toBe(true);
    await expect(page.getByText('notes.txt')).toBeVisible();
  }
  // Who only reads has no way to add one.
  await expect(reader.locator('input[type="file"]')).toHaveCount(0);

  await service.kill();
  await expect(reader.getByText('Reconnecting…')).toBeVisible();
  expect(await draws(reader, 'point.png')).toBe(true);
  await service.start();
  await reader.reload();
  await expect.poll(() => draws(reader, 'point.png'), { timeout: 10_000 }).toBe(true);
  await reader.getByRole('button', { name: /notes\.txt/ }).click();
  const bar = reader.getByRole('dialog', { name: 'Download attachment' });
  const saved = reader.waitForEvent('download');
  await bar.getByRole('button', { name: 'Download' }).click();
  expect(readFileSync(await (await saved).path(), 'utf8')).toBe('From Sam.');
});

test('a visitor takes a picture back and makes it again', async ({ browser }) => {
  const { edit } = await service.publish();
  const [sam, kim] = await Promise.all([visitor(browser, edit.url), visitor(browser, edit.url)]);
  await expect(block(sam, INTRO)).toContainText('Start.');
  await addFiles(sam, 'point.png');
  for (const page of [sam, kim])
    await expect.poll(() => draws(page, 'point.png'), { timeout: 10_000 }).toBe(true);
  await block(sam, INTRO).getByText('Start.').click();
  await sam.keyboard.press('ControlOrMeta+z');
  for (const page of [sam, kim])
    await expect(page.getByRole('img', { name: 'point.png' })).toHaveCount(0);
  await sam.keyboard.press('ControlOrMeta+Shift+z');
  for (const page of [sam, kim])
    await expect.poll(() => draws(page, 'point.png'), { timeout: 10_000 }).toBe(true);
  await expect(sam.getByText('did not accept')).toHaveCount(0);
});

// Large pastes on both pages (#9118): one frame takes 64 KiB, and more goes in parts.
// Each paragraph brings its ID and place too, so many of them are more than their letters.
const count = 70;
for (const kb of [50, 55, 60, 70, 120, 400, 600])
  test(`a paste of ${kb} KB is whole for everybody, also through a cut in it`, async ({
    browser,
  }) => {
    test.setTimeout(120_000);
    const { edit } = await service.publish();
    const [sam, kim] = await Promise.all([visitor(browser, edit.url), visitor(browser, edit.url)]);
    let cut = false;
    let cuts = 0;
    await sam.context().routeWebSocket(/\/api\/guest\//, (tab) => {
      const server = tab.connectToServer();
      let ended = false;
      tab.onMessage((message) => {
        const frame = JSON.parse(String(message)) as { type: string; index?: number };
        const large = String(message).length > 32 * 1024;
        if (cut && frame.type === 'page-change' && (frame.index ?? Number(large)) > 0) {
          // The service has the first part, if there are any, and gets no other. The new line
          // before the paste goes through.
          cut = false;
          cuts++;
          ended = true;
          void server.close();
          void tab.close();
        }
        if (!ended) server.send(message);
      });
      server.onMessage((message) => tab.send(message));
    });
    await sam.reload();
    for (const page of [sam, kim]) await expect(block(page, SECOND)).toContainText('More.');
    const wanted = paragraphs(kb, count);
    const everybody = async (parts: number, words: string) => {
      for (const [who, texts] of [
        ['Sam', () => shown(sam)],
        ['Kim', () => shown(kim)],
        ['whoever shares', () => service.texts()],
      ] as const) {
        await expect
          .poll(async () => whole(await texts(), wanted), { message: who, timeout: 40_000 })
          .toBe(parts);
        await expect
          .poll(async () => (await texts()).filter((text) => text.includes('Part ')).length, {
            message: `${who}, nothing else of it`,
          })
          .toBe(parts);
        await expect.poll(texts, { message: who, timeout: 10_000 }).toContain(words);
      }
    };

    cut = true;
    await pasteAfter(sam, INTRO, wanted);
    await expect.poll(() => cuts).toBe(1);
    await typeAtEnd(kim, SECOND, ' Kim.');
    await everybody(count, 'More. Kim.');
    await expect(sam.getByRole('button', { name: /retry/i })).toHaveCount(0);
    // One Undo takes the paste back, and nothing of Kim's.
    await sam.keyboard.press(process.platform === 'darwin' ? 'Meta+z' : 'Control+z');
    await everybody(0, 'More. Kim.');

    await pasteAfter(sam, INTRO, wanted);
    await everybody(count, 'More. Kim.');
    await service.kill();
    await service.start();
    await sam.reload();
    await everybody(count, 'More. Kim.');
    await service.owner('DELETE', `pages/${service.page}/addresses`);
    expect(whole(await service.texts(), wanted)).toBe(count);
  });

// The first text never reaches the service. Hold the next connection until the
// caret and the other writer have both moved, independent of reconnect speed.
for (const enter of [true, false])
  for (const leave of ['before', 'after'])
    for (const concurrent of [false, true])
      for (const storage of [true, false])
        test(`lost typing ${enter ? 'with' : 'without'} Enter, leave ${leave} drop, ${concurrent ? 'two writers' : 'alone'}, ${storage ? 'draft' : 'full disk'}`, async ({
          browser,
        }) => {
          const { edit } = await service.publish();
          const sam = await browser.newPage();
          if (!storage)
            await sam.addInitScript(() => {
              const put = IDBObjectStore.prototype.put;
              IDBObjectStore.prototype.put = function (
                this: IDBObjectStore,
                value: unknown,
                key?: IDBValidKey,
              ) {
                if (String(key).includes('guest:')) {
                  document.documentElement.dataset.draftFailed = 'yes';
                  throw new DOMException('Full', 'QuotaExceededError');
                }
                return put.call(this, value, key);
              };
            });
          const kim = concurrent ? await visitor(browser, edit.url) : undefined;
          let drop: (() => Promise<void>) | undefined;
          let resume!: () => void;
          const next = new Promise<void>((resolve) => {
            resume = resolve;
          });
          await sam.routeWebSocket(/\/api\/guest\//, (tab) => {
            const reconnect = !!drop;
            const server = tab.connectToServer();
            let held = false;
            tab.onMessage(async (message) => {
              if (reconnect) await next;
              if (
                !drop &&
                (JSON.parse(String(message)) as { type: string }).type === 'page-change'
              ) {
                held = true;
                drop = async () => {
                  await Promise.all([server.close(), tab.close()]);
                };
              }
              if (!held) server.send(message);
            });
            server.onMessage((message) => tab.send(message));
          });
          await sam.goto(edit.url);
          const warns = () =>
            sam.evaluate(
              () => !window.dispatchEvent(new Event('beforeunload', { cancelable: true })),
            );
          await typeAtEnd(sam, INTRO, 'A');
          await expect.poll(() => !!drop).toBe(true);
          await sam.keyboard.insertText('more');
          if (enter) {
            await sam.keyboard.press('Enter');
            await sam.waitForFunction(() => {
              const active = document.activeElement as HTMLElement | null;
              return active?.isContentEditable && active.innerText.trim() === '';
            });
          }
          await sam.keyboard.insertText('Behind');
          await expect(sam.locator('[data-block-id] [contenteditable="true"]')).toContainText(
            'Behind',
          );
          const move = async () => {
            await block(sam, SECOND).getByText('More.').click();
            await expect(block(sam, SECOND).locator('[contenteditable="true"]')).toBeFocused();
          };
          try {
            if (leave === 'before') await move();
            expect(await service.texts()).toEqual(['Start.', 'More.', '', '']);
            await drop!();
            await expect(sam.getByText('Reconnecting…')).toBeVisible();
            if (leave === 'after') await move();
            if (storage) await expect.poll(() => kept(sam)).toContain('guest:' + service.page);
            else await expect(sam.locator('html')).toHaveAttribute('data-draft-failed', 'yes');
            await expect.poll(warns).toBe(!storage);
            await expect(block(sam, INTRO)).toContainText('Start.Amore');
            if (enter) await expect(sam.getByText('Behind', { exact: true })).toBeVisible();
            if (kim) {
              await block(kim, INTRO).getByText('Start.').click();
              await kim.keyboard.press('Home');
              await kim.keyboard.insertText('Kim ');
              await expect.poll(() => service.texts()).toEqual(['Kim Start.', 'More.', '', '']);
            }
          } finally {
            resume();
          }
          const first = (kim ? 'Kim ' : '') + 'Start.Amore';
          const wanted = [...(enter ? [first, 'Behind'] : [first + 'Behind']), 'More.', '', ''];
          await expect.poll(() => service.texts(), { timeout: 15_000 }).toEqual(wanted);
          await expect.poll(warns).toBe(false);
          await expect(sam.getByRole('button', { name: /retry/i })).toHaveCount(0);
          await sam.reload();
          await expect(block(sam, INTRO)).toContainText(wanted[0]!);
          if (enter) await expect(sam.getByText('Behind', { exact: true })).toBeVisible();
          expect(await service.texts()).toEqual(wanted);
        });

test('what was typed without a line survives a closed tab', async ({ browser }) => {
  const { edit } = await service.publish();
  const sam = await visitor(browser, edit.url);
  await expect(block(sam, INTRO)).toContainText('Start.');
  await service.kill();
  await expect(sam.getByText('Reconnecting…')).toBeVisible();
  await typeAtEnd(sam, INTRO, '');
  // All at once: the draft is sealed, so its record only tells that something was kept.
  await sam.keyboard.insertText(' Kept.');
  await expect(block(sam, INTRO)).toContainText('Start. Kept.');
  await expect.poll(() => kept(sam)).toContain(`guest:${service.page}`);
  const context = sam.context();
  await sam.close();
  await service.start();
  const again = await context.newPage();
  await again.goto(edit.url);
  await expect(again.locator('body')).toContainText('Start. Kept.', { timeout: 10_000 });
});

test('a comment has the name that was given, and only its writer can change it', async ({
  browser,
}) => {
  const { edit } = await service.publish();
  const [sam, kim] = await Promise.all([visitor(browser, edit.url), visitor(browser, edit.url)]);
  await block(sam, INTRO).hover();
  await sam.locator('[data-grip]').first().click();
  await sam
    .getByRole('menu', { name: 'Block actions' })
    .getByRole('menuitem', { name: /^Comment/ })
    .click();
  await sam.getByRole('combobox', { name: 'Message' }).fill('Say when.');
  await sam.getByLabel('Your name, shown with your comments').fill('Sam');
  await sam.getByRole('button', { name: 'Send comment' }).click();
  await expect(sam.getByTestId('comment-entry')).toContainText('You');
  await kim.getByRole('button', { name: 'Comments (1)' }).click();
  await kim.getByText('Say when.').first().click();
  await expect(kim.getByTestId('comment-entry')).toContainText('Sam');
  await expect(kim.getByTestId('comment-entry')).not.toContainText('You');
});

test('a visitor without a name takes back what they deleted, and nobody else can', async ({
  browser,
}) => {
  const { edit } = await service.publish();
  const [sam, kim] = await Promise.all([visitor(browser, edit.url), visitor(browser, edit.url)]);
  const remove = async () => {
    await block(sam, SECOND).hover();
    await sam.locator('[data-grip]').first().click();
    await sam
      .getByRole('menu', { name: 'Block actions' })
      .getByRole('menuitem', { name: /^Delete/ })
      .click();
    for (const page of [sam, kim]) await expect(block(page, SECOND)).toHaveCount(0);
  };
  const back = async () => {
    for (const page of [sam, kim]) await expect(block(page, SECOND)).toContainText('More.');
  };
  await back();
  await remove();
  await sam.getByRole('button', { name: /^Undo/ }).click();
  await back();
  await remove();
  // Kim's Undo takes back only what Kim did.
  await typeAtEnd(kim, INTRO, ' From Kim.');
  await expect(block(sam, INTRO)).toContainText('Start. From Kim.');
  for (let n = 0; n < 4; n++) await kim.keyboard.press('ControlOrMeta+z');
  await expect(block(sam, INTRO)).not.toContainText('From Kim.');
  await typeAtEnd(kim, INTRO, ' Later.');
  await expect(block(sam, INTRO)).toContainText('Later.');
  await expect(block(sam, SECOND)).toHaveCount(0);
  await sam.keyboard.press('ControlOrMeta+z');
  await back();
  await expect(sam.getByText('Only the page’s owner can change that')).toHaveCount(0);
});

test('an ended link closes the page at once, and the other one goes on', async ({ browser }) => {
  const { edit, view } = await service.publish();
  const [sam, reader] = await Promise.all([visitor(browser, edit.url), visitor(browser, view.url)]);
  await expect(block(reader, INTRO)).toContainText('Start.');
  await service.owner('DELETE', `pages/${service.page}/addresses/${view.given.id}`);
  await expect(reader.getByRole('heading', { name: 'This link has ended' })).toBeVisible();
  await expect(reader.getByText('Start.')).toHaveCount(0);
  await reader.reload();
  await expect(reader.getByRole('heading', { name: 'This link has ended' })).toBeVisible();
  await typeAtEnd(sam, INTRO, ' On.');
  await sam.reload();
  await expect(block(sam, INTRO)).toContainText('Start. On.');
});

test('a page that is taken back is still read, and says what it did not store', async ({
  browser,
}, info) => {
  const { edit } = await service.publish();
  const [sam, kim] = [await visitor(browser, edit.url), await visitor(browser, edit.url)];
  await typeAtEnd(sam, INTRO, ' Stored.');
  await expect(block(kim, INTRO)).toContainText('Start. Stored.');
  await service.owner('POST', `pages/${service.page}/freeze`);
  await typeAtEnd(sam, INTRO, ' Late.');
  const said = sam.getByRole('alert').filter({ hasText: 'this page is being taken back' });
  await expect(said).toBeVisible();
  // It stays in view to be copied, and reaches nobody.
  await expect(block(sam, INTRO)).toContainText('Start. Stored. Late.');
  expect((await service.texts())[0]).toBe('Start. Stored.');
  await expect(block(kim, INTRO)).not.toContainText('Late.');
  for (const [name, width, height] of [
    ['wide', 1440, 900],
    ['phone', 390, 844],
  ] as const) {
    await sam.setViewportSize({ width, height });
    await expect(said).toBeInViewport({ ratio: 1 });
    await sam.screenshot({ path: info.outputPath(`frozen-${name}.png`) });
  }
});

test('a page behind a sign-in works whole, and keeps its text when the sign-in ends', async ({
  browser,
}) => {
  const signIn = new SignIn();
  await signIn.open(service);
  try {
    const { edit } = await service.publish();
    const context = await browser.newContext();
    const page = await context.newPage();
    await page.goto(`${signIn.base}/signed-in`);
    await page.goto(edit.url.replace(service.base, signIn.base));
    await typeAtEnd(page, INTRO, ' Mine.');
    await addFiles(page, 'point.png');
    await expect.poll(() => draws(page, 'point.png'), { timeout: 10_000 }).toBe(true);
    // A frame has an origin of its own. The page opens it, and it asks for nothing itself.
    const frame = (id: string) => block(page, id).frameLocator('iframe');
    await expect(frame(HTML).locator('#found')).toContainText('done own=');
    await expect(frame(PLAIN).locator('#plain')).toHaveText('Plain.');
    expect(signIn.refused).toEqual([]);

    signIn.end();
    const notice = page.getByRole('alert').filter({ hasText: 'Your sign-in has ended' });
    await expect(notice).toBeVisible();
    await expect(page.getByText('This link has ended')).toHaveCount(0);
    await expect(block(page, INTRO)).toContainText('Start. Mine.');
    await expect(frame(PLAIN).locator('#plain')).toHaveText('Plain.');
    await typeAtEnd(page, INTRO, ' Unsent.');
    const [beside] = await Promise.all([
      context.waitForEvent('page'),
      notice.getByRole('link', { name: 'Sign in again' }).click(),
    ]);
    await expect(beside.locator('body')).toContainText('You are signed in');
    await beside.close();
    await page.bringToFront();
    await page.evaluate(() => dispatchEvent(new Event('focus')));
    await expect(notice).toHaveCount(0);
    const kim = await visitor(browser, edit.url);
    await expect(block(kim, INTRO)).toContainText('Start. Mine. Unsent.', { timeout: 10_000 });
  } finally {
    signIn.close();
  }
});

test('the secret is in no request, and code on the page cannot read it', async ({ browser }) => {
  const { edit } = await service.publish();
  const secret = new URL(edit.url).hash.slice(1);
  const context = await browser.newContext();
  // All that a frame is sent, by the window or through a channel.
  await context.addInitScript(() => {
    const sent: string[] = [];
    Object.assign(window, { sent });
    addEventListener('message', (event) => sent.push(JSON.stringify(event.data)), true);
    const post = MessagePort.prototype.postMessage;
    MessagePort.prototype.postMessage = function (this: MessagePort, ...given: unknown[]) {
      sent.push(JSON.stringify(given[0]));
      return Reflect.apply(post, this, given);
    } as typeof post;
  });
  const page = await context.newPage();
  const asked: string[] = [];
  page.on('request', (request) =>
    asked.push(request.url(), String(request.headers()['referer'] ?? '')),
  );
  await page.goto(edit.url);
  const found = block(page, HTML).frameLocator('iframe').locator('#found');
  await expect(found).toContainText('done own=');
  expect(await found.textContent()).toContain('parent refused');
  expect(await found.textContent()).not.toContain(secret);
  expect(page.url()).toBe(edit.url);
  await expect(block(page, PLAIN).frameLocator('iframe').locator('#plain')).toHaveText('Plain.');
  const frames = page.frames().filter((frame) => frame !== page.mainFrame());
  const renderers = frames.map((frame) => new URL(frame.url()).pathname.split('/').at(-1));
  expect(renderers.sort()).toEqual(['mockup-renderer.html', 'renderer.html']);
  for (const frame of page.frames()) {
    const knows = await frame.evaluate(() => ({
      sent: (window as unknown as { sent: string[] }).sent,
      own: [location.href, document.baseURI, document.referrer, name, origin].join(' '),
      parent: (() => {
        try {
          return parent === window ? 'itself' : parent.location.href;
        } catch {
          return 'refused';
        }
      })(),
    }));
    expect(knows.sent.length).toBeGreaterThan(0);
    for (const part of [secret, service.page]) expect(knows.sent.join(' ')).not.toContain(part);
    if (frame === page.mainFrame()) continue;
    expect(knows.parent).toBe('refused');
    for (const part of [secret, service.page]) expect(knows.own).not.toContain(part);
  }
  // Playwright gives a request's URL with its fragment; a server never gets that part.
  const sent = asked.map((url) => url.split('#')[0]);
  expect(sent.length).toBeGreaterThan(2);
  expect(sent.join(' ')).not.toContain(secret);
});

for (const ms of [50, 100, 150, 400])
  test(`each Enter splits where it was pressed, ${ms} ms each way`, async ({ browser }) => {
    const { edit } = await service.publish();
    const page = await (await browser.newContext()).newPage();
    await slowLine(page, /.*/, ms);
    await page.goto(edit.url);
    await page.locator(`[data-block-id="${INTRO}"]`).click();
    await page.keyboard.press(process.platform === 'darwin' ? 'Meta+ArrowRight' : 'End');
    await typeLines(page);
    const [first, ...rest] = typedLines;
    await expect
      .poll(() => service.texts(), { timeout: 15_000 })
      // The two mockups at the end have no text.
      .toEqual([`Start.${first}`, ...rest, 'More.', '', '']);
    await expect(page.locator('[data-block-id] [contenteditable="true"]')).toHaveText('zeta');
  });

for(const saved of [true,false]) test('QA429 guest closes after '+(saved?'save':'outage'),async({browser})=>{
  const {edit}=await service.publish();
  const context=await browser.newContext();
  const p=await context.newPage();
  await p.addInitScript((saved)=>{
    const request=navigator.locks.request.bind(navigator.locks) as any;
    const state={kept:0,waits:0};
    Object.assign(window,{state});
    window.addEventListener('colab:block-draft-durable',()=>state.kept++);
    Object.assign(navigator.locks,{request:async(name:string,...args:any[])=>{
      if(saved&&state.kept&&name.startsWith('block-drafts:')){state.waits++;await new Promise(()=>{});}
      return request(name,...args);
    }});
  },saved);
  await p.goto(edit.url);
  await expect(block(p,INTRO)).toContainText('Start.');
  if(!saved){
    await service.kill();
    await expect(p.getByText('Reconnecting…')).toBeVisible();
  }
  await typeAtEnd(p,INTRO,'');
  await p.keyboard.insertText('Z');
  await p.waitForFunction(()=>(window as any).state.kept>0);
  if(saved){
    await expect.poll(async()=>(await service.texts())[0]).toBe('Start.Z');
    await p.waitForFunction(()=>(window as any).state.waits>0);
    await expect.poll(()=>p.evaluate(()=>Object.keys(localStorage).filter(k=>k.includes('block-landed')).length)).toBe(1);
  }
  await p.close();
  if(!saved) await service.start();
  const other=await visitor(browser,edit.url);
  await typeAtEnd(other,INTRO,'');
  await other.keyboard.press('Control+Home');
  await other.keyboard.insertText('Q');
  const expected=saved?'QStart.Z':'QStart.';
  await expect.poll(async()=>(await service.texts())[0]).toBe(expected);
  const again=await context.newPage();
  await again.addInitScript(()=>window.addEventListener('colab:block-drafts-offered',()=>document.documentElement.dataset.checked='yes'));
  await again.goto(edit.url);
  await expect(block(again,INTRO)).toContainText(expected);
  await expect(again.locator('html')).toHaveAttribute('data-checked','yes');
  const offer=again.getByRole('status').filter({hasText:'Your unsaved text was restored'});
  await expect(offer).toHaveCount(saved?0:1);
  await again.screenshot({path:process.env.RUNNER_TEMP+'/qa429-guest-'+saved+'.png'});
  if(!saved){
    await expect(offer).toContainText('Start.Z');
    await offer.getByRole('button',{name:'Keep and continue'}).click();
  }
  await expect.poll(async()=>(await service.texts())[0]).toBe('QStart.Z');
  await again.reload();
  await expect(block(again,INTRO)).toContainText('QStart.Z');
  await expect(offer).toHaveCount(0);
  await context.close();
  await other.context().close();
});
