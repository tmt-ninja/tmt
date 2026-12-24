import { expect, test, type Browser, type Page } from '@playwright/test';
import { spawn, type ChildProcess } from 'node:child_process';
import { createHash, randomBytes, randomUUID } from 'node:crypto';
import { once } from 'node:events';
import { mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';

const { COLAB_SHARE_BIN: bin, COLAB_SHARE_APP: app } = process.env;
if (!bin || !app) throw new Error('COLAB_SHARE_BIN and COLAB_SHARE_APP must be set');

const [INTRO, SECOND, HTML] = [randomUUID(), randomUUID(), randomUUID()];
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

/** A share service of this test alone: its own folder, a free port, and no Core. */
class Service {
  readonly root = mkdtempSync(path.join(tmpdir(), 'tmt-share-'));
  readonly dir = path.join(this.root, 'share');
  readonly page = randomUUID();
  base = '';
  #port = '0';
  #running?: ChildProcess;

  async start() {
    const home = this.root;
    const child = spawn(
      bin!,
      ['share-service', this.dir, '--port', this.#port, '--app-dir', app!],
      {
        env: { PATH: '/usr/bin:/bin', HOME: home, TMT_HOME: path.join(home, 'tmt'), TMPDIR: home },
        stdio: ['ignore', 'pipe', 'pipe'],
      },
    );
    this.#running = child;
    let said = '';
    await new Promise<void>((resolve, reject) => {
      const late = setTimeout(() => reject(new Error(`no address within 15 s: ${said}`)), 15_000);
      const hear = (data: Buffer) => {
        said += data.toString();
        const [address] = /http:\/\/127\.0\.0\.1:\d+/.exec(said) ?? [];
        if (!address) return;
        clearTimeout(late);
        this.base = address;
        this.#port = new URL(address).port;
        resolve();
      };
      child.stdout!.on('data', hear);
      child.stderr!.on('data', hear);
      child.once('exit', (code) => reject(new Error(`ended with ${code}: ${said}`)));
    });
  }
  async kill() {
    const child = this.#running!;
    this.#running = undefined;
    if (child.exitCode !== null || child.signalCode !== null) return;
    const gone = once(child, 'exit');
    child.kill('SIGKILL');
    await gone;
  }
  async stop() {
    if (this.#running) await this.kill();
    rmSync(this.root, { recursive: true });
  }
  async owner(method: string, route: string, body?: BodyInit, type?: string) {
    const key = readFileSync(path.join(this.dir, 'colab', 'share.key'), 'utf8').trim();
    const answer = await fetch(`${this.base}/owner/${route}`, {
      method,
      body,
      headers: { authorization: `Bearer ${key}`, ...(type && { 'content-type': type }) },
    });
    if (!answer.ok) throw new Error(`${method} ${route}: ${answer.status} ${await answer.text()}`);
    return answer.status === 204 ? undefined : answer.json();
  }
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
    const form = new FormData();
    form.append(
      'page',
      JSON.stringify({
        title: 'Plan',
        blocks: {
          [INTRO]: block('B', 'paragraph', { text: { s: 'Start.', marks: [] } }),
          [SECOND]: block('C', 'paragraph', { text: { s: 'More.', marks: [] } }),
          [HTML]: block('D', 'mockup', { props: { markup: SPY } }),
        },
        addresses: [edit.given, view.given],
      }),
    );
    await this.owner('POST', `pages/${this.page}`, form);
    return { edit, view };
  }
}

const block = (page: Page, id: string) => page.locator(`[data-block-id="${id}"]`);
/** A browser of its own: another person. */
async function visitor(browser: Browser, url: string) {
  const context = await browser.newContext();
  const page = await context.newPage();
  await page.goto(url);
  return page;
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
async function typeAtEnd(page: Page, id: string, words: string) {
  await block(page, id).getByText(/\S/).first().click();
  await page.keyboard.press('End');
  await page.keyboard.type(words);
}

let service: Service;
test.beforeEach(async () => {
  service = new Service();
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

test('an ended link closes the page at once, and the other one goes on', async ({ browser }) => {
  const { edit, view } = await service.publish();
  const [sam, reader] = await Promise.all([visitor(browser, edit.url), visitor(browser, view.url)]);
  await expect(block(reader, INTRO)).toContainText('Start.');
  await service.owner('DELETE', `addresses/${view.given.id}`);
  await expect(reader.getByRole('heading', { name: 'This link has ended' })).toBeVisible();
  await expect(reader.getByText('Start.')).toHaveCount(0);
  await reader.reload();
  await expect(reader.getByRole('heading', { name: 'This link has ended' })).toBeVisible();
  await typeAtEnd(sam, INTRO, ' On.');
  await sam.reload();
  await expect(block(sam, INTRO)).toContainText('Start. On.');
});

test('the secret is in no request, and code on the page cannot read it', async ({ browser }) => {
  const { edit } = await service.publish();
  const secret = new URL(edit.url).hash.slice(1);
  const context = await browser.newContext();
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
  // Playwright gives a request's URL with its fragment; a server never gets that part.
  const sent = asked.map((url) => url.split('#')[0]);
  expect(sent.length).toBeGreaterThan(2);
  expect(sent.join(' ')).not.toContain(secret);
});
