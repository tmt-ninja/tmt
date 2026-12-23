import { expect, test, chromium, type Browser, type Page } from '@playwright/test';
import { execFile, spawn, type ChildProcessWithoutNullStreams } from 'node:child_process';
import { mkdtemp, readFile, rm, writeFile } from 'node:fs/promises';
import { createServer, type AddressInfo } from 'node:net';
import { join } from 'node:path';
import { createInterface } from 'node:readline';
import { fileURLToPath } from 'node:url';
import { promisify } from 'node:util';

/**
 * A network door behind the `tailscale serve` stand-in (go/test/serveproxy), in Chromium.
 * No Tailscale takes part: the browser maps the test name to the stand-in and trusts only
 * its certificate. Build both binaries first, in go/:
 * `go build -tags nativecompat -o bin/tmt-remote ./cmd/tmt-remote` and
 * `go build -o bin/serve-proxy-fixture ./test/fixtures/serve-proxy-fixture`,
 * or set TMT_REMOTE_BINARY and TMT_SERVE_PROXY_BINARY.
 */
const binary = (name: string, override?: string) =>
  override ?? fileURLToPath(new URL(`../../../../../go/bin/${name}`, import.meta.url));
const REMOTE = binary('tmt-remote', process.env.TMT_REMOTE_BINARY);
const PROXY = binary('serve-proxy-fixture', process.env.TMT_SERVE_PROXY_BINARY);
const NAME = 'desk.tail-example.ts.net';
const ORIGIN = `https://${NAME}`;
const run = promisify(execFile);

type Child = ChildProcessWithoutNullStreams;
let root: string | undefined;
let env: NodeJS.ProcessEnv;
let backend: string;
let door: Child | undefined;
let proxy: Child | undefined;
let browser: Browser | undefined;

/** The first line of a child, or its failure. */
async function ready(child: Child): Promise<Record<string, string>> {
  let errors = '';
  child.stderr.on('data', (chunk: Buffer) => (errors += chunk.toString()));
  const line = await new Promise<string>((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error(`not ready within 20 s: ${errors}`)), 20_000);
    child.once('error', reject);
    child.once('exit', () => reject(new Error(`ended before it was ready: ${errors}`)));
    createInterface({ input: child.stdout }).once('line', (value) => {
      clearTimeout(timer);
      resolve(value);
    });
  });
  return JSON.parse(line) as Record<string, string>;
}

async function ended(child: Child | undefined, signal?: NodeJS.Signals): Promise<void> {
  if (!child || child.exitCode !== null || child.signalCode !== null) return;
  const exit = new Promise((resolve) => child.once('exit', resolve));
  if (signal) child.kill(signal);
  else child.stdin.end();
  await exit;
}

async function startDoor(): Promise<void> {
  door = spawn(
    REMOTE,
    [
      'serve',
      '--json',
      '--listen',
      backend,
      '--public-origin',
      ORIGIN,
      '--tls',
      'proxy',
      '--proxy-peers',
      '127.0.0.1/32',
    ],
    { env },
  );
  const { networkAddress } = await ready(door);
  expect(networkAddress).toMatch(new RegExp(`^${ORIGIN}/r/`));
}

async function owner(...args: string[]): Promise<Record<string, unknown>> {
  const { stdout } = await run(REMOTE, args, { env });
  return JSON.parse(stdout) as Record<string, unknown>;
}

/** What the browser's own cookie opens: the owner's shell read, or a refusal. */
const shell = (page: Page) =>
  page.evaluate(async () => {
    const reply = await fetch(location.pathname.replace(/join$/, 'x/-/shell'));
    return { status: reply.status, text: await reply.text() };
  });

/** A paired browser signs in again: 'signed in', or the reason that the SDK gives. */
const signIn = (page: Page) =>
  page.evaluate(async () => {
    const path = '/sdk/remote-v1.js';
    const sdk = (await import(path)) as {
      reopenSession(previous: undefined, options: { signal: AbortSignal }): Promise<unknown>;
    };
    return sdk.reopenSession(undefined, { signal: AbortSignal.timeout(10_000) }).then(
      () => 'signed in',
      (error: { reason?: string }) => error.reason ?? String(error),
    );
  });

/** The owner invites, the browser enrolls, and the owner confirms the four words. */
async function pairBrowser(page: Page, name: string, phone: boolean): Promise<string> {
  const invite = (await owner('members', 'invite', name, '--role', 'owner', '--confirm')) as {
    inviteId: string;
    url: string;
  };
  expect(invite.url.startsWith(`${ORIGIN}/r/`)).toBe(true);
  await page.goto(invite.url);
  expect(await page.evaluate(() => isSecureContext)).toBe(true);
  // The one-time code leaves the address before anything else loads.
  expect(new URL(page.url()).hash).toBe('');
  const submit = page.getByRole('button', { name: 'Pair', exact: true });
  await expect(submit).toBeEnabled();
  await page.getByLabel('Device name').fill(name);
  if (phone) await submit.tap();
  else await submit.click();

  // No device exists until the owner compares the words on the machine itself.
  await expect(page.locator('#words')).toHaveText(/^\S+ \S+ \S+ \S+$/);
  expect((await shell(page)).status).not.toBe(200);
  const words = (await page.locator('#words').innerText()).split(' ');
  await expect
    .poll(
      () =>
        owner('members', 'confirm', invite.inviteId, ...words).then(
          () => 'confirmed',
          (error: { stderr?: string }) => error.stderr ?? 'failed',
        ),
      { timeout: 15_000 },
    )
    .toBe('confirmed');
  await expect(page.locator('#status')).toHaveText(
    'This browser is paired. You can close this page.',
  );
  return invite.url;
}

