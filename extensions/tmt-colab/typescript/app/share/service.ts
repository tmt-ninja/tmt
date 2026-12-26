import { type Browser, type Page } from '@playwright/test';
import { spawn, type ChildProcess } from 'node:child_process';
import { once } from 'node:events';
import { mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { createServer, request, type IncomingMessage, type Server } from 'node:http';
import { randomUUID } from 'node:crypto';
import type { AddressInfo } from 'node:net';
import { tmpdir } from 'node:os';
import path from 'node:path';
import type { Duplex } from 'node:stream';

const { COLAB_SHARE_BIN: bin, COLAB_SHARE_APP: app } = process.env;
if (!bin || !app) throw new Error('COLAB_SHARE_BIN and COLAB_SHARE_APP must be set');
/** Colab built with its share service, and the built app that it serves. */
export const shareBuild = { bin, app };

/** A share service of one test alone: its own folder, a free port, and no Core. */
export class Service {
  readonly root = mkdtempSync(path.join(tmpdir(), 'tmt-share-'));
  readonly dir = path.join(this.root, 'share');
  readonly keyFile = path.join(this.dir, 'colab', 'share.key');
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
    const key = readFileSync(this.keyFile, 'utf8').trim();
    const answer = await fetch(`${this.base}/owner/${route}`, {
      method,
      body,
      headers: { authorization: `Bearer ${key}`, ...(type && { 'content-type': type }) },
    });
    if (!answer.ok) throw new Error(`${method} ${route}: ${answer.status} ${await answer.text()}`);
    return answer.status === 204 ? undefined : answer.json();
  }
}
/** The way from Colab to a service, which can take as long as the test wants: a large page on a busy
 * computer. While it is held, a page neither goes out nor comes home; all else passes. */
export class Way {
  base = '';
  #server?: Server;
  #free = Promise.resolve();
  #release = () => {};

  async open(service: Service) {
    this.#server = createServer((ask, answer) => {
      const pass = () => {
        const { hostname, port } = new URL(service.base);
        const on = request(
          {
            hostname,
            port,
            path: ask.url,
            method: ask.method,
            headers: { ...ask.headers, host: `${hostname}:${port}` },
          },
          (said) => {
            answer.writeHead(said.statusCode!, said.headers);
            said.pipe(answer);
          },
        );
        on.on('error', () => answer.destroy());
        ask.pipe(on);
      };
      const whole = /^\/owner\/pages\/[^/]+$/.test(ask.url!) && ask.method !== 'DELETE';
      void (whole ? this.#free : Promise.resolve()).then(pass);
    });
    this.#server.listen(0, '127.0.0.1');
    await once(this.#server, 'listening');
    this.base = `http://127.0.0.1:${(this.#server.address() as AddressInfo).port}`;
  }
  hold() {
    this.#free = new Promise((resolve) => (this.#release = resolve));
  }
  release() {
    this.#release();
  }
  close() {
    this.release();
    this.#server?.closeAllConnections();
    this.#server?.close();
  }
}
/** What a closed trial has before its service: a sign-in, kept in a cookie that no script reads. A
 * request of the page without one is refused, and any other one sent on to another site. */
export class SignIn {
  base = '';
  #server?: Server;
  #session = '';
  readonly #open = new Set<Duplex>();
  /** What was asked for without a sign-in. */
  readonly refused: string[] = [];

