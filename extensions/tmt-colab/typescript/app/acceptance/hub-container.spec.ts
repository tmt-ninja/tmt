import { expect, test } from '@playwright/test';
import { execFileSync, spawn } from 'node:child_process';
import fs from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { createInterface } from 'node:readline';
import { freePort } from './harness/ask.js';
import { oneGuestOnOnePage } from './harness/hub.js';
import { resolveBinaries, resolveNetworkColab, resolvePageStoreColab } from './harness/world.js';

/**
 * The hub as it is run (#8764): one container, an HTTPS proxy in front of its published port, and
 * browsers that know only the HTTPS address. Every test makes and removes its own image, network,
 * volume and containers.
 */
const NAME = 'hub.tail-example.ts.net';
const REPOSITORY = path.resolve(import.meta.dirname, '../../../../..');

// Hosted runners only: this suite never starts Docker on a developer's machine. CI never skips it.
test.skip(!process.env.CI, 'Needs Docker, which only the hosted job may use');

const closers: (() => unknown)[] = [];
test.afterEach(async () => {
  const failures: unknown[] = [];
  for (const close of closers.splice(0).reverse()) {
    try {
      await close();
    } catch (error) {
      failures.push(error);
    }
  }
  if (failures.length) throw new AggregateError(failures, 'The hub container test left something');
});

/** Options that belong together may be one array. */
const docker = (...args: (string | string[])[]) =>
  execFileSync('docker', args.flat(), { encoding: 'utf8', timeout: 120_000 }).trim();

/** The shipped Dockerfile around the test executables, which may serve a hub. */
function buildImage(): string {
  const context = fs.mkdtempSync(path.join(tmpdir(), 'hub-image-'));
  closers.push(() => fs.rmSync(context, { recursive: true, force: true }));
  for (const [name, file] of [
    ['tmt', resolveBinaries().tmt],
    ['tmt-remote', resolveNetworkColab().remote],
    ['tmt-colab', resolvePageStoreColab()],
  ] as const)
    fs.copyFileSync(file, path.join(context, name));
  const image = `tmt-colab-hub-test:${path.basename(context).toLowerCase()}`;
  execFileSync(
    'docker',
    [
      'build',
      '--tag',
      image,
      '--file',
      path.join(REPOSITORY, 'extensions/tmt-colab/Dockerfile'),
      context,
    ],
    { stdio: 'pipe', timeout: 240_000 },
  );
  closers.push(() => docker('image', 'rm', '--force', image));
  return image;
}

/** The `tailscale serve` stand-in on this runner, in front of the published port. */
async function startProxy(backend: string): Promise<{ address: string; spki: string }> {
  const child = spawn(resolveNetworkColab().proxy, [NAME, backend], {
    stdio: ['pipe', 'pipe', 'inherit'],
  });
  const gone = new Promise((resolve) => child.once('exit', resolve));
  closers.push(() => {
    child.stdin.end();
    return gone;
  });
  for await (const line of createInterface({ input: child.stdout }))
    return JSON.parse(line) as { address: string; spki: string };
  throw new Error('The proxy stand-in ended before it was ready');
}

for (let n = 1; n <= 5; n++)
  test(`one guest works on one shared page of a hub in a container ${n}`, async ({ request }) => {
    test.setTimeout(900_000);
    const image = buildImage();
    const network = docker('network', 'create', `hub-test-${Date.now()}`);
    closers.push(() => docker('network', 'rm', network));
    const gateway = docker(
      'network',
      'inspect',
      '--format',
      '{{(index .IPAM.Config 0).Gateway}}',
      network,
    );
    const volume = docker('volume', 'create');
    closers.push(() => docker('volume', 'rm', volume));
    // The key of the pages stays outside the volume that holds them.
    const keys = docker('volume', 'create');
    closers.push(() => docker('volume', 'rm', keys));
    docker(
      ['run', '--rm', '--user', '0', '--network', 'none', '--entrypoint', 'sh'],
      ['--mount', `type=volume,source=${keys},target=/keys`, image, '-ec'],
      'head -c 32 /dev/urandom > /keys/page.key; chown -R 10001:10001 /keys; chmod 700 /keys; chmod 600 /keys/page.key',
    );
    const port = await freePort();

    let container: string | undefined;
    const remove = () => {
      if (container) docker('rm', '--force', container);
      container = undefined;
    };
    closers.push(remove);
    const run = () => {
      container = docker(
        ['run', '--detach', '--network', network, '--publish', `127.0.0.1:${port}:8443`],
        ['--mount', `type=volume,source=${volume},target=/var/lib/tmt`, '--health-interval=2s'],
        ['--mount', `type=volume,source=${keys},target=/run/tmt-key,readonly`],
        ['--env', 'TMT_COLAB_KEY_FILE=/run/tmt-key/page.key'],
        ['--env', 'TMT_COLAB_HUB=1', '--env', 'TMT_REMOTE_LISTEN=0.0.0.0:8443'],
        ['--env', `TMT_REMOTE_PUBLIC_ORIGIN=https://${NAME}`],
        ['--env', 'TMT_REMOTE_TLS=proxy', '--env', `TMT_REMOTE_PROXY_PEERS=${gateway}/32`],
        image,
      );
    };
    const health = () =>
      docker(['inspect', '--format', '{{.State.Status}} {{.State.Health.Status}}', container!]);
    const start = async () => {
      run();
      await expect.poll(health, { timeout: 60_000 }).toBe('running healthy');
    };
    const command =
      (extension: string) =>
      (...args: string[]) =>
        JSON.parse(docker('exec', container!, 'tmt', extension, ...args, '--json')) as Record<
          string,
          unknown
        >;
    const remote = command('remote');
    await start();
    const proxy = await startProxy(`127.0.0.1:${port}`);
    const { path: prefix, origins } = remote('status') as { path: string; origins: string[] };
    expect(origins).toContain(`https://${NAME}`);
    // A new hub is empty: nothing of another space is in it.
    expect(command('colab')('ls').pages).toEqual([]);

    await oneGuestOnOnePage({
      origin: `https://${NAME}`,
      proxy,
      prefix,
      remote,
      colab: command('colab'),
      // Another container on the same volume, as an upgrade does it.
      restart: async () => {
        docker('stop', '--timeout', '20', container!);
        remove();
        await start();
      },
      onDispose: (close) => closers.push(close),
    });

    // Turning Remote off at the machine closes the hub, and a restart does not open it.
    const answers = async () => {
      try {
        const reply = await request.get(`https://${proxy.address}${prefix}/join`, {
          headers: { host: NAME },
          ignoreHTTPSErrors: true,
        });
        return reply.status();
      } catch {
        return 0;
      }
    };
    await expect.poll(answers).toBe(200);
    remote('off');
    await expect.poll(answers).not.toBe(200);
    docker('stop', '--timeout', '20', container!);
    remove();
    run();
    await expect.poll(() => health().split(' ')[0], { timeout: 60_000 }).toBe('exited');
    expect(await answers()).not.toBe(200);
  });