test.beforeEach(async () => {
  // Short root: Unix socket paths are limited to about 100 bytes.
  root = await mkdtemp('/tmp/tmt-net-');
  await writeFile(
    join(root, 'core.mjs'),
    await readFile(new URL('./core-fixture.mjs', import.meta.url)),
    { mode: 0o700 },
  );
  env = {
    PATH: process.env.PATH,
    HOME: root,
    TMT_AGENT: '1',
    BROWSER: 'true',
    TMT_EXECUTABLE: join(root, 'core.mjs'),
    TMT_FIXTURE_ROOT: root,
  };
  const free = createServer();
  await new Promise<void>((resolve) => free.listen(0, '127.0.0.1', resolve));
  backend = `127.0.0.1:${(free.address() as AddressInfo).port}`;
  await new Promise((resolve) => free.close(resolve));
  proxy = spawn(PROXY, [NAME, backend], { env });
  const { address, spki } = await ready(proxy);
  browser = await chromium.launch({
    args: [
      `--host-resolver-rules=MAP ${NAME}:443 ${address}, MAP * ~NOTFOUND, EXCLUDE 127.0.0.1`,
      `--ignore-certificate-errors-spki-list=${spki}`,
    ],
  });
  await startDoor();
});

test.afterEach(async () => {
  const held = { browser, door, proxy, root };
  browser = door = proxy = root = undefined;
  const results = await Promise.allSettled([
    held.browser?.close(),
    ended(held.door, 'SIGTERM'),
    ended(held.proxy),
  ]);
  if (held.root) await rm(held.root, { recursive: true, force: true });
  for (const result of results) if (result.status === 'rejected') throw result.reason;
});

for (const { label, viewport, phone } of [
  { label: 'desktop', viewport: { width: 1280, height: 900 }, phone: false },
  { label: 'phone', viewport: { width: 390, height: 844 }, phone: true },
])
  test(`a browser pairs through a tailnet proxy before and after a door restart (${label})`, async () => {
    const context = await browser!.newContext({ viewport, isMobile: phone, hasTouch: phone });
    const page = await context.newPage();
    const url = await pairBrowser(page, label, phone);
    await expect(page.locator('html')).toHaveJSProperty('scrollWidth', viewport.width);

    const cookies = await context.cookies();
    expect(cookies).toHaveLength(1);
    expect(cookies[0]).toMatchObject({
      name: 'tmt_door',
      domain: NAME,
      path: new URL(url).pathname.replace(/join$/, 'x/'),
      secure: true,
      httpOnly: true,
      sameSite: 'Strict',
      expires: -1,
    });
    const first = await shell(page);
    expect(first.status).toBe(200);
    expect(JSON.parse(first.text)).toMatchObject({ origins: [ORIGIN] });

    await page.reload();
    await expect(page.locator('#status')).toContainText('already paired and signed in');
    expect((await shell(page)).status).toBe(200);
    await expect(page.locator('html')).toHaveJSProperty('scrollWidth', viewport.width);

    // The proxy keeps running while the door is away.
    expect(await signIn(page)).toBe('signed in');
    await ended(door, 'SIGTERM');
    // An entry that is away or starting never looks like a removed device.
    expect(await signIn(page)).toBe('unconfirmed');
    expect((await page.reload())?.status()).toBe(502);
    await startDoor();
    // Sessions end with the door; the page signs the same device in without a new invitation.
    expect((await shell(page)).status).not.toBe(200);
    expect((await page.reload())?.status()).toBe(200);
    await expect(page.locator('#status')).toContainText('already paired and signed in');
    expect((await shell(page)).status).toBe(200);
    expect(await signIn(page)).toBe('signed in');
    expect((await shell(page)).status).toBe(200);

    const second = await browser!.newContext({ viewport, isMobile: phone, hasTouch: phone });
    const other = await second.newPage();
    await pairBrowser(other, `${label} two`, phone);
    expect((await shell(other)).status).toBe(200);
    const { members } = (await owner('members', '--json')) as {
      members: { memberId: string; displayName: string }[];
    };
    const member = members.find((row) => row.displayName === `${label} two`)!;
    const { machines } = (await owner('members', 'machines', member.memberId, '--json')) as {
      machines: { clientId: string }[];
    };
    expect(machines).toHaveLength(1);
    await owner('members', 'remove-machine', machines[0]!.clientId, '--json');
    expect((await shell(other)).status).not.toBe(200);
    expect(await signIn(other)).toBe('revoked');
    // A removed browser takes a new invitation; nobody has to clear its storage first.
    await pairBrowser(other, `${label} three`, phone);
    expect((await shell(other)).status).toBe(200);
  });