  async open(service: Service) {
    const onward = (ask: IncomingMessage) => {
      const { hostname, port, origin, host } = new URL(service.base);
      const headers = { ...ask.headers, host, ...(ask.headers.origin && { origin }) };
      return request({ hostname, port, path: ask.url, method: ask.method, headers });
    };
    const enters = (ask: IncomingMessage) => {
      const signed = this.#session && ask.headers.cookie?.includes(`session=${this.#session}`);
      if (!signed) this.refused.push(ask.url!);
      return !!signed;
    };
    this.#server = createServer((ask, answer) => {
      if (ask.url === '/signed-in') {
        this.#session ||= randomUUID();
        answer.setHeader('set-cookie', `session=${this.#session}; Path=/; HttpOnly; SameSite=Lax`);
        return answer.end('You are signed in.');
      }
      if (!enters(ask)) {
        const asked = ask.headers['x-requested-with'] === 'XMLHttpRequest';
        return answer.writeHead(asked ? 401 : 302, { location: 'http://sign-in.invalid/' }).end();
      }
      const on = onward(ask);
      on.on('response', (said) => said.pipe(answer.writeHead(said.statusCode!, said.headers)));
      on.on('error', () => answer.destroy());
      ask.pipe(on);
    });
    this.#server.on('upgrade', (ask, socket: Duplex) => {
      if (!enters(ask))
        return socket.end('HTTP/1.1 302 Found\r\nLocation: http://sign-in.invalid/\r\n\r\n');
      const on = onward(ask).end();
      on.on('error', () => socket.destroy());
      on.on('response', () => socket.destroy());
      on.on('upgrade', (said, there) => {
        const lines = said.rawHeaders.flatMap((name, at, all) =>
          at % 2 ? [] : [`${name}: ${all[at + 1]}`],
        );
        socket.write(['HTTP/1.1 101 Switching Protocols', ...lines, '', ''].join('\r\n'));
        for (const end of [socket, there]) {
          this.#open.add(end);
          end.on('error', () => {});
          end.on('close', () => [socket, there].forEach((one) => one.destroy()));
        }
        there.pipe(socket).pipe(there);
      });
    });
    this.#server.listen(0, '127.0.0.1');
    await once(this.#server, 'listening');
    this.base = `http://127.0.0.1:${(this.#server.address() as AddressInfo).port}`;
  }
  /** Ends every sign-in, with the connections that were opened with one. */
  end() {
    this.#session = '';
    this.refused.length = 0;
    for (const one of this.#open) one.destroy();
    this.#open.clear();
  }
  close() {
    this.end();
    this.#server?.closeAllConnections();
    this.#server?.close();
  }
}
export const block = (page: Page, id: string) => page.locator(`[data-block-id="${id}"]`);
/** A browser of its own: another person. */
export async function visitor(browser: Browser, url: string) {
  const context = await browser.newContext();
  const page = await context.newPage();
  await page.goto(url);
  return page;
}
/** A picture of one point. */
const POINT = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==',
  'base64',
);
/** Chooses files, as from the insert menu: a picture and, named, a text. */
export const addFiles = (page: Page, picture: string, notes?: { name: string; said: string }) =>
  page
    .locator('input[type="file"]')
    .setInputFiles([
      { name: picture, mimeType: 'image/png', buffer: POINT },
      ...(notes
        ? [{ name: notes.name, mimeType: 'text/plain', buffer: Buffer.from(notes.said) }]
        : []),
    ]);
/** Whether the picture is drawn, not only named. */
export const draws = (page: Page, picture: string) =>
  page
    .getByRole('img', { name: picture })
    .evaluate((image) => image instanceof HTMLImageElement && image.naturalWidth === 1)
    .catch(() => false);
export async function typeAtEnd(page: Page, id: string, words: string) {
  await block(page, id).getByText(/\S/).first().click();
  // On macOS End scrolls, and leaves the caret where the click put it.
  await page.keyboard.press(process.platform === 'darwin' ? 'Meta+ArrowRight' : 'End');
  await page.keyboard.type(words);
}
/** Paragraphs of so many KB together, each with words of its own. */
export const paragraphs = (kb: number, count: number) =>
  Array.from({ length: count }, (_, n) =>
    `Part ${n} `.padEnd((kb * 1000) / count - 1, `some words of ${n}, `).replace(/ $/, '.'),
  );
/** How many of the paragraphs are there, each whole and only once. */
export const whole = (texts: readonly string[], wanted: readonly string[]) =>
  wanted.filter((text) => texts.filter((one) => one === text).length === 1).length;
/** The text of each block that a page shows. */
export const shown = (page: Page) =>
  page.evaluate(() =>
    [...document.querySelectorAll('[data-block-id]')].map((block) => block.textContent ?? ''),
  );
/** Pastes paragraphs at once, on a new line after a block. */
export async function pasteAfter(page: Page, id: string, wanted: readonly string[]) {
  await typeAtEnd(page, id, '');
  await page.keyboard.press('Enter');
  await page.waitForFunction(() => {
    const active = document.activeElement as HTMLElement | null;
    return active?.isContentEditable && active.innerText.trim() === '';
  });
  await page.evaluate((text) => {
    const data = new DataTransfer();
    data.setData('text/plain', text);
    document.activeElement!.dispatchEvent(
      new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }),
    );
  }, wanted.join('\n\n'));
}
