import { test } from '@playwright/test';
import { reviewScreenshot } from '../e2e/captures.js';
import { freePort, run } from './harness/ask.js';
import { startDoor, type Door } from './harness/browser.js';
import { oneGuestOnOnePage } from './harness/hub.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
import { resolveNetworkColab } from './harness/world.js';

const NAME = 'hub.tail-example.ts.net';

test.afterEach(disposeActiveWorlds);

for (let n = 1; n <= 5; n++)
  test(`one guest works on one shared page of a hub, until the owner removes them ${n}`, async () => {
    test.setTimeout(300_000);
    await withWorld(
      async (world) => {
        const backend = `127.0.0.1:${await freePort()}`;
        const fixture = world.spawn('serve-proxy', resolveNetworkColab().proxy, [NAME, backend]);
        const proxy = (await fixture.event((value) => typeof value.spki === 'string')) as {
          address: string;
          spki: string;
        };
        const port = await freePort();
        const start = (): Promise<Door> =>
          startDoor(world, port, [
            '--listen',
            backend,
            '--public-origin',
            `https://${NAME}`,
            '--tls',
            'proxy',
            '--proxy-peers',
            '127.0.0.1/32',
            '--hub',
          ]);
        let door = await start();
        const command =
          (program: string) =>
          (...args: string[]) =>
            JSON.parse(run(world, program, [...args, '--json'])) as Record<string, unknown>;
        await oneGuestOnOnePage(
          {
            origin: `https://${NAME}`,
            proxy,
            prefix: new URL(door.address).pathname,
            remote: command(world.binaries.remote),
            colab: command(world.binaries.colab),
            restart: async () => {
              await door.colab.stop();
              await door.remote.stop();
              door = await start();
            },
            onDispose: (close) => world.onDispose(close),
          },
          n === 1 ? (page, name) => reviewScreenshot(page, `hub-${name}.png`) : undefined,
        );
      },
      undefined,
      { networkColab: true, pageStore: true },
    );
  });
