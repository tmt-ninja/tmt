import { backToPageList, homeList, listUrl } from '../test/home-list.js';
import { pageAction } from '../test/page-actions.js';
import { readFileSync } from 'node:fs';
import { createServer } from 'node:http';
import type { Server } from 'node:http';
import type { AddressInfo } from 'node:net';
import { expect, test } from '@playwright/test';
import type { Page } from '@playwright/test';
import { over, rgb, tokens } from './tokens.js';
import { readFrameStyle } from './frame-style.js';
import { servePageRuntime } from './page-runtime.js';
import { chooseTheme } from '../test/shell-menu.js';

let capture: Server;
let origin: string;
const requests: string[] = [];
const referrers: (string | undefined)[] = [];
test.beforeAll(async () => {
  capture = createServer((req, res) => {
    requests.push(req.url ?? '');
    referrers.push(req.headers.referer);
    res.setHeader('Access-Control-Allow-Origin', '*');
    res.setHeader('Content-Type', 'text/html');
    res.end('<h1>A captured request</h1>');
  });
  await new Promise<void>((resolve) => capture.listen(0, '127.0.0.1', resolve));
  origin = `http://127.0.0.1:${(capture.address() as AddressInfo).port}`;
});
test.afterAll(async () => {
  await new Promise<void>((resolve, reject) =>
    capture.close((err) => (err ? reject(err) : resolve())),
  );
});
test.beforeEach(() => {
  requests.length = 0;
  referrers.length = 0;
});

async function mount(
  page: Page,
  source: string,
  layout?: 'column' | 'full',
  probe: { chrome?: boolean } = {},
) {
  return page.evaluate(
    async ({ source, layout, chrome: withChrome }) => {
      const path = '/src/renderer.ts';
      const { mountRenderer } = await import(path);
      // The app behind a probe is the space home, taller than the viewport: the probe leads. The
      // standalone page keeps the header's inset as body padding; the app behind the probe now
      // sits in the TMT shell, which drops that rule, so the probe states it itself.
      document.body.style.paddingTop =
        'calc(var(--colab-header-height) + env(safe-area-inset-top, 0px))';
      const host = document.createElement('div');
      host.id = 'probe';
      document.body.prepend(host);
      // A stand-in for the page's sticky bar, whose height can change while an anchor is revealed.
      const chrome = withChrome ? document.createElement('div') : null;
      if (chrome) {
        chrome.id = 'probe-chrome';
        chrome.style.cssText = 'position:fixed;top:0;left:0;right:0;height:40px;z-index:1';
        document.body.append(chrome);
      }
      const controller = new AbortController();
      const renderer = await mountRenderer(host, source, {
        signal: controller.signal,
        ...(layout ? { layout } : {}),
        ...(chrome
          ? {
              viewportInset: () => chrome.getBoundingClientRect().bottom,
              revealChrome: () => [chrome],
            }
          : {}),
        onState: (state: string) => {
          host.dataset.state = state;
        },
        onAnchors: (resolved: string[]) => {
          host.dataset.resolved = JSON.stringify(resolved);
        },
        onSlots: (slots: unknown[]) => {
          host.dataset.slots = JSON.stringify(slots);
          if (slots.length) host.dataset.firstSlots ??= host.dataset.slots;
        },
        onQuestions: (questions: unknown[], reviews: unknown[]) => {
          host.dataset.questions = JSON.stringify(questions);
          host.dataset.reviews = JSON.stringify(reviews);
        },
        onReadings: (readings: unknown[]) => {
          host.dataset.readings = JSON.stringify(readings);
        },
        onOpenThread: (id: string) => {
          host.dataset.opened = id;
        },
        onOpenList: () => {
          host.dataset.listOpened = String(Number(host.dataset.listOpened ?? '0') + 1);
        },
        onToggleSelectionMode: () => {
          host.dataset.toggles = String(Number(host.dataset.toggles ?? '0') + 1);
        },
        onKey: (key: string) => {
          host.dataset.keys = JSON.stringify([
            ...(JSON.parse(host.dataset.keys ?? '[]') as string[]),
            key,
          ]);
        },
        onAnnotate: () => {
          host.dataset.annotates = String(Number(host.dataset.annotates ?? '0') + 1);
        },
        onSelection: (text: string, selector: unknown, rectangle: unknown) => {
          host.dataset.rectangle = JSON.stringify(rectangle);
          host.dataset.selector = JSON.stringify(selector);
          host.dataset.selection = text;
          host.dataset.selections = JSON.stringify([
            ...(JSON.parse(host.dataset.selections ?? '[]') as string[]),
            text,
          ]);
        },
      });
      // Give legacy scenario inputs explicit paint-only ordinals at the fixture boundary.
      const handle = {
        ...renderer,
        highlight(
          input: { id: string; selector: unknown; ordinal?: number }[],
          draft?: unknown,
          count?: number,
          quiet?: unknown,
          unsent?: unknown,
        ) {
          return Reflect.apply(renderer.highlight, renderer, [
            input.map((anchor, index) => ({ ...anchor, ordinal: anchor.ordinal ?? index + 1 })),
            draft,
            count ?? input.length,
            quiet,
            unsent,
          ]);
        },
      };
      // Test-owned handles never exist in the production entry point.
      Object.assign(window, { probe: { handle, controller } });
      return { ...handle.snapshot } as {
        renderId: string;
        sourceDigest: string;
        source: string;
      };
    },
    { source, layout, chrome: probe.chrome === true },
  );
}

test('space home opens a local page, scripts run, source stays in trusted chrome', async ({
  page,
}) => {
  await page.goto(listUrl('/'));
  await expect(homeList(page)).toBeVisible();
  await page.screenshot({ path: '/tmp/1187-home.png', fullPage: true });
  await page.getByRole('link', { name: /A shared page/ }).click();
  await expect(page.locator('.status').filter({ hasText: 'Live' })).toBeVisible();
  const frame = page.frameLocator('iframe');
  await expect(frame.getByRole('heading', { name: 'Small pages, shared ideas.' })).toBeVisible();
  await frame.getByRole('button', { name: 'Try the page: 0' }).click();
  await expect(frame.getByRole('button', { name: 'Try the page: 1' })).toBeVisible();
  await expect(page.locator('iframe')).toHaveAttribute('sandbox', 'allow-scripts');
  await expect(page.locator('iframe')).toHaveAttribute('referrerpolicy', 'no-referrer');
  await expect(page.locator('iframe')).not.toHaveAttribute('srcdoc');
  await expect(page.locator('iframe')).toHaveAttribute('src', /\/renderer\.html$/);
  await page.screenshot({ path: '/tmp/1187-page-view.png', fullPage: true });
  await (await pageAction(page, 'Source')).click();
  await expect(page.getByRole('textbox')).toHaveAttribute('readonly', '');
  await page.screenshot({ path: '/tmp/1187-page-light.png', fullPage: true });
  const renderId = await page.locator('iframe').getAttribute('data-render-id');
  await chooseTheme(page, 'Dark');
  await expect(frame.getByRole('button', { name: 'Try the page: 1' })).toBeVisible();
  await expect(page.locator('iframe')).toHaveAttribute('data-render-id', renderId!);
  // Wait for the child compositor to paint after the parent theme update.
  await frame.getByRole('button', { name: 'Try the page: 1' }).evaluate(
    (button) =>
      new Promise<void>((resolve) => {
        const view = button.ownerDocument.defaultView!;
        view.requestAnimationFrame(() => view.requestAnimationFrame(() => resolve()));
      }),
  );
  await page.screenshot({ path: '/tmp/1187-page-dark.png', fullPage: true });
  await backToPageList(page);
  await expect(page.locator('iframe')).toHaveCount(0);
  await page.setViewportSize({ width: 390, height: 844 });
  await page.getByRole('link', { name: /A shared page/ }).click();
  await expect(page.frameLocator('iframe').getByRole('heading')).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
  await page.screenshot({ path: '/tmp/1187-page-mobile.png', fullPage: true });
});

test('opaque frame cannot read app storage, cookies, native keys or bridge; no network/top/popup/form authority', async ({
  page,
}) => {
  await page.goto(listUrl('/'));
  await page.evaluate(async () => {
    localStorage.setItem('app-secret', 'do-not-expose');
    document.cookie = 'app-session=secret; SameSite=Strict';
    const key = await crypto.subtle.generateKey({ name: 'AES-GCM', length: 256 }, false, [
      'encrypt',
    ]);
    Object.assign(window, {
      appKey: key,
      bridge: () => {
        document.title = 'dispatched';
      },
    });
  });
  // A real successful external request proves the capture server is not blind.
  await page.evaluate((url) => fetch(url + '/positive-control'), origin);
  expect(requests).toEqual(['/positive-control']);
  await mount(
    page,
    `<p id="proof">running</p><script>
    const denied = fn => { try { fn(); return false; } catch { return true; } };
    const result = {
      storage: denied(() => localStorage.getItem('app-secret')),
      indexedDB: denied(() => indexedDB.open('app-keys')),
      cookie: denied(() => document.cookie),
      parent: denied(() => parent.document.title),
      key: denied(() => parent.appKey),
      bridge: denied(() => parent.bridge()),
      popup: (() => {
        try { return window.open('${origin}/popup') === null; }
        catch (error) { return error instanceof DOMException && ['SecurityError', 'InvalidAccessError'].includes(error.name); }
      })(),
      top: denied(() => top.location.href = '${origin}/top'),
    };
    const image = new Image(); image.src = '${origin}/image'; document.body.append(image);
    const nested = document.createElement('iframe'); nested.src = '${origin}/nested'; document.body.append(nested);
    const form = document.createElement('form'); form.action = '${origin}/form'; document.body.append(form); form.submit();
    const sheet = document.createElement('link'); sheet.rel = 'stylesheet'; sheet.href = '${origin}/style'; document.head.append(sheet);
    const script = document.createElement('script'); script.src = '${origin}/script'; document.head.append(script);
    parent.postMessage({type:'dispatch', operation:'forged'}, '*');
    const module = new Uint8Array([0,97,115,109,1,0,0,0,1,4,1,96,0,0,2,13,1,3,101,110,118,5,102,101,116,99,104,0,0,3,2,1,0,7,7,1,3,114,117,110,0,1,10,6,1,4,0,16,0,11]);
    const publish = () => { document.getElementById('proof').textContent=JSON.stringify(result); };
    WebAssembly.instantiate(module, {env:{fetch:() => {
      fetch('${origin}/fetch').then(() => { result.network=false; }, () => { result.network=true; }).finally(publish);
    }}}).then(({instance}) => { result.wasm=true; instance.exports.run(); }, () => { result.wasm=false; result.network=false; publish(); });
  </script>`,
  );
  const proof = page.frameLocator('#probe iframe').locator('#proof');
  await expect(proof).toContainText('"network":true');
  expect(JSON.parse((await proof.textContent())!)).toEqual({
    storage: true,
    indexedDB: true,
    cookie: true,
    parent: true,
    key: true,
    bridge: true,
    popup: true,
    top: true,
    wasm: true,
    network: true,
  });
  expect(requests).toEqual(['/positive-control']);
  await expect(page).not.toHaveTitle('dispatched');
  await expect(homeList(page)).toBeVisible();
});

test('selection mode annotates a link before ordinary link interception', async ({ page }) => {
  await page.goto('/');
  await mount(page, '<p><a href="https://example.com/">Comment on this link</a></p>');
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  await page.evaluate(() => {
    (
      window as unknown as { probe: { handle: { selectionMode(value: boolean): void } } }
    ).probe.handle.selectionMode(true);
  });
  await page.frameLocator('#probe iframe').getByRole('link').click();
  await expect(page.locator('#probe')).toHaveAttribute('data-selection', 'Comment on this link');
  await expect(page.locator('#probe')).toHaveAttribute('data-annotates', '1');
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
});

test('self-navigation can leak one request, then tears down the frame and never resumes it', async ({
  page,
}) => {
  await page.goto(listUrl('/'));
  await mount(
    page,
    `<button onclick="location.href='${origin}/self-navigation'">Leave frame</button>`,
  );
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  await page.frameLocator('#probe iframe').getByRole('button', { name: 'Leave frame' }).click();
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'navigation');
  await expect(page.locator('#probe iframe')).toHaveCount(0);
  expect(requests).toEqual(['/self-navigation']);
  expect(referrers).toEqual([undefined]);
  // no-referrer also applies to the navigation that the sandbox cannot prevent.
  await expect(homeList(page)).toBeVisible();
});

test('a page whose document takes over five seconds to load still binds, and is not failed', async ({
  page,
}) => {
  test.setTimeout(60_000);
  await page.goto('/');
  // The author's script holds the frame's `load` for 6.5 s, as a very large page does while it
  // parses. The bind acknowledgement follows it, so it arrives after the old 5 s deadline.
  const started = Date.now();
  await mount(
    page,
    '<p id="slow">Heavy page</p><script>for (const t = Date.now(); Date.now() - t < 6500; );</script>',
  );
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready', { timeout: 30_000 });
  expect(Date.now() - started).toBeGreaterThan(5000);
  await expect(page.frameLocator('#probe iframe').locator('#slow')).toBeVisible();
});

test('handshake binds window source and renderId; captured digest and cleanup survive replacement', async ({
  page,
}) => {
  await page.goto('/');
  // Delay the real document so the wrong-window positive-shape reply is tested
  // before the renderer can acknowledge. Use real postMessage delivery on all engines.
  let release!: () => void;
  const gate = new Promise<void>((resolve) => {
    release = resolve;
  });
  await page.route('**/renderer.html', async (route) => {
    await gate;
    await route.continue();
  });
  const source =
    '<p>First</p><script>parent.postMessage({type:"colab.render.bound",renderId:"stale-id"},"*")</script>';
  const captured = await mount(page, source);
  await page.evaluate(() => {
    const admission: (string | undefined)[] = [];
    Object.assign(window, { admission });
    window.addEventListener('message', (event) => {
      if (event.data?.type === 'colab.render.bound')
        admission.push(document.getElementById('probe')!.dataset.state);
    });
  });
  try {
    await page.evaluate(async (renderId) => {
      const sibling = document.createElement('iframe');
      const received = new Promise<void>((resolve) => {
        const listener = (event: MessageEvent) => {
          if (event.source !== sibling.contentWindow) return;
          window.removeEventListener('message', listener);
          resolve();
        };
        window.addEventListener('message', listener);
      });
      sibling.srcdoc = `<script>parent.postMessage({type:'colab.render.bound',renderId:${JSON.stringify(renderId)}},'*')</script>`;
      document.body.append(sibling);
      await received;
      sibling.remove();
    }, captured.renderId);
    await expect(page.locator('#probe')).not.toHaveAttribute('data-state');
  } finally {
    release();
  }
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  expect(
    await page.evaluate(
      () => (window as unknown as { admission: (string | undefined)[] }).admission,
    ),
  ).toEqual([undefined, undefined, 'ready']);
  await expect(page.frameLocator('#probe iframe').getByText('First')).toBeVisible();
  const digest = await page.evaluate(
    async (source) =>
      [...new Uint8Array(await crypto.subtle.digest('SHA-256', new TextEncoder().encode(source)))]
        .map((v) => v.toString(16).padStart(2, '0'))
        .join(''),
    source,
  );
  expect(captured.sourceDigest).toBe(digest);
  expect(captured.renderId.endsWith(':' + digest)).toBe(true);
  await expect(page.locator('#probe iframe')).toHaveAttribute('data-source-digest', digest);
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  await page.evaluate(() => {
    const probe = (window as unknown as { probe: { controller: AbortController } }).probe;
    probe.controller.abort();
    document.getElementById('probe')!.remove();
  });
  expect(await page.locator('iframe').count()).toBe(0);
  const replacement = await mount(page, '<p>Replacement</p>');
  expect(replacement.renderId).not.toBe(captured.renderId);
  expect(replacement.sourceDigest).not.toBe(captured.sourceDigest);
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  await expect(page.frameLocator('#probe iframe').getByText('Replacement')).toBeVisible();
});

test('a delayed first height report keeps window scrolling performed after replacement', async ({
  page,
}) => {
  await page.goto('/');
  await page.evaluate(async () => {
    document.getElementById('root')!.hidden = true;
    const host = document.createElement('div');
    host.id = 'height-probe';
    document.body.append(host);
    const previous = document.createElement('iframe');
    previous.style.height = '4000px';
    host.append(previous);
    const heights: unknown[] = [];
    const hold = (event: MessageEvent) => {
      if (
        event.source === host.querySelector('iframe')?.contentWindow &&
        event.data?.type === 'colab.render.height'
      ) {
        heights.push(event.data);
        event.stopImmediatePropagation();
      }
    };
    window.addEventListener('message', hold, true);
    const path = '/src/renderer.ts';
    const { mountRenderer } = await import(path);
    const controller = new AbortController();
    const handle = await mountRenderer(host, '<div style="height:3500px">Updated page</div>', {
      signal: controller.signal,
      onState: (state: string) => {
        host.dataset.state = state;
      },
    });
    Object.assign(window, { heightProbe: { heights, hold, controller, handle } });
  });
  await expect(page.locator('#height-probe')).toHaveAttribute('data-state', 'ready');
  await expect
    .poll(() =>
      page.evaluate(
        () =>
          (window as unknown as { heightProbe: { heights: unknown[] } }).heightProbe.heights.length,
      ),
    )
    .toBeGreaterThan(0);
  await page.evaluate(() => window.scrollTo(0, 1200));
  expect(await page.evaluate(() => window.scrollY)).toBe(1200);
  const report = await page.evaluate(() => {
    const probe = (
      window as unknown as {
        heightProbe: { heights: unknown[]; hold: (event: MessageEvent) => void };
      }
    ).heightProbe;
    window.removeEventListener('message', probe.hold, true);
    return probe.heights[0];
  });
  await page
    .frameLocator('#height-probe iframe')
    .locator('body')
    .evaluate((_node, report) => {
      parent.postMessage(report, '*');
    }, report);
  await expect
    .poll(async () => (await page.locator('#height-probe iframe').boundingBox())?.height ?? 0)
    .toBeLessThan(4000);
  expect(await page.evaluate(() => window.scrollY)).toBe(1200);
  await page.evaluate(() => {
    (
      window as unknown as { heightProbe: { controller: AbortController } }
    ).heightProbe.controller.abort();
    document.getElementById('height-probe')!.remove();
  });
});

test('a source document replacement tears down the renderer', async ({ page }) => {
  await page.goto('/');
  await mount(
    page,
    `<button onclick="document.open();document.write('<p>Replacement</p>');document.close()">Replace document</button>`,
  );
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  await page
    .frameLocator('#probe iframe')
    .getByRole('button', { name: 'Replace document' })
    .click();
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'navigation');
  await expect(page.locator('#probe iframe')).toHaveCount(0);
});

test('renderer bootstrap ignores sibling and later messages; only the parent initializes it', async ({
  page,
}) => {
  await page.goto('/');
  await page.evaluate(async () => {
    const target = document.createElement('iframe');
    target.id = 'target';
    target.setAttribute('sandbox', 'allow-scripts');
    target.src = '/renderer.html';
    const loaded = new Promise<void>((resolve) => {
      target.onload = () => resolve();
    });
    document.body.append(target);
    await loaded;
    const sibling = document.createElement('iframe');
    sibling.id = 'sibling';
    sibling.srcdoc = '<!doctype html><p>Sibling</p>';
    const siblingLoaded = new Promise<void>((resolve) => {
      sibling.onload = () => resolve();
    });
    document.body.append(sibling);
    await siblingLoaded;
  });
  const sibling = page.frames().find((frame) => frame.url() === 'about:srcdoc')!;
  await sibling.evaluate(() => {
    const digest = 'a'.repeat(64);
    const target = parent.document.querySelector<HTMLIFrameElement>('#target')!;
    target.contentWindow!.postMessage(
      {
        type: 'colab.render.bind',
        renderId: `00000000-0000-4000-8000-000000000001:${digest}`,
        sourceDigest: digest,
        source: '<p>Wrong sender</p>',
        theme: 'light',
      },
      '*',
      [new MessageChannel().port2],
    );
  });
  // A same-target message from the parent is ordered after the sibling message.
  await page.evaluate(() => {
    const digest = 'a'.repeat(64);
    const target = document.querySelector<HTMLIFrameElement>('#target')!;
    target.contentWindow!.postMessage(
      {
        type: 'colab.render.bind',
        renderId: `00000000-0000-4000-8000-000000000001:${digest}`,
        sourceDigest: digest,
        source: '<p>Parent source</p>',
        theme: 'light',
      },
      '*',
      [new MessageChannel().port2],
    );
  });
  await expect(page.frameLocator('#target').getByText('Parent source')).toBeVisible();
  await page.evaluate(() => {
    const digest = 'b'.repeat(64);
    const target = document.querySelector<HTMLIFrameElement>('#target')!;
    target.contentWindow!.postMessage(
      {
        type: 'colab.render.bind',
        renderId: `00000000-0000-4000-8000-000000000002:${digest}`,
        sourceDigest: digest,
        source: '<p>Later source</p>',
        theme: 'dark',
      },
      '*',
      [new MessageChannel().port2],
    );
  });
  // A task in the child after message delivery proves later input had no effect.
  const target = page.frames().find((frame) => frame.url().endsWith('/renderer.html'))!;
  await target.evaluate(() => new Promise<void>((resolve) => setTimeout(resolve, 0)));
  await expect(page.frameLocator('#target').getByText('Parent source')).toBeVisible();
  await expect(page.frameLocator('#target').getByText('Later source')).toHaveCount(0);
});

/** One renderer frame, bound once by its parent with the given extra keys. */
async function bindFrame(page: Page, id: string, extra: Record<string, unknown>) {
  await page.evaluate(
    async ({ id, extra }) => {
      const target = document.createElement('iframe');
      target.id = id;
      target.setAttribute('sandbox', 'allow-scripts');
      target.src = '/renderer.html';
      await new Promise<void>((resolve) => {
        target.onload = () => resolve();
        document.body.append(target);
      });
      const digest = 'c'.repeat(64);
      // The parent keeps its end of the channel: the frame takes its later messages (a change of theme) there.
      const channel = new MessageChannel();
      const held = window as unknown as { colabPorts?: Record<string, MessagePort> };
      held.colabPorts = { ...held.colabPorts, [id]: channel.port1 };
      target.contentWindow!.postMessage(
        {
          type: 'colab.render.bind',
          renderId: `00000000-0000-4000-8000-000000000003:${digest}`,
          sourceDigest: digest,
          source: '<p>Bound text</p>',
          theme: 'light',
          ...extra,
        },
        '*',
        [channel.port2],
      );
    },
    { id, extra },
  );
}

test('a bind may carry a layout; only column and full select the page column, every page gets the marker lane', async ({
  page,
}) => {
  await page.goto('/');
  for (const layout of [undefined, 'freeform', 'canvas', 'column', 'full'] as const) {
    const id = `target-${layout ?? 'none'}`;
    await bindFrame(page, id, layout ? { layout } : {});
    const target = page.frameLocator(`#${id}`);
    await expect(target.getByText('Bound text')).toBeVisible();
    const framed = layout === 'column' || layout === 'full';
    if (framed) await expect(target.locator('html')).toHaveAttribute('data-colab-layout', layout);
    else expect(await target.locator('html').getAttribute('data-colab-layout')).toBeNull();
    // The frame's layer is in every document: the marker lane is for every page, the column only for
    // a framed layout.
    const frame = await target.locator('html').evaluate((html) => {
      const style = getComputedStyle(html);
      return {
        layer: [...html.ownerDocument.styleSheets].some((sheet) =>
          [...sheet.cssRules].some(
            (rule) => rule instanceof CSSLayerBlockRule && rule.name === 'colab-frame',
          ),
        ),
        lane: style.getPropertyValue('--colab-lane').trim(),
        padding: style.paddingRight,
        column: style.getPropertyValue('--colab-column').trim(),
      };
    });
    expect(frame).toEqual({
      layer: true,
      lane: '28px',
      padding: '28px',
      column: framed ? '1280px' : '',
    });
  }
  // An unknown layout is not a bind: the frame stays unwritten.
  await bindFrame(page, 'target-wide', { layout: 'wide' });
  // A task in the child after message delivery proves the message had no effect.
  await page
    .frameLocator('#target-wide')
    .locator('body')
    .evaluate(() => new Promise<void>((resolve) => setTimeout(resolve, 0)));
  await expect(page.frameLocator('#target-wide').getByText('Bound text')).toHaveCount(0);
});

test('every frame carries the design system in its own layer, below the starter and the author, and follows the viewer theme', async ({
  page,
}) => {
  await page.goto('/');
  await bindFrame(page, 'target-ui', {
    source: `<style>.tmt-ui-card.mine{padding:3px}</style>
      <section class="tmt-ui-card" id="plain"><h2 class="tmt-ui-card-title">Card</h2></section>
      <section class="tmt-ui-card mine" id="mine">Mine</section>
      <button class="tmt-ui-action" data-variant="primary" id="action"><span class="tmt-ui-action-label">Go</span></button>`,
  });
  const target = page.frameLocator('#target-ui');
  await expect(target.locator('#plain')).toBeVisible();
  const read = () =>
    target.locator('html').evaluate((html) => {
      const doc = html.ownerDocument;
      const style = (id: string) => getComputedStyle(doc.getElementById(id)!);
      const layers = [...doc.styleSheets].flatMap((sheet) =>
        [...sheet.cssRules].filter((rule) => rule instanceof CSSLayerStatementRule),
      ) as CSSLayerStatementRule[];
      return {
        order: layers.flatMap((rule) => [...rule.nameList]),
        card: {
          padding: style('plain').paddingTop,
          radius: style('plain').borderTopLeftRadius,
          border: style('plain').borderTopWidth,
          fill: style('plain').backgroundColor,
        },
        mine: style('mine').paddingTop,
        action: style('action').paddingTop,
        icon: !!doc.querySelector('tmt-icon svg'),
        hostProfile: getComputedStyle(html).getPropertyValue('--tmt-ui-host-action-padding').trim(),
      };
    });
  const light = await read();
  // One order: the frame, then the starter, then the classes; an author's unlayered rule beats a class.
  // The page runtime's Tailwind layers (theme, base) sit under the components (#5866).
  expect(light.order).toEqual([
    'colab-frame',
    'tmt-starter',
    'theme',
    'base',
    'tmt-ui',
    'tmt-ds-scope',
  ]);
  expect(light.card).toMatchObject({ padding: '24px', radius: '14px', border: '1px' });
  expect(light.mine).toBe('3px');
  expect(light.action).toBe('7px');
  expect(light.hostProfile).toBe('7px 12px');
  // The theme the viewer sends is the theme the classes paint.
  await bindFrame(page, 'target-ui-dark', {
    theme: 'dark',
    source: '<section class="tmt-ui-card" id="plain">Card</section>',
  });
  const dark = await page
    .frameLocator('#target-ui-dark')
    .locator('#plain')
    .evaluate((card) => getComputedStyle(card).backgroundColor);
  expect(dark).not.toBe(light.card.fill);
});

/** WCAG's contrast ratio of the ink of each element of a frame on the paper its body paints, with the
 * root's attributes the design system reads. */
const inkOnPaper = (page: Page, id: string) =>
  page
    .frameLocator(`#${id}`)
    .locator('html')
    .evaluate((html) => {
      const doc = html.ownerDocument;
      const rgb = (value: string) => (value.match(/[\d.]+/g) ?? []).map(Number);
      const luminance = ([r, g, b]: number[]) => {
        const channel = (v: number) =>
          (v /= 255) <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4;
        return 0.2126 * channel(r!) + 0.7152 * channel(g!) + 0.0722 * channel(b!);
      };
      const paper = getComputedStyle(doc.body).backgroundColor;
      const contrast = (ink: string) => {
        const [a, b] = [luminance(rgb(ink)), luminance(rgb(paper))].sort((x, y) => y - x);
        return (a! + 0.05) / (b! + 0.05);
      };
      return {
        paper,
        design: html.hasAttribute('data-colab-design'),
        scheme: html.getAttribute('data-colab-scheme'),
        canvas: getComputedStyle(html).backgroundColor,
        ink: getComputedStyle(doc.body).color,
        ratios: ['plain', 'link', 'table', 'field', 'disclosure']
          .map((name) => doc.getElementById(name))
          .filter((element) => element !== null)
          .map((element) => contrast(getComputedStyle(element).color)),
      };
    });

test('a page that uses the design system gets the paper and ink of the viewer theme; any other page keeps the white canvas', async ({
  page,
}) => {
  await page.goto('/');
  const content = `<p id="plain">Plain text <a id="link" href="#">link</a></p>
    <table class="tmt-ui-table" id="table"><tbody><tr><td>Build</td></tr></tbody></table>
    <label class="tmt-ui-field" id="field"><span class="tmt-ui-field-label">Label</span></label>
    <details class="tmt-ui-disclosure" id="disclosure"><summary>More</summary>Body</details>`;
  const bare = `<p id="plain">Plain text <a id="link" href="#">link</a></p>`;
  // A page with none of the markers is untouched: no paint on the body or the root, in both themes.
  for (const theme of ['light', 'dark'] as const) {
    const id = `target-bare-${theme}`;
    await bindFrame(page, id, { theme, source: bare });
    await expect(page.frameLocator(`#${id}`).locator('#plain')).toBeVisible();
    expect(await inkOnPaper(page, id)).toMatchObject({
      design: false,
      paper: 'rgba(0, 0, 0, 0)',
      canvas: 'rgba(0, 0, 0, 0)',
      ink: 'rgb(0, 0, 0)',
    });
  }
  // A `tmt-ui-*` class, a `<tmt-icon>` or the starter's layer opts the page in.
  const optIns = {
    class: content,
    icon: `<tmt-icon name="check"></tmt-icon>${bare}`,
    starter: `<style>@layer tmt-starter{.x{margin:0}}</style>${bare}`,
  };
  const papers = new Map<string, string>();
  for (const [kind, source] of Object.entries(optIns))
    for (const theme of ['light', 'dark'] as const) {
      const id = `target-pair-${kind}-${theme}`;
      await bindFrame(page, id, { theme, source });
      await expect(page.frameLocator(`#${id}`).locator('#plain, tmt-icon').first()).toBeAttached();
      const found = await inkOnPaper(page, id);
      expect(found.design).toBe(true);
      // Ink on paper in either theme, for the text, the link and the components with no fill of their own.
      expect(found.ratios.length).toBeGreaterThan(0);
      for (const ratio of found.ratios) expect(ratio).toBeGreaterThanOrEqual(4.5);
      // The body paints the paper, not the root, so an author's own `body` background still fills the canvas.
      expect(found.canvas).toBe('rgba(0, 0, 0, 0)');
      papers.set(`${kind}-${theme}`, found.paper);
    }
  for (const kind of Object.keys(optIns))
    expect(papers.get(`${kind}-light`)).not.toBe(papers.get(`${kind}-dark`));
  // An author's unlayered rule beats the pair, with or without the markers, and so does the starter's layer.
  const own = '<style>body{background:rgb(1, 2, 3);color:rgb(250, 250, 250)}</style>';
  const cases = [
    ['bare-own', 'dark', `${own}${bare}`, 'rgb(1, 2, 3)', 'rgb(250, 250, 250)'],
    ['bare-own', 'light', `${own}${bare}`, 'rgb(1, 2, 3)', 'rgb(250, 250, 250)'],
    ['class-own', 'dark', `${own}${content}`, 'rgb(1, 2, 3)', 'rgb(250, 250, 250)'],
    ['class-own', 'light', `${own}${content}`, 'rgb(1, 2, 3)', 'rgb(250, 250, 250)'],
    [
      'starter-own',
      'dark',
      `<style>@layer tmt-starter{body{background:rgb(4, 5, 6);color:rgb(240, 240, 240)}}</style>${bare}`,
      'rgb(4, 5, 6)',
      'rgb(240, 240, 240)',
    ],
  ] as const;
  for (const [kind, theme, source, paper, ink] of cases) {
    const id = `target-own-${kind}-${theme}`;
    await bindFrame(page, id, { theme, source });
    const body = page.frameLocator(`#${id}`).locator('body');
    await expect(body).toHaveCSS('background-color', paper);
    await expect(body).toHaveCSS('color', ink);
  }
});

test("a design-system page the author paints takes the scheme it paints, not the viewer's; an unpainted one follows the viewer", async ({
  page,
}) => {
  await page.goto('/');
  const content = `<p id="plain">Plain text <a id="link" href="#">link</a></p>
    <table class="tmt-ui-table" id="table"><tbody><tr><td>Build</td></tr></tbody></table>
    <label class="tmt-ui-field" id="field"><span class="tmt-ui-field-label">Label</span></label>
    <details class="tmt-ui-disclosure" id="disclosure"><summary>More</summary>Body</details>`;
  const light = '<style>body{background:#fffdf7;color:#2b2b2b}a{color:#0a5c3a}</style>';
  const dark = '<style>body{background:#111418;color:#eef2f4}a{color:#7be0b8}</style>';
  const cases = [
    ['own-light-body-in-dark', 'dark', `${light}${content}`, 'light'],
    ['own-dark-body-in-light', 'light', `${dark}${content}`, 'dark'],
    ['unpainted-in-dark', 'dark', content, 'dark'],
    ['unpainted-in-light', 'light', content, 'light'],
  ] as const;
  for (const [name, theme, source, scheme] of cases) {
    const id = `target-scheme-${name}`;
    await bindFrame(page, id, { theme, source });
    // The frame measures the page's canvas once it has painted, then the components follow what it paints.
    await expect(page.frameLocator(`#${id}`).locator('html')).toHaveAttribute(
      'data-colab-scheme',
      scheme,
    );
    const found = await inkOnPaper(page, id);
    expect(found.ratios.length).toBe(5);
    for (const ratio of found.ratios) expect(ratio, name).toBeGreaterThanOrEqual(4.5);
  }
  // A page without the markers is not the design system's to scheme.
  await bindFrame(page, 'target-scheme-bare', { theme: 'dark', source: '<p id="plain">Bare</p>' });
  await expect(page.frameLocator('#target-scheme-bare').locator('#plain')).toBeVisible();
  expect(await inkOnPaper(page, 'target-scheme-bare')).toMatchObject({
    design: false,
    scheme: null,
  });
});

test('a design-system page the frame paints follows a live change of theme; one the author paints stays as painted', async ({
  page,
}) => {
  await page.goto('/');
  const content = `<p id="plain">Plain text <a id="link" href="#">link</a></p>
    <table class="tmt-ui-table" id="table"><tbody><tr><td>Build</td></tr></tbody></table>
    <label class="tmt-ui-field" id="field"><span class="tmt-ui-field-label">Label</span></label>
    <details class="tmt-ui-disclosure" id="disclosure"><summary>More</summary>Body</details>`;
  const setTheme = (id: string, theme: 'light' | 'dark') =>
    page.evaluate(
      ({ id, theme }) =>
        (window as unknown as { colabPorts: Record<string, MessagePort> }).colabPorts[
          id
        ].postMessage({
          type: 'colab.render.theme',
          renderId: `00000000-0000-4000-8000-000000000003:${'c'.repeat(64)}`,
          theme,
        }),
      { id, theme },
    );
  // The scheme the frame measured must not keep painting the page in itself: an unpainted page is painted by
  // the frame's paper, so it follows the viewer in both directions.
  await bindFrame(page, 'target-live-unpainted', { theme: 'light', source: content });
  const unpainted = page.frameLocator('#target-live-unpainted');
  await expect(unpainted.locator('html')).toHaveAttribute('data-colab-scheme', 'light');
  for (const theme of ['dark', 'light', 'dark'] as const) {
    await setTheme('target-live-unpainted', theme);
    await expect(unpainted.locator('html')).toHaveAttribute('data-colab-scheme', theme);
    await expect(unpainted.locator('body')).toHaveCSS(
      'background-color',
      rgb(tokens.browser.surface.paper[theme]),
    );
    const found = await inkOnPaper(page, 'target-live-unpainted');
    expect(found.ratios.length).toBe(5);
    for (const ratio of found.ratios) expect(ratio, theme).toBeGreaterThanOrEqual(4.5);
  }
  // A page the author paints light stays light under either theme.
  const light = '<style>body{background:#fffdf7;color:#2b2b2b}a{color:#0a5c3a}</style>';
  await bindFrame(page, 'target-live-painted', { theme: 'light', source: `${light}${content}` });
  const painted = page.frameLocator('#target-live-painted');
  await expect(painted.locator('html')).toHaveAttribute('data-colab-scheme', 'light');
  for (const theme of ['dark', 'light'] as const) {
    await setTheme('target-live-painted', theme);
    await expect(painted.locator('html')).toHaveAttribute('data-theme', theme);
    await expect(painted.locator('html')).toHaveAttribute('data-colab-scheme', 'light');
    const found = await inkOnPaper(page, 'target-live-painted');
    for (const ratio of found.ratios) expect(ratio, theme).toBeGreaterThanOrEqual(4.5);
  }
});

test('the native parts of a design-system page take the scheme it paints: a page painted light under a dark viewer is light', async ({
  page,
}) => {
  await page.goto('/');
  const light = '<style>body{background:#fffdf7;color:#2b2b2b}</style>';
  const content = '<p>Plain text</p><input class="tmt-ui-field-control" value="Note">';
  const cases = [
    ['painted-light-in-dark', 'dark', `${light}${content}`, 'light'],
    [
      'painted-dark-in-light',
      'light',
      `<style>body{background:#111418;color:#eef2f4}</style>${content}`,
      'dark',
    ],
    ['unpainted-in-dark', 'dark', content, 'dark'],
    ['unpainted-in-light', 'light', content, 'light'],
  ] as const;
  for (const [name, theme, source, scheme] of cases) {
    const id = `target-native-${name}`;
    await bindFrame(page, id, { theme, source });
    const root = page.frameLocator(`#${id}`).locator('html');
    // The frame measures what the page paints; the native parts follow that, as the tokens do.
    await expect(root, name).toHaveAttribute('data-colab-scheme', scheme);
    await expect(root, name).toHaveCSS('color-scheme', scheme);
  }
  // A page that does not use the design system keeps the browser's own `color-scheme`.
  await bindFrame(page, 'target-native-bare', { theme: 'dark', source: '<p>Bare</p>' });
  await expect(page.frameLocator('#target-native-bare').locator('html')).toHaveCSS(
    'color-scheme',
    'normal',
  );
});

test('the frame treats a page as using the design system exactly as the shared marker vectors say', async ({
  page,
}) => {
  await page.goto('/');
  const vectors = JSON.parse(
    readFileSync(
      new URL('../../../contracts/vectors/design-marker-v1.json', import.meta.url),
      'utf8',
    ),
  );
  expect(vectors.cases.length).toBeGreaterThanOrEqual(20);
  for (const [index, row] of vectors.cases.entries()) {
    const id = `target-marker-${index}`;
    await bindFrame(page, id, { source: row.source });
    const root = page.frameLocator(`#${id}`).locator('html');
    // The bootstrap sets the theme first, so the document is written once it is there.
    await expect(root).toHaveAttribute('data-theme', 'light');
    if (row.usesDesign) await expect(root, row.name).toHaveAttribute('data-colab-design', '');
    else await expect(root, row.name).not.toHaveAttribute('data-colab-design');
  }
});

test('<tmt-icon> draws a bounded Lucide icon with the Colab defaults, and an unknown name draws nothing', async ({
  page,
}) => {
  await page.goto('/');
  await bindFrame(page, 'target-icons', {
    source: `<p>Done <tmt-icon id="ok" name="check"></tmt-icon>
      <tmt-icon id="named" name="circle-check" label="Passed"></tmt-icon>
      <tmt-icon id="none" name="not-an-icon"></tmt-icon>
      <tmt-icon id="proto" name="constructor"></tmt-icon>
      <tmt-icon id="user" name="user"></tmt-icon></p>`,
  });
  const target = page.frameLocator('#target-icons');
  await expect(target.locator('#ok svg')).toHaveCount(1);
  expect(
    await target.locator('#ok svg').evaluate((svg) => ({
      size: [svg.getAttribute('width'), svg.getAttribute('height')],
      stroke: svg.getAttribute('stroke-width'),
      caps: svg.getAttribute('stroke-linecap'),
      hidden: svg.getAttribute('aria-hidden'),
    })),
  ).toEqual({ size: ['16', '16'], stroke: '1.75', caps: 'square', hidden: 'true' });
  // A named icon is an image with that name; unknown names, and names that are only object keys, draw nothing.
  await expect(target.locator('#named svg')).toHaveAttribute('role', 'img');
  await expect(target.locator('#named svg')).toHaveAttribute('aria-label', 'Passed');
  await expect(target.locator('#none svg')).toHaveCount(0);
  await expect(target.locator('#proto svg')).toHaveCount(0);
  // `user` is the same Lucide glyph the shared browser-ui shell draws (`createIcon('user')`, #5722).
  expect(
    await target
      .locator('#user svg > *')
      .evaluateAll((nodes) =>
        nodes.map((node) =>
          node.tagName === 'path'
            ? ['path', node.getAttribute('d')]
            : [node.tagName, ...['cx', 'cy', 'r'].map((name) => node.getAttribute(name))],
        ),
      ),
  ).toEqual([
    ['path', 'M19 21v-2a4 4 0 0 0-4-4H9a4 4 0 0 0-4 4v2'],
    ['circle', '12', '7', '4'],
  ]);
});

test('a page asks for React exactly as the shared marker vectors say', async ({ page }) => {
  const { cases } = JSON.parse(
    readFileSync(
      new URL('../../../contracts/vectors/runtime-marker-v1.json', import.meta.url),
      'utf8',
    ),
  ) as { cases: { name: string; source: string; wantsReact: boolean }[] };
  expect(cases.length).toBeGreaterThan(20);
  await page.goto('/');
  const answers = await page.evaluate(
    async (sources) => {
      const [path, markup] = ['/src/page-runtime.ts', '/src/page-markup.ts'];
      const { wantsReact } = await import(path);
      const { pageMarkup } = await import(markup);
      return sources.map((source: string) => wantsReact(pageMarkup(source)) as boolean);
    },
    cases.map(({ source }) => source),
  );
  expect(cases.map(({ name }, index) => [name, answers[index]])).toEqual(
    cases.map(({ name, wantsReact }) => [name, wantsReact]),
  );
});

test('every page compiles Tailwind utilities with no reset, and only a React page gets React before it runs', async ({
  page,
}) => {
  const fetched = await servePageRuntime(page);
  await page.goto('/');
  // A page with no utility class and no script loads nothing extra and binds as before (#6077).
  await mount(page, '<p id="bare">Bare</p><section class="tmt-ui-card">Card</section>');
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  expect(fetched).toEqual([]);
  await page.evaluate(() => {
    (window as unknown as { probe: { controller: AbortController } }).probe.controller.abort();
    document.querySelector('#probe')?.remove();
  });
  // No marker (#6077): the base and the theme, utilities only. The page's own lists keep their
  // markers, as the frame styles them, and no `window.tmt` exists.
  await mount(
    page,
    '<div id="plain" class="flex gap-2 p-4 text-secondary"><span>a</span><span>b</span></div><ul id="list"><li>one</li></ul><script>document.getElementById("plain").dataset.tmt = String(typeof window.tmt)</script>',
  );
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  const plain = page.frames().find((frame) => frame.url().endsWith('/renderer.html'))!;
  await expect(plain.locator('#plain')).toHaveAttribute('data-tmt', 'undefined');
  await expect(plain.locator('#plain')).toHaveCSS('display', 'flex');
  await expect(plain.locator('#plain')).toHaveCSS('padding-top', '16px');
  await expect(plain.locator('#plain')).toHaveCSS('column-gap', '8px');
  const secondary = await plain.evaluate(() => {
    const probe = document.createElement('span');
    probe.style.color = 'var(--tmt-color-secondary)';
    document.body.append(probe);
    const color = getComputedStyle(probe).color;
    probe.remove();
    return color;
  });
  await expect(plain.locator('#plain')).toHaveCSS('color', secondary);
  await expect(plain.locator('#list')).toHaveCSS('list-style-type', 'disc');
  expect([...fetched].sort()).toEqual(['base', 'colab-runtime.css', 'tailwind']);
  // The theme's tokens follow a dark viewer, but a plain page keeps its own canvas: the theme does
  // not paint it, so its default ink stays readable.
  await plain.evaluate(() => (document.documentElement.dataset.theme = 'dark'));
  await expect(plain.locator('#plain')).toHaveCSS(
    'color',
    await plain.evaluate(() => {
      const probe = document.createElement('span');
      probe.style.color = 'var(--tmt-color-secondary)';
      document.body.append(probe);
      const color = getComputedStyle(probe).color;
      probe.remove();
      return color;
    }),
  );
  expect(
    await plain.evaluate(() => getComputedStyle(document.documentElement).backgroundColor),
  ).toBe('rgba(0, 0, 0, 0)');
  await page.evaluate(() => {
    (window as unknown as { probe: { controller: AbortController } }).probe.controller.abort();
    document.querySelector('#probe')?.remove();
  });
  // A React page gets React too, and all of Tailwind as before, preflight included.
  await mount(
    page,
    '<meta name="tmt-colab-runtime" content="react tailwind"><p id="opted">Marker</p><ul id="list"><li>one</li></ul><script>document.getElementById("opted").dataset.tmt = String(typeof window.tmt.html === "function")</script>',
  );
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  const opted = page.frames().find((frame) => frame.url().endsWith('/renderer.html'))!;
  await expect(opted.locator('#opted')).toHaveAttribute('data-tmt', 'true');
  await expect(opted.locator('#list')).toHaveCSS('list-style-type', 'none');
  // A page without design-system components needs the base, Tailwind compiler and React alone (#6085, #6077, #8064).
  expect([...fetched].sort()).toEqual(['base', 'colab-runtime.css', 'react', 'tailwind']);
});

test('a page without React whose runtime cannot load still renders, with its classes unstyled', async ({
  page,
}) => {
  await servePageRuntime(page, { fail: 'base' });
  await page.goto('/');
  await mount(page, '<p id="plain" class="p-4">Plain</p>');
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  const frame = page.frames().find((frame) => frame.url().endsWith('/renderer.html'))!;
  await expect(frame.locator('#plain')).toHaveText('Plain');
  await expect(frame.locator('#plain')).toHaveCSS('padding-top', '0px');
});

test('an opting-in page whose runtime cannot load fails visibly instead of rendering half-working', async ({
  page,
}) => {
  await servePageRuntime(page, { fail: 'base' });
  await page.goto('/');
  await mount(page, '<meta name="tmt-colab-runtime" content="react"><p>Needs React</p>');
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'failed');
});

test('selection admits bounded text from the current frame, rejects foreign and stale render IDs, and clears on teardown', async ({
  page,
}) => {
  await page.goto('/');
  const captured = await mount(page, '<p id="quote">An exact selected quote</p>');
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  const frame = page.frames().find((frame) => frame.url().endsWith('/renderer.html'))!;
  await frame.evaluate(() => {
    const range = document.createRange();
    range.selectNodeContents(document.getElementById('quote')!);
    getSelection()!.removeAllRanges();
    getSelection()!.addRange(range);
  });
  await expect(page.locator('#probe')).toHaveAttribute('data-selection', 'An exact selected quote');
  // Same-shape wrong-window traffic is ordered before an explicit barrier.
  await page.evaluate(async (renderId) => {
    const sibling = document.createElement('iframe');
    const received = new Promise<void>((resolve) => {
      const listener = (event: MessageEvent) => {
        if (event.source !== sibling.contentWindow) return;
        window.removeEventListener('message', listener);
        resolve();
      };
      window.addEventListener('message', listener);
    });
    sibling.srcdoc = `<script>parent.postMessage({type:'colab.render.selection',renderId:${JSON.stringify(renderId)},text:'foreign'},'*')</script>`;
    document.body.append(sibling);
    await received;
    sibling.remove();
  }, captured.renderId);
  await expect(page.locator('#probe')).toHaveAttribute('data-selection', 'An exact selected quote');
  await frame.evaluate(async (renderId) => {
    parent.postMessage({ type: 'colab.render.selection', renderId: 'stale', text: 'stale' }, '*');
    parent.postMessage({ type: 'colab.render.selection', renderId, text: 'é'.repeat(8193) }, '*');
    parent.postMessage(
      { type: 'colab.render.selection', renderId, text: 'unknown', unexpected: true },
      '*',
    );
    for (const rect of [
      { x: 0, y: 0, width: -1, height: 1 },
      { x: Infinity, y: 0, width: 1, height: 1 },
      { x: 0, y: 1000001, width: 1, height: 1 },
      { x: 0, y: 0, width: 1, height: 1, send: true },
    ])
      parent.postMessage(
        {
          type: 'colab.render.selection',
          renderId,
          text: 'bad rectangle',
          selector: { exact: 'bad rectangle', prefix: '', suffix: '' },
          rect,
        },
        '*',
      );
    // Valid final text proves the channel remains live after rejected inputs.
    parent.postMessage({ type: 'colab.render.selection', renderId, text: 'barrier' }, '*');
  }, captured.renderId);
  await expect(page.locator('#probe')).toHaveAttribute('data-selection', 'barrier');
  expect(JSON.parse((await page.locator('#probe').getAttribute('data-selections'))!)).toEqual([
    'An exact selected quote',
    'barrier',
  ]);
  await page.evaluate(() => {
    const probe = (window as unknown as { probe: { controller: AbortController } }).probe;
    probe.controller.abort();
  });
  await expect(page.locator('#probe iframe')).toHaveCount(0);
  await expect(page.locator('#probe')).toHaveAttribute('data-selection', '');
});

test('the frozen unsaved quote resolves without a thread highlight or marker', async ({ page }) => {
  await page.goto('/');
  await mount(page, '<p>Original quote</p>');
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  await page.evaluate(() => {
    const probe = (
      window as unknown as {
        probe: {
          handle: {
            highlight(anchors: [], draft: { exact: string; prefix: string; suffix: string }): void;
          };
        };
      }
    ).probe;
    probe.handle.highlight([], { exact: 'Original quote', prefix: '', suffix: '' });
  });
  await expect(page.locator('#probe')).toHaveAttribute('data-resolved', '[""]');
  await expect(page.frameLocator('#probe iframe').locator('[data-colab-thread]')).toHaveCount(0);
  expect(
    await page
      .frameLocator('#probe iframe')
      .locator('html')
      .evaluate(() => CSS.highlights?.has('colab-comments') ?? false),
  ).toBe(false);
});

test('quote selectors span tags and Unicode, preserve exact text, detach ambiguity and remap after edits', async ({
  page,
}) => {
  await page.goto('/');
  await mount(
    page,
    '<p id="quote">Before &amp; <em>🌍 exact</em> text. After</p><p id="other">Other</p>',
  );
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  const frame = page.frames().find((f) => f.url().endsWith('/renderer.html'))!;
  await frame.evaluate(() => {
    const range = document.createRange();
    range.selectNodeContents(document.getElementById('quote')!);
    getSelection()!.removeAllRanges();
    getSelection()!.addRange(range);
  });
  await expect(page.locator('#probe')).toHaveAttribute(
    'data-selection',
    'Before & 🌍 exact text. After',
  );
  const selector = JSON.parse((await page.locator('#probe').getAttribute('data-selector'))!);
  expect(selector).toEqual({ exact: 'Before & 🌍 exact text. After', prefix: '', suffix: 'Other' });
  const id = '00000000-0000-4000-8000-000000000001:00000000-0000-4000-8000-000000000002';
  async function highlight(value: { exact: string; prefix: string; suffix: string }) {
    await page.evaluate(
      ({ id, value }) => {
        (
          window as unknown as { probe: { handle: { highlight(v: unknown[]): void } } }
        ).probe.handle.highlight([{ id, selector: value }]);
      },
      { id, value },
    );
  }
  await highlight(selector);
  await expect(page.locator('#probe')).toHaveAttribute('data-resolved', JSON.stringify([id]));
  expect(await frame.evaluate(() => CSS.highlights.get('colab-comments')?.size)).toBe(1);
  await frame.locator('#quote').evaluate((node) => {
    node.innerHTML = 'Before &amp; 🌍 <strong>exact text.</strong> After';
  });
  await expect(page.locator('#probe')).toHaveAttribute('data-resolved', JSON.stringify([id]));
  await frame.locator('#quote').evaluate((node) => {
    node.textContent = 'Changed';
  });
  await expect(page.locator('#probe')).toHaveAttribute('data-resolved', '[]');
  await frame.locator('#other').evaluate((node) => {
    node.textContent = 'same same';
  });
  await highlight({ exact: 'same', prefix: '', suffix: '' });
  await expect(page.locator('#probe')).toHaveAttribute('data-resolved', '[]');
  await highlight({ exact: 'same', prefix: 'Changed', suffix: ' same' });
  await expect(page.locator('#probe')).toHaveAttribute('data-resolved', JSON.stringify([id]));
  await page.evaluate(() =>
    (window as unknown as { probe: { controller: AbortController } }).probe.controller.abort(),
  );
  await expect(page.locator('#probe')).toHaveAttribute('data-resolved', '[]');
});

test('hidden text is excluded; repeated or over-budget quotes detach and fallback overlays leave text intact', async ({
  page,
}) => {
  await page.goto('/');
  await mount(
    page,
    '<p id="quote">Visible <span hidden>hidden poison</span>🌍</p><script>const ignored="poison";</script><p id="many">' +
      'same '.repeat(65) +
      '</p>',
  );
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  const frame = page.frames().find((f) => f.url().endsWith('/renderer.html'))!;
  await frame.locator('#quote').evaluate((node) => {
    const range = document.createRange();
    range.selectNodeContents(node);
    getSelection()!.removeAllRanges();
    getSelection()!.addRange(range);
  });
  await expect(page.locator('#probe')).toHaveAttribute('data-selection', 'Visible 🌍');
  const id = 'test';
  async function highlight(exact: string) {
    await page.evaluate(
      ({ id, exact }) =>
        (
          window as unknown as { probe: { handle: { highlight(v: unknown[]): void } } }
        ).probe.handle.highlight([{ id, selector: { exact, prefix: '', suffix: '' } }]),
      { id, exact },
    );
  }
  await highlight('same');
  await expect(page.locator('#probe')).toHaveAttribute('data-resolved', '[]');
  await frame.evaluate(() => {
    Object.defineProperty(window, 'Highlight', { value: undefined });
  });
  await highlight('Visible 🌍');
  await expect(page.locator('#probe')).toHaveAttribute('data-resolved', JSON.stringify([id]));
  await expect(frame.locator('[data-colab-highlight]:not([data-colab-markers])')).toHaveCount(1);
  await expect(frame.locator('#quote')).toHaveText('Visible hidden poison🌍');
  await frame.locator('#many').evaluate((node) => {
    node.textContent = 'x'.repeat(256 * 1024 + 1);
  });
  await expect(page.locator('#probe')).toHaveAttribute('data-resolved', '[]');
  await expect(frame.locator('[data-colab-highlight]')).toHaveCount(0);
});

test('anchor results accept only the current request and requested unique IDs; cosmetic claims grant no actions', async ({
  page,
}) => {
  await page.goto('/');
  await page.evaluate(() => {
    const Original = MessageChannel;
    Object.assign(window, {
      MessageChannel: class extends Original {
        constructor() {
          super();
          Object.assign(window, { anchorPort: this.port1 });
          const post = this.port1.postMessage.bind(this.port1);
          this.port1.postMessage = (value: unknown) => {
            Object.assign(window, { anchorRequest: value });
            post(value);
          };
        }
      },
    });
  });
  await mount(page, '<p>Visible</p>');
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  const result = await page.evaluate(() => {
    const w = window as unknown as {
      probe: { handle: { highlight(v: unknown[]): void } };
      anchorPort: MessagePort;
      anchorRequest: { renderId: string; requestId: string };
    };
    const highlight = () =>
      w.probe.handle.highlight([
        { id: 'expected', selector: { exact: 'missing', prefix: '', suffix: '' } },
      ]);
    const resolved = () => document.getElementById('probe')!.dataset.resolved;
    const emit = (value: unknown) =>
      w.anchorPort.dispatchEvent(new MessageEvent('message', { data: value }));
    highlight();
    const stale = { ...w.anchorRequest };
    highlight();
    const current = {
      type: 'colab.render.anchors',
      renderId: w.anchorRequest.renderId,
      requestId: w.anchorRequest.requestId,
      resolved: ['expected'],
    };
    const rejected = [];
    for (const data of [
      { ...current, requestId: stale.requestId },
      { ...current, renderId: 'stale' },
      { ...current, resolved: ['foreign'] },
      { ...current, resolved: ['expected', 'expected'] },
      { ...current, extra: true },
      { ...current, positions: [{ id: 'foreign', top: 2 }] },
      { ...current, positions: [{ id: 'expected', top: Infinity }] },
    ]) {
      emit(data);
      rejected.push(resolved());
    }
    emit(current);
    const open = {
      type: 'colab.render.open-thread',
      renderId: current.renderId,
      requestId: current.requestId,
      id: 'expected',
    };
    for (const forged of [
      { ...open, id: 'foreign' },
      { ...open, renderId: 'old' },
      { ...open, requestId: stale.requestId },
      { ...open, send: true },
    ])
      emit(forged);
    const openedBefore = document.getElementById('probe')!.dataset.opened;
    emit(open);
    return {
      rejected,
      positive: resolved(),
      openedBefore,
      opened: document.getElementById('probe')!.dataset.opened,
    };
  });
  expect(result).toEqual({
    rejected: ['[]', '[]', '[]', '[]', '[]', '[]', '[]'],
    positive: '["expected"]',
    openedBefore: undefined,
    opened: 'expected',
  });
  await expect(page.getByTestId('comment-thread')).toHaveCount(0);
  await expect(page.getByTestId('ask-preview')).toHaveCount(0);
});

test('range-end numbers keep distinct targets and quoted hints through resize and anchor scrolling', async ({
  page,
}) => {
  await page.goto('/');
  await mount(
    page,
    '<style>body{margin:20px;position:relative}.space{height:1800px}</style><div id="space" class="space"></div><p id="quote">Anchored line</p><p id="other">Another line</p><div class="space"></div>',
  );
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  await page.evaluate(() => {
    const handle = (
      window as unknown as { probe: { handle: { highlight(value: unknown[]): void } } }
    ).probe.handle;
    handle.highlight(
      [
        ['first', 'Anchored line'],
        ['second', 'Another line'],
      ].map(([id, exact]) => ({ id, selector: { exact, prefix: '', suffix: '' } })),
    );
  });
  const frame = page.frameLocator('#probe iframe');
  const markers = frame.locator('[data-colab-thread]');
  await expect(markers).toHaveCount(2);
  await expect(markers).toHaveText(['1', '2']);
  const marker = markers.filter({ hasText: /^1$/ });
  await expect(marker).toHaveAttribute('title', 'Thread 1: Anchored line');
  const alignment = await frame.locator('#quote').evaluate((node) => {
    const range = node.ownerDocument.createRange();
    range.selectNodeContents(node);
    // The marker stands beside the line, centred on it.
    const box = node.ownerDocument.querySelector('[data-colab-thread]')!.getBoundingClientRect();
    const line = range.getBoundingClientRect();
    return Math.abs(box.top + box.height / 2 - (line.top + line.height / 2));
  });
  expect(alignment).toBeLessThanOrEqual(2);
  const initial = await marker.evaluate((node) => parseFloat((node as HTMLElement).style.top));
  await frame.locator('#space').evaluate((node: HTMLElement) => {
    node.style.height = '2200px';
  });
  await expect
    .poll(() => marker.evaluate((node) => parseFloat((node as HTMLElement).style.top)))
    .toBeGreaterThan(initial + 390);
  await page.evaluate(() =>
    (
      window as unknown as { probe: { handle: { scrollAnchor(id: string): void } } }
    ).probe.handle.scrollAnchor('first'),
  );
  await expect.poll(() => page.evaluate(() => window.scrollY)).toBeGreaterThan(2100);
  expect(
    await frame.locator('html').evaluate((node) => node.ownerDocument.defaultView!.scrollY),
  ).toBe(0);
  await marker.click();
  await expect(page.locator('#probe')).toHaveAttribute('data-opened', 'first');
  await markers.filter({ hasText: /^2$/ }).click();
  await expect(page.locator('#probe')).toHaveAttribute('data-opened', 'second');
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(markers).toHaveCount(2);
  await frame.locator('#quote').evaluate((node) => {
    node.textContent = 'Changed source';
  });
  await expect(marker).toHaveCount(0);
  await expect(page.locator('#probe')).toHaveAttribute('data-resolved', '["second"]');
});

// #7064: an anchor reveal holds the anchor's line `--colab-anchor-gap` under the live chrome while
// the chrome or the frame still lays out; the reader's own scroll ends it, and so does the renderer's
// end. Fonts stay pending here, so the reveal is still active when the chrome changes.
test('an anchor reveal follows late chrome changes until the reader scrolls or the renderer stops', async ({
  page,
}) => {
  await page.addInitScript(() => {
    let release!: () => void;
    const ready = new Promise((resolve) => (release = () => resolve(document.fonts)));
    Object.defineProperty(document.fonts, 'ready', { configurable: true, get: () => ready });
    (window as unknown as { releaseFonts(): void }).releaseFonts = release;
  });
  await page.setViewportSize({ width: 1024, height: 700 });
  await page.goto('/');
  await mount(
    page,
    '<style>body{margin:20px}.space{height:1600px}</style><div class="space"></div><p id="quote">Anchored line</p><div class="space"></div>',
    undefined,
    { chrome: true },
  );
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  await page.evaluate(() =>
    (
      window as unknown as { probe: { handle: { highlight(value: unknown[]): void } } }
    ).probe.handle.highlight([
      { id: 'first', selector: { exact: 'Anchored line', prefix: '', suffix: '' } },
    ]),
  );
  const frame = page.frameLocator('#probe iframe');
  await expect(frame.locator('[data-colab-thread]')).toHaveCount(1);
  const gap = await page.evaluate(
    () =>
      Number.parseFloat(
        getComputedStyle(document.documentElement).getPropertyValue('--colab-anchor-gap'),
      ) || 0,
  );
  const scrollY = () => page.evaluate(() => window.scrollY);
  const chrome = (height: number) =>
    page.evaluate((height) => {
      document.getElementById('probe-chrome')!.style.height = `${height}px`;
    }, height);
  const frames = () =>
    page.evaluate(
      () => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve))),
    );
  await page.evaluate(() =>
    (
      window as unknown as { probe: { handle: { scrollAnchor(id: string): void } } }
    ).probe.handle.scrollAnchor('first'),
  );
  // The page is still short when the reveal starts (the frame grows after it): the line still lands
  // `gap` under the chrome once the frame has grown, not the growth past it.
  const target = async () =>
    (await page.locator('#probe iframe').evaluate((node) => node.getBoundingClientRect().top)) +
    (await scrollY()) +
    (await frame.locator('#quote').evaluate((node) => node.getBoundingClientRect().top)) -
    40 -
    gap;
  await expect.poll(scrollY).toBeGreaterThan(1000);
  await frames();
  const revealed = await scrollY();
  expect(Math.abs(revealed - (await target()))).toBeLessThanOrEqual(1);
  expect(gap).toBeGreaterThan(0);
  // A second bar row arrives while the reveal lays out: the page lands its height higher, so the
  // line keeps the same gap below the taller chrome.
  await page.evaluate(() => {
    window.scrollTo(0, 0);
    (
      window as unknown as { probe: { handle: { scrollAnchor(id: string): void } } }
    ).probe.handle.scrollAnchor('first');
    document.getElementById('probe-chrome')!.style.height = '96px';
  });
  await expect.poll(scrollY).toBe(revealed - 56);
  // The reader's own scroll inside the frame ends the reveal (the frame forwards it; the page sees
  // no event there): the chrome changing again moves nothing.
  const box = (await page.locator('#probe iframe').boundingBox())!;
  const point = { x: box.x + box.width / 2, y: Math.max(box.y, 0) + 200 };
  expect(await page.evaluate(({ x, y }) => document.elementFromPoint(x, y)?.tagName, point)).toBe(
    'IFRAME',
  );
  await page.mouse.move(point.x, point.y);
  await page.mouse.wheel(0, 120);
  await expect.poll(() => page.evaluate(() => window.scrollY)).not.toBe(0);
  await frames();
  const read = await page.evaluate(() => window.scrollY);
  await chrome(40);
  await frames();
  expect(await page.evaluate(() => window.scrollY)).toBe(read);
  // A new reveal, then the renderer stops: its observer and listeners go with it.
  await page.evaluate(() =>
    (
      window as unknown as { probe: { handle: { scrollAnchor(id: string): void } } }
    ).probe.handle.scrollAnchor('first'),
  );
  await expect.poll(scrollY).toBe(revealed);
  await page.evaluate(() =>
    (window as unknown as { probe: { controller: AbortController } }).probe.controller.abort(),
  );
  const stopped = await page.evaluate(() => window.scrollY);
  await chrome(96);
  await frames();
  expect(await page.evaluate(() => window.scrollY)).toBe(stopped);
  await page.evaluate(() => (window as unknown as { releaseFonts(): void }).releaseFonts());
});

test('only IDs, quote selectors and paint ordinals reach author code even when a caller supplies private comment fields', async ({
  page,
}) => {
  await page.goto('/');
  await mount(
    page,
    `<p>Anchor quote</p><script>
    const every = Array.prototype.every;
    Array.prototype.every = function(callback, ...args) {
      if (this[0]?.selector && this[0]?.id) window.anchorTraffic = JSON.stringify(this);
      return every.call(this, callback, ...args);
    };
  </script>`,
  );
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  const secret = 'PRIVATE COMMENT BODY MUST STAY IN PARENT';
  await page.evaluate((secret) => {
    const handle = (
      window as unknown as { probe: { handle: { highlight(value: unknown[]): void } } }
    ).probe.handle;
    handle.highlight([
      {
        id: 'known',
        selector: { exact: 'Anchor quote', prefix: '', suffix: '' },
        label: secret,
        body: secret,
        replies: [secret],
      },
    ]);
  }, secret);
  await expect(page.locator('#probe')).toHaveAttribute('data-resolved', '["known"]');
  const frame = page.frameLocator('#probe iframe');
  const observed = await frame
    .locator('html')
    .evaluate(
      (node) =>
        (node.ownerDocument.defaultView as unknown as { anchorTraffic: string }).anchorTraffic,
    );
  expect(JSON.parse(observed)).toEqual([
    { id: 'known', selector: { exact: 'Anchor quote', prefix: '', suffix: '' }, ordinal: 1 },
  ]);
  expect(observed).not.toContain(secret);
  await expect(frame.locator('[data-colab-thread]')).toHaveAttribute(
    'title',
    'Thread 1: Anchor quote',
  );
});

for (const backward of [false, true])
  test(`pointer selection publishes only after release, at its ${backward ? 'backward' : 'forward'} focus end`, async ({
    page,
  }) => {
    await page.goto('/');
    await mount(
      page,
      '<p id="quote" style="display:inline-block;font:16px monospace">Select these exact words</p>',
    );
    await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
    const frame = page.frames().find((frame) => frame.url().endsWith('/renderer.html'))!;
    const quote = frame.locator('#quote');
    await quote.scrollIntoViewIfNeeded();
    const box = (await quote.boundingBox())!;
    const start = backward ? box.x + box.width - 1 : box.x + 1;
    const end = backward ? box.x + 1 : box.x + box.width - 1;
    await page.mouse.move(start, box.y + box.height / 2);
    await page.mouse.down();
    try {
      await page.mouse.move(end, box.y + box.height / 2, { steps: 8 });
      expect(await frame.evaluate(() => getSelection()!.toString())).toBe(
        'Select these exact words',
      );
      await frame.evaluate(
        () =>
          new Promise<void>((resolve) =>
            requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
          ),
      );
      await expect(page.locator('#probe')).not.toHaveAttribute('data-selection', /.+/);
      await page.keyboard.press('c');
      await expect(page.locator('#probe')).not.toHaveAttribute('data-annotates');
    } finally {
      await page.mouse.up();
    }
    await expect(page.locator('#probe')).toHaveAttribute(
      'data-selection',
      'Select these exact words',
    );
    const rectangle = JSON.parse((await page.locator('#probe').getAttribute('data-rectangle'))!);
    const focus = await frame.evaluate(() => {
      const selection = getSelection()!,
        end = document.createRange();
      end.setStart(selection.focusNode!, selection.focusOffset);
      end.collapse(true);
      const box = end.getBoundingClientRect();
      return { x: box.x, y: box.y, width: box.width, height: box.height };
    });
    expect(rectangle).toEqual(focus);
    // Starting another drag hides the previous affordance instead of retaining a stale quote.
    await page.mouse.move(start, box.y + box.height / 2);
    await page.mouse.down();
    await expect(page.locator('#probe')).toHaveAttribute('data-selection', '');
    await page.mouse.up();
  });

test('an in-place update refreshes the retained selection rectangle', async ({ page }) => {
  await page.goto('/');
  const source =
    '<p id="before" style="height:20px">Before</p><p id="quote">Select these words</p>';
  await mount(page, source);
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  const frame = page.frames().find((item) => item.url().endsWith('/renderer.html'))!;
  await frame.locator('#quote').evaluate((node) => {
    const range = document.createRange();
    range.selectNodeContents(node);
    const selection = getSelection()!;
    selection.removeAllRanges();
    selection.addRange(range);
    document.dispatchEvent(new Event('selectionchange'));
  });
  const probe = page.locator('#probe');
  await expect(probe).toHaveAttribute('data-selection', 'Select these words');
  const before = JSON.parse((await probe.getAttribute('data-rectangle'))!) as { y: number };
  const result = await page.evaluate(
    async (updated) => {
      const probe = (
        window as unknown as { probe: { handle: { update(value: string): Promise<string> } } }
      ).probe;
      return probe.handle.update(updated);
    },
    source.replace('height:20px', 'height:80px'),
  );
  expect(result).toBe('applied');
  await expect(probe).toHaveAttribute('data-selection', 'Select these words');
  await expect
    .poll(async () => {
      const value = await probe.getAttribute('data-rectangle');
      return value ? (JSON.parse(value) as { y: number }).y : 0;
    })
    .toBeGreaterThan(before.y + 50);
});

test('keyboard selection waits for key release; C annotates a completed selection or toggles mode with editing guards', async ({
  page,
}) => {
  await page.goto('/');
  await mount(
    page,
    '<p id="quote" contenteditable>Select words</p><input id="edit"><textarea id="area"></textarea><div id="editable" contenteditable>Editable words</div>',
  );
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  const frame = page.frames().find((frame) => frame.url().endsWith('/renderer.html'))!;
  await frame.locator('#quote').focus();
  await frame
    .locator('#quote')
    .evaluate((node) => getSelection()!.setPosition(node.firstChild, node.textContent!.length));
  await page.keyboard.down('Shift');
  await page.keyboard.down('ArrowLeft');
  await expect.poll(() => frame.evaluate(() => getSelection()!.toString())).toBe('s');
  await frame.evaluate(
    () =>
      new Promise<void>((resolve) =>
        requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
      ),
  );
  await expect(page.locator('#probe')).not.toHaveAttribute('data-selection', /.+/);
  await page.keyboard.up('ArrowLeft');
  await page.keyboard.up('Shift');
  await expect(page.locator('#probe')).toHaveAttribute('data-selection', 's');
  // Editable author text supplies native keyboard selection without a browser caret-mode setting.
  // End editing before exercising the single-key annotation shortcut.
  await frame.locator('#quote').evaluate((node) => node.removeAttribute('contenteditable'));
  for (const key of ['Shift+c', 'Alt+c', 'Control+c', 'Meta+c']) await page.keyboard.press(key);
  await expect(page.locator('#probe')).not.toHaveAttribute('data-annotates');
  await expect(page.locator('#probe')).not.toHaveAttribute('data-toggles');
  // A trusted IME confirmation code on a non-editing target isolates that guard.
  await frame.evaluate(() => {
    document.addEventListener(
      'keydown',
      (event) => {
        Object.assign(window, {
          confirmationKey: { trusted: event.isTrusted, code: event.code, keyCode: event.keyCode },
        });
      },
      { capture: true, once: true },
    );
  });
  const client = await page.context().newCDPSession(page);
  await client.send('Input.dispatchKeyEvent', {
    type: 'rawKeyDown',
    key: 'c',
    code: 'KeyC',
    windowsVirtualKeyCode: 229,
  });
  await client.send('Input.dispatchKeyEvent', {
    type: 'keyUp',
    key: 'c',
    code: 'KeyC',
    windowsVirtualKeyCode: 229,
  });
  await expect(page.locator('#probe')).not.toHaveAttribute('data-annotates');
  await expect(page.locator('#probe')).not.toHaveAttribute('data-toggles');
  expect(
    await frame.evaluate(() => (window as unknown as { confirmationKey: unknown }).confirmationKey),
  ).toEqual({ trusted: true, code: 'KeyC', keyCode: 229 });
  await client.detach();
  await page.keyboard.press('c');
  await expect(page.locator('#probe')).toHaveAttribute('data-annotates', '1');
  await expect(page.locator('#probe')).not.toHaveAttribute('data-toggles');
  await page.keyboard.press('Alt+Enter');
  await expect(page.locator('#probe')).toHaveAttribute('data-annotates', '2');
  await frame.evaluate(() => getSelection()?.removeAllRanges());
  await expect(page.locator('#probe')).toHaveAttribute('data-selection', '');
  await page.keyboard.press('c');
  await expect(page.locator('#probe')).toHaveAttribute('data-toggles', '1');
  await page.keyboard.down('c');
  await expect(page.locator('#probe')).toHaveAttribute('data-toggles', '2');
  await page.keyboard.down('c');
  await page.keyboard.up('c');
  await expect(page.locator('#probe')).toHaveAttribute('data-toggles', '2');
  for (const id of ['edit', 'area', 'editable']) {
    await frame.locator(`#${id}`).focus();
    await page.keyboard.press('c');
    await page.keyboard.press('Alt+Enter');
    await expect(page.locator('#probe')).toHaveAttribute('data-annotates', '2');
    await expect(page.locator('#probe')).toHaveAttribute('data-toggles', '2');
  }
});

test('question groups and split slot geometry admit only the current closed response', async ({
  page,
}) => {
  await page.goto('/');
  await page.evaluate(() => {
    const Original = MessageChannel;
    Object.assign(window, {
      MessageChannel: class extends Original {
        constructor() {
          super();
          Object.assign(window, { questionPort: this.port1 });
          const post = this.port1.postMessage.bind(this.port1);
          this.port1.postMessage = (value: { type?: string }) => {
            if (value.type === 'colab.render.questions')
              Object.assign(window, { questionRequest: value });
            if (value.type === 'colab.render.slots') Object.assign(window, { splitRequest: value });
            post(value);
          };
        }
      },
    });
  });
  await mount(page, '<p>No admitted markup</p>');
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  const result = await page.evaluate(async () => {
    const w = window as unknown as {
      probe: {
        handle: Pick<
          Awaited<ReturnType<typeof import('../src/renderer.js').mountRenderer>>,
          'questions' | 'slots'
        >;
      };
      questionPort: MessagePort;
      questionRequest: { renderId: string; requestId: string; groups: unknown[] };
      splitRequest: {
        renderId: string;
        requestId: string;
        slots: { before: number; height: number }[];
      };
    };
    const id = '80000000-0000-4000-8000-000000000001';
    const group = '80000000-0000-4000-8000-000000000002';
    const section = '80000000-0000-4000-8000-000000000003';
    const reading = '80000000-0000-4000-8000-000000000004';
    const readingBlocks = [{ id: reading, title: 'Read this', closed: false }];
    const blocks = [{ id, title: 'Which heading?' }];
    const groups = [{ id: group, title: 'Review', questions: [id], active: id }];
    const reviews = [{ id: section, title: 'Plan', closed: false }];
    w.probe.handle.questions(blocks, [], groups, reviews, readingBlocks);
    const stale = w.questionRequest.requestId;
    w.probe.handle.questions(blocks, [], groups, reviews, readingBlocks);
    const current = {
      type: 'colab.render.questions',
      renderId: w.questionRequest.renderId,
      requestId: w.questionRequest.requestId,
      questions: [
        { id, selector: { exact: 'Which heading?', prefix: '', suffix: '' }, threads: [] },
      ],
      reviews: [{ id: section, selector: { exact: 'Plan', prefix: '', suffix: '' }, threads: [] }],
      readings: [
        { id: reading, selector: { exact: 'Read this', prefix: '', suffix: '' }, threads: [] },
      ],
    };
    const emit = (value: unknown) =>
      w.questionPort.dispatchEvent(new MessageEvent('message', { data: value }));
    const read = () => document.getElementById('probe')!.dataset.questions;
    const readReviews = () => document.getElementById('probe')!.dataset.reviews;
    const { reviews: _omitted, ...previousShape } = current;
    const rejected = [];
    for (const bad of [
      { ...current, requestId: stale },
      { ...current, renderId: 'old' },
      { ...current, groups },
      // The previous four-key response and every unrequested, forged or repeated section.
      previousShape,
      { ...current, reviews: [{ ...current.reviews[0], answered: true }] },
      { ...current, readings: null },
      { ...current, readings: [{ ...current.readings[0], read: true }] },
      { ...current, readings: [{ ...current.readings[0], id }] },
      { ...current, readings: [{ ...current.readings[0], threads: ['foreign'] }] },
      { ...current, readings: [current.readings[0], current.readings[0]] },
      {
        ...current,
        readings: [
          { ...current.readings[0], selector: { exact: 'Forged', prefix: '', suffix: '' } },
        ],
      },
      { ...current, reviews: [{ ...current.reviews[0], id }] },
      { ...current, reviews: [{ ...current.reviews[0], threads: ['foreign'] }] },
      { ...current, reviews: [current.reviews[0], current.reviews[0]] },
      {
        ...current,
        reviews: [{ ...current.reviews[0], selector: { exact: 'Forged', prefix: '', suffix: '' } }],
      },
      { ...current, questions: [{ ...current.questions[0], answered: true }] },
      { ...current, questions: [{ ...current.questions[0], id: group }] },
      { ...current, questions: [{ ...current.questions[0], threads: ['foreign'] }] },
      { ...current, questions: [current.questions[0], current.questions[0]] },
      {
        ...current,
        questions: [
          { ...current.questions[0], selector: { exact: 'Forged', prefix: '', suffix: '' } },
        ],
      },
    ]) {
      emit(bad);
      rejected.push(read());
    }
    emit(current);
    const admitted = read();
    const admittedReviews = readReviews();
    const admittedReadings = document.getElementById('probe')!.dataset.readings;
    w.probe.handle.slots([{ id: group, height: 99999999, before: 99999999 }]);
    const slot = {
      id: group,
      top: 100,
      beforeTop: 20,
      descriptionHeight: 80,
      left: 24,
      width: 200,
    };
    const placement = {
      type: 'colab.render.slots',
      renderId: w.splitRequest.renderId,
      requestId: w.splitRequest.requestId,
      slots: [slot],
    };
    const geometry = () => document.getElementById('probe')!.dataset.slots;
    const rejectedGeometry = [];
    for (const bad of [
      { ...placement, requestId: stale },
      { ...placement, slots: [{ ...slot, beforeTop: 101 }] },
      { ...placement, slots: [{ ...slot, descriptionHeight: 2001 }] },
      { ...placement, slots: [{ ...slot, descriptionHeight: NaN }] },
      { ...placement, slots: [{ ...slot, beforeTop: -1 }] },
      { ...placement, slots: [{ ...slot, answer: true }] },
      { ...placement, slots: [slot, slot] },
      ...[NaN, Infinity, -1].map((left) => ({ ...placement, slots: [{ ...slot, left }] })),
      ...[NaN, Infinity, -1, 0, 1000001].map((width) => ({
        ...placement,
        slots: [{ ...slot, width }],
      })),
      { ...placement, slots: [{ ...slot, left: innerWidth, width: 1 }] },
      { ...placement, slots: [{ id: group, top: 100 }] },
      {
        ...placement,
        slots: [
          { id: group, top: 100, beforeTop: 20, descriptionHeight: 80, left: 24, wrong: 200 },
        ],
      },
    ]) {
      emit(bad);
      rejectedGeometry.push(geometry());
    }
    emit(placement);
    const placed = geometry();
    const frame = document.querySelector('iframe')!;
    const width = frame.style.width;
    frame.style.width = '10px';
    window.dispatchEvent(new Event('resize'));
    const moving = geometry();
    await new Promise((resolve) => setTimeout(resolve, 600));
    const retired = geometry();
    frame.style.width = width;
    window.dispatchEvent(new Event('resize'));
    emit(placement);
    return {
      rejected,
      admitted,
      admittedReviews,
      admittedReadings,
      groups: w.questionRequest.groups,
      rejectedGeometry,
      clamped: w.splitRequest.slots[0],
      geometry: placed,
      moving,
      retired,
      restored: geometry(),
    };
  });
  expect(result.rejected).toEqual(Array(20).fill('[]'));
  expect(JSON.parse(result.admitted!)).toHaveLength(1);
  expect(JSON.parse(result.admittedReviews!)).toHaveLength(1);
  expect(JSON.parse(result.admittedReadings!)).toHaveLength(1);
  expect(result.groups).toEqual([
    {
      id: '80000000-0000-4000-8000-000000000002',
      title: 'Review',
      questions: ['80000000-0000-4000-8000-000000000001'],
      active: '80000000-0000-4000-8000-000000000001',
    },
  ]);
  expect(result.rejectedGeometry).toEqual(Array(18).fill('[]'));
  // A window that moves keeps the card; one that stays too narrow takes it away (#9245).
  expect(result.moving).toBe(result.geometry);
  expect(result.retired).toBe('[]');
  expect(result.restored).toBe(result.geometry);
  expect(result.clamped).toEqual({
    id: '80000000-0000-4000-8000-000000000002',
    height: 1000000,
    before: 1000000,
  });
  expect(JSON.parse(result.geometry!)).toEqual([
    {
      id: '80000000-0000-4000-8000-000000000002',
      top: 100,
      beforeTop: 20,
      descriptionHeight: 80,
      left: 24,
      width: 200,
    },
  ]);
});

test('chip-form slots admit only the closed chip request and response', async ({ page }) => {
  await page.goto('/');
  await page.evaluate(() => {
    const Original = MessageChannel;
    Object.assign(window, {
      MessageChannel: class extends Original {
        constructor() {
          super();
          Object.assign(window, { chipPort: this.port1 });
          const post = this.port1.postMessage.bind(this.port1);
          this.port1.postMessage = (value: { type?: string }) => {
            if (value.type === 'colab.render.questions')
              Object.assign(window, { questionRequest: value });
            if (value.type === 'colab.render.slots') Object.assign(window, { slotRequest: value });
            post(value);
          };
        }
      },
    });
  });
  await mount(page, '<p>No admitted markup</p>');
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  const result = await page.evaluate(() => {
    const w = window as unknown as {
      probe: {
        handle: Pick<
          Awaited<ReturnType<typeof import('../src/renderer.js').mountRenderer>>,
          'questions' | 'slots'
        >;
      };
      chipPort: MessagePort;
      questionRequest: { groups: unknown[] };
      slotRequest: { renderId: string; requestId: string; slots: unknown[] };
    };
    const id = '80000000-0000-4000-8000-000000000011';
    const group = '80000000-0000-4000-8000-000000000012';
    const lone = '80000000-0000-4000-8000-000000000014';
    const blocks = [
      { id, title: 'Which heading?' },
      { id: lone, title: 'Another?' },
    ];
    const groups = [
      { id: group, title: 'Review', questions: [id], active: id, form: 'chip' as const },
      { id: lone, title: null, questions: [lone], active: lone },
    ];
    // An unknown form is refused whole; the admitted chip form reaches the frame.
    w.probe.handle.questions(blocks, [], [{ ...groups[0], form: 'inline' as 'chip' }, groups[1]]);
    const refused = w.questionRequest === undefined;
    w.probe.handle.questions(blocks, [], groups);
    // A chip size on a block-form group, or alongside `before`, is not a request.
    w.probe.handle.slots([{ id: lone, height: 10, chip: { width: 100, height: 20 } }]);
    const blockRequest = w.slotRequest === undefined;
    w.probe.handle.slots([{ id: group, height: 10, before: 5, chip: { width: 100, height: 20 } }]);
    const mixedRequest = w.slotRequest === undefined;
    w.probe.handle.slots([{ id: group, height: 0, chip: { width: 120.2, height: 24.5 } }]);
    const request = w.slotRequest;
    const placement = {
      type: 'colab.render.slots',
      renderId: request.renderId,
      requestId: request.requestId,
    };
    const slot = {
      id: group,
      top: 100,
      chip: { top: 40, left: 50, width: 121, height: 25 },
      left: 24,
      width: 200,
    };
    const geometry = () => document.getElementById('probe')!.dataset.slots;
    const emit = (value: unknown) =>
      w.chipPort.dispatchEvent(new MessageEvent('message', { data: value }));
    const rejected = [];
    for (const bad of [
      { ...placement, slots: [{ id: group, hidden: false }] },
      { ...placement, slots: [{ id: group, hidden: 'true' }] },
      { ...placement, slots: [{ id: group, hidden: true, top: 0 }] },
      { ...placement, slots: [{ id: lone, hidden: true }] },
      { ...placement, slots: [{ id: 'unknown', hidden: true }] },
      {
        ...placement,
        slots: [
          { id: group, hidden: true },
          { id: group, hidden: true },
        ],
      },
      { ...placement, requestId: 'stale', slots: [{ id: group, hidden: true }] },
      { ...placement, slots: [{ id: group, top: 100 }] },
      { ...placement, slots: [{ ...slot, chip: undefined }] },
      { ...placement, slots: [{ ...slot, chip: { ...slot.chip, extra: 1 } }] },
      { ...placement, slots: [{ ...slot, chip: { top: 1, left: 1, width: 1 } }] },
      ...[0, -1, NaN, Infinity, 1000001].map((width) => ({
        ...placement,
        slots: [{ ...slot, chip: { ...slot.chip, width } }],
      })),
      ...[-1, NaN, 1000001].map((top) => ({
        ...placement,
        slots: [{ ...slot, chip: { ...slot.chip, top } }],
      })),
      { ...placement, slots: [{ ...slot, left: -1 }] },
      { ...placement, slots: [{ ...slot, width: 0 }] },
      {
        ...placement,
        slots: [
          { id: group, top: 100, beforeTop: 20, descriptionHeight: 80, left: 24, width: 200 },
        ],
      },
      { ...placement, slots: [{ ...slot, answer: true }] },
    ]) {
      emit(bad);
      rejected.push(geometry());
    }
    emit({ ...placement, slots: [{ id: group, hidden: true }] });
    const hidden = geometry();
    emit({ ...placement, slots: [slot] });
    const placed = geometry();
    // The same request can lose its spacer and then measure it in the same place (#8379).
    emit({ ...placement, slots: [] });
    const detached = geometry();
    emit({ ...placement, slots: [slot] });
    return {
      refused,
      blockRequest,
      mixedRequest,
      groups: w.questionRequest.groups,
      slots: request.slots,
      rejected,
      hidden,
      placed,
      detached,
      restored: geometry(),
    };
  });
  expect(result.refused).toBe(true);
  expect(result.blockRequest).toBe(true);
  expect(result.mixedRequest).toBe(true);
  expect(result.groups).toEqual([
    {
      id: '80000000-0000-4000-8000-000000000012',
      title: 'Review',
      questions: ['80000000-0000-4000-8000-000000000011'],
      active: '80000000-0000-4000-8000-000000000011',
      form: 'chip',
    },
    {
      id: '80000000-0000-4000-8000-000000000014',
      title: null,
      questions: ['80000000-0000-4000-8000-000000000014'],
      active: '80000000-0000-4000-8000-000000000014',
    },
  ]);
  // The size is rounded up and clamped before it leaves the parent.
  expect(result.slots).toEqual([
    {
      id: '80000000-0000-4000-8000-000000000012',
      height: 0,
      chip: { width: 121, height: 25 },
    },
  ]);
  expect(result.rejected).toEqual(Array(result.rejected.length).fill('[]'));
  expect(JSON.parse(result.hidden!)).toEqual([
    { id: '80000000-0000-4000-8000-000000000012', top: 0, hidden: true },
  ]);
  expect(result.detached).toBe('[]');
  expect(result.restored).toBe(result.placed);
  expect(JSON.parse(result.placed!)).toEqual([
    {
      id: '80000000-0000-4000-8000-000000000012',
      top: 100,
      chip: { top: 40, left: 50, width: 121, height: 25 },
      left: 24,
      width: 200,
    },
  ]);
});

test('a chip slot asked for before its group is registered is placed once the group is', async ({
  page,
}) => {
  await page.goto('/');
  await page.evaluate(() => {
    const Original = MessageChannel;
    Object.assign(window, {
      MessageChannel: class extends Original {
        constructor() {
          super();
          const post = this.port1.postMessage.bind(this.port1);
          const sent: { type?: string; slots?: unknown[] }[] = [];
          Object.assign(window, { sent });
          this.port1.postMessage = (value: { type?: string }) => {
            sent.push(structuredClone(value));
            post(value);
          };
        }
      },
    });
  });
  await mount(
    page,
    '<p>Before.</p><tmt-question data-id="80000000-0000-4000-8000-000000000011" data-kind="short"><p data-question>Which heading?</p></tmt-question>',
  );
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  const slots = await page.evaluate(() => {
    const w = window as unknown as {
      probe: {
        handle: Pick<
          Awaited<ReturnType<typeof import('../src/renderer.js').mountRenderer>>,
          'questions' | 'slots'
        >;
      };
      sent: { type?: string; slots?: unknown[] }[];
    };
    const id = '80000000-0000-4000-8000-000000000011';
    // The page measures its compact block as soon as the frame is ready, which can be before the
    // frame has been told the group: that request is not lost, it waits for the group.
    w.probe.handle.slots([{ id, height: 20, chip: { width: 120, height: 24 } }]);
    w.probe.handle.questions(
      [{ id, title: 'Which heading?' }],
      [],
      [{ id, title: null, questions: [id], active: id, form: 'chip' }],
    );
    return w.sent
      .filter((value) => value.type === 'colab.render.slots')
      .map((value) => value.slots);
  });
  expect(slots).toEqual([
    [{ id: '80000000-0000-4000-8000-000000000011', height: 20, chip: { width: 120, height: 24 } }],
  ]);
});

test('a measured page asked before the frame knows its blocks still gets every placement', async ({
  page,
}) => {
  await page.goto('/');
  const lone = '80000000-0000-4000-8000-000000000021';
  const group = '80000000-0000-4000-8000-000000000022';
  const first = '80000000-0000-4000-8000-000000000023';
  const second = '80000000-0000-4000-8000-000000000024';
  const review = '80000000-0000-4000-8000-000000000025';
  const member = (id: string, kind: string) =>
    `<tmt-question data-id="${id}" data-kind="${kind}" data-agent="a"><p data-question>Question ${id.slice(-2)}?</p></tmt-question>`;
  await mount(
    page,
    `<p>Before.</p>${member(lone, 'short')}<p>Between.</p><tmt-questions data-id="${group}"><p data-title>Group</p>${member(first, 'short')}${member(second, 'short')}</tmt-questions><p>Then.</p><tmt-review data-id="${review}" data-agent="a"><h2 data-title>Section</h2><p>Body.</p></tmt-review><p>After.</p>`,
  );
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  await page.evaluate(
    ([lone, group, first, second, review]) => {
      const w = window as unknown as {
        probe: {
          handle: Pick<
            Awaited<ReturnType<typeof import('../src/renderer.js').mountRenderer>>,
            'questions' | 'slots'
          >;
        };
      };
      const chip = { width: 120, height: 24 };
      // The compact blocks and the section are measured the moment the frame is ready, before
      // the frame has been told which blocks and groups the page holds.
      w.probe.handle.slots([
        { id: lone, height: 20, chip },
        { id: group, height: 20, chip },
        { id: review, height: 30 },
      ]);
      w.probe.handle.questions(
        [lone, first, second].map((id) => ({ id, title: `Question ${id.slice(-2)}?` })),
        [],
        [
          { id: lone, title: null, questions: [lone], active: lone, form: 'chip' as const },
          {
            id: group,
            title: 'Group',
            questions: [first, second],
            active: first,
            form: 'chip' as const,
          },
        ],
        [{ id: review, title: 'Section', closed: false }],
      );
    },
    [lone, group, first, second, review],
  );
  await expect
    .poll(async () =>
      page.evaluate(() =>
        (JSON.parse(document.getElementById('probe')!.dataset.slots ?? '[]') as { id: string }[])
          .map((slot) => slot.id)
          .sort(),
      ),
    )
    .toEqual([lone, group, review].sort());
});

test('inline slots admit only bounded current unique geometry, and the newest place counts', async ({
  page,
}) => {
  await page.goto('/');
  await page.evaluate(() => {
    const Original = MessageChannel;
    Object.assign(window, {
      MessageChannel: class extends Original {
        constructor() {
          super();
          Object.assign(window, { slotPort: this.port1 });
          const post = this.port1.postMessage.bind(this.port1);
          this.port1.postMessage = (value: unknown) => {
            Object.assign(window, { slotRequest: value });
            post(value);
          };
        }
      },
    });
  });
  await mount(page, '<p>No placeholder</p>');
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  const result = await page.evaluate(() => {
    const w = window as unknown as {
      probe: { handle: { slots(v: { id: string; height: number }[]): void } };
      slotPort: MessagePort;
      slotRequest: { renderId: string; requestId: string; slots: { height: number }[] };
    };
    const id = '80000000-0000-4000-8000-000000000001';
    const reserve = () => w.probe.handle.slots([{ id, height: 99999999 }]);
    reserve();
    const stale = w.slotRequest;
    reserve();
    const current = {
      type: 'colab.render.slots',
      renderId: w.slotRequest.renderId,
      requestId: w.slotRequest.requestId,
      slots: [{ id, top: 10 }],
    };
    const emit = (value: unknown) =>
      w.slotPort.dispatchEvent(new MessageEvent('message', { data: value }));
    const read = () => document.getElementById('probe')!.dataset.slots;
    const rejected = [];
    for (const value of [
      { ...current, renderId: 'old' },
      { ...current, requestId: stale.requestId },
      { ...current, slots: [{ id: 'foreign', top: 2 }] },
      { ...current, slots: [{ id, top: Infinity }] },
      { ...current, slots: [{ id, top: -1 }] },
      { ...current, slots: [current.slots[0], current.slots[0]] },
      { ...current, extra: true },
      {
        ...current,
        slots: [{ id, top: 10, beforeTop: 0, descriptionHeight: 10, left: 0, width: 100 }],
      },
      { ...current, slots: [{ id, height: 10 }] },
    ]) {
      emit(value);
      rejected.push(read());
    }
    const clamped = w.slotRequest.slots[0].height;
    for (const top of [10, 20, 30, 40, 50]) emit({ ...current, slots: [{ id, top }] });
    const moved = read();
    emit({ ...current, slots: [] });
    const detached = read();
    emit({ ...current, slots: [{ id, top: 30 }] });
    return { rejected, clamped, moved, detached, back: read() };
  });
  expect(result.rejected).toEqual(Array(9).fill('[]'));
  expect(result.clamped).toBe(1000000);
  expect(JSON.parse(result.moved!)[0].top).toBe(50);
  expect(result.detached).toBe('[]');
  expect(JSON.parse(result.back!)[0].top).toBe(30);
});

test('selection mode outlines one target, captures text-bearing clicks and refuses textless targets', async ({
  page,
}) => {
  await page.goto('/');
  await mount(
    page,
    '<p id="target">Comment on these words</p><div id="empty" style="width:80px;height:80px"></div><p id="drag" style="display:inline-block">Drag these words</p>',
  );
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  const frame = page.frames().find((frame) => frame.url().endsWith('/renderer.html'))!;
  await page.evaluate(() => {
    (
      window as unknown as { probe: { handle: { selectionMode(enabled: boolean): void } } }
    ).probe.handle.selectionMode(true);
  });
  await frame.locator('#target').hover();
  await expect(frame.locator('[data-colab-selection-outline]')).toHaveCount(1);
  expect(
    await readFrameStyle(frame, (body) => {
      const node = body.ownerDocument.querySelector('[data-colab-selection-outline]');
      return node?.isConnected ? getComputedStyle(node).backgroundColor : undefined;
    }),
  ).toBe('rgba(0, 0, 0, 0)');
  await frame.locator('#target').click();
  await expect(page.locator('#probe')).toHaveAttribute('data-selection', 'Comment on these words');
  await expect(page.locator('#probe')).toHaveAttribute('data-annotates', '1');
  const selected = JSON.parse((await page.locator('#probe').getAttribute('data-selector'))!);
  expect(selected.exact).toBe('Comment on these words');
  await frame.locator('#empty').click();
  await expect(frame.getByRole('status')).toHaveText('Select some text to comment');
  await expect(page.locator('#probe')).toHaveAttribute('data-annotates', '1');
  await frame.locator('#target').hover();
  await expect(frame.getByRole('status')).toHaveCount(0);
  const box = (await frame.locator('#drag').boundingBox())!;
  await page.mouse.move(box.x + 1, box.y + box.height / 2);
  await page.mouse.down();
  await page.mouse.move(box.x + box.width - 1, box.y + box.height / 2, { steps: 8 });
  await expect(page.locator('#probe')).toHaveAttribute('data-annotates', '1');
  await page.mouse.up();
  await expect(page.locator('#probe')).toHaveAttribute('data-selection', 'Drag these words');
  await expect(page.locator('#probe')).toHaveAttribute('data-annotates', '2');
  await page.evaluate(() => {
    (
      window as unknown as { probe: { handle: { selectionMode(enabled: boolean): void } } }
    ).probe.handle.selectionMode(false);
  });
  await expect(frame.locator('[data-colab-selection-outline]')).toHaveCount(0);
  await frame.locator('#target').click();
  await expect(page.locator('#probe')).toHaveAttribute('data-annotates', '2');
  // Re-enabling the mode accepts the next element gesture after a completed drag.
  await page.evaluate(() => {
    (
      window as unknown as { probe: { handle: { selectionMode(enabled: boolean): void } } }
    ).probe.handle.selectionMode(true);
  });
  await frame.locator('#target').click();
  await expect(page.locator('#probe')).toHaveAttribute('data-annotates', '3');
});

test('highlight clicks choose the shortest known quote while drag selection and scroll stay native', async ({
  page,
}) => {
  await page.goto('/');
  await mount(
    page,
    '<div style="height:1200px"></div><p style="font:20px monospace">Outer <span id="inner">words</span> tail</p><div style="height:1200px"></div>',
  );
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  await page.evaluate(() => {
    const handle = (
      window as unknown as { probe: { handle: { highlight(value: unknown[]): void } } }
    ).probe.handle;
    handle.highlight([
      { id: 'outer', selector: { exact: 'Outer words tail', prefix: '', suffix: '' } },
      { id: 'inner-z', selector: { exact: 'words', prefix: 'Outer ', suffix: ' tail' } },
      { id: 'inner-a', selector: { exact: 'words', prefix: 'Outer ', suffix: ' tail' } },
    ]);
  });
  await expect(page.locator('#probe')).toHaveAttribute(
    'data-resolved',
    '["outer","inner-z","inner-a"]',
  );
  const frame = page.frameLocator('#probe iframe');
  const quote = frame.locator('#inner');
  await quote.scrollIntoViewIfNeeded();
  await expect
    .poll(async () => (await page.locator('#probe iframe').boundingBox())!.height)
    .toBeGreaterThan(2400);
  await quote.hover();
  await expect(frame.locator('[data-colab-selection-outline]')).toHaveCount(1);
  await expect(quote).toHaveCSS('cursor', 'pointer');
  const scroll = await page.evaluate(() => scrollY);
  const click = (await quote.boundingBox())!;
  await page.mouse.click(click.x + click.width / 2, click.y + click.height / 2);
  await expect(page.locator('#probe')).toHaveAttribute('data-opened', 'inner-a');
  expect(await page.evaluate(() => scrollY)).toBe(scroll);
  await page.evaluate(() => {
    delete document.querySelector<HTMLElement>('#probe')!.dataset.opened;
    (
      window as unknown as { probe: { handle: { selectionMode(value: boolean): void } } }
    ).probe.handle.selectionMode(true);
  });
  await quote.click({ modifiers: ['Control'] });
  await expect(page.locator('#probe')).not.toHaveAttribute('data-opened', /.+/);
  await page.clock.install();
  const hold = (await quote.boundingBox())!;
  await page.mouse.move(hold.x + hold.width / 2, hold.y + hold.height / 2);
  await page.mouse.down();
  await page.clock.fastForward(600);
  await page.mouse.up();
  await expect(page.locator('#probe')).not.toHaveAttribute('data-opened', /.+/);
  await quote.evaluate((node) => node.ownerDocument.getSelection()?.removeAllRanges());
  await quote.click();
  await expect(page.locator('#probe')).toHaveAttribute('data-opened', 'inner-a');
  await expect(page.locator('#probe')).not.toHaveAttribute('data-annotates', /.+/);
  await page.evaluate(() => {
    delete document.querySelector<HTMLElement>('#probe')!.dataset.opened;
  });
  const box = (await quote.boundingBox())!;
  await page.mouse.move(box.x + 2, box.y + box.height / 2);
  await page.mouse.down();
  await page.mouse.move(box.x + box.width - 2, box.y + box.height / 2, { steps: 6 });
  await page.mouse.up();
  await expect(page.locator('#probe')).toHaveAttribute('data-selection', /word/);
  await expect(page.locator('#probe')).toHaveAttribute('data-annotates', '1');
  await expect(page.locator('#probe')).not.toHaveAttribute('data-opened', /.+/);
  await quote.evaluate((node) => {
    node.ownerDocument.getSelection()?.removeAllRanges();
    const rect = node.getBoundingClientRect();
    node.dispatchEvent(
      new MouseEvent('click', {
        bubbles: true,
        clientX: rect.left + 2,
        clientY: rect.top + 2,
        detail: 1,
      }),
    );
  });
  await expect(page.locator('#probe')).not.toHaveAttribute('data-opened', /.+/);
  await page.evaluate(() => {
    const handle = (
      window as unknown as {
        probe: {
          handle: { highlight(value: unknown[]): void; selectionMode(value: boolean): void };
        };
      }
    ).probe.handle;
    handle.selectionMode(false);
    handle.highlight([]);
  });
  await expect(page.locator('#probe')).toHaveAttribute('data-resolved', '[]');
  await expect(frame.locator('[data-colab-selection-outline]')).toHaveCount(0);
  await quote.click();
  await expect(page.locator('#probe')).not.toHaveAttribute('data-opened', /.+/);
});

test.describe('touch highlight opening', () => {
  test.use({ hasTouch: true });
  test('a plain tap opens the existing known discussion', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto('/');
    await mount(page, '<p id="quote">Tap this existing highlight</p>');
    await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
    await page.evaluate(() => {
      (
        window as unknown as { probe: { handle: { highlight(value: unknown[]): void } } }
      ).probe.handle.highlight([
        {
          id: 'touch-thread',
          selector: { exact: 'Tap this existing highlight', prefix: '', suffix: '' },
        },
      ]);
    });
    await expect(page.locator('#probe')).toHaveAttribute('data-resolved', '["touch-thread"]');
    await page.locator('#probe iframe').evaluate((node) => {
      window.scrollTo({
        top: node.getBoundingClientRect().top + scrollY - 120,
        behavior: 'instant',
      });
    });
    const point = await page
      .frameLocator('#probe iframe')
      .locator('#quote')
      .evaluate((node) => {
        const range = node.ownerDocument.createRange();
        range.selectNodeContents(node);
        const box = range.getBoundingClientRect();
        return { x: box.left + box.width / 2, y: box.top + box.height / 2 };
      });
    const iframe = (await page.locator('#probe iframe').boundingBox())!;
    expect(iframe.y + point.y).toBeGreaterThan(56);
    expect(iframe.y + point.y).toBeLessThan(844);
    await page.touchscreen.tap(iframe.x + point.x, iframe.y + point.y);
    await expect(page.locator('#probe')).toHaveAttribute('data-opened', 'touch-thread');
    await expect(page.locator('#probe')).not.toHaveAttribute('data-annotates', /.+/);
  });
});

test('highlight hover coalesces trusted pointer bursts and cancels pending geometry', async ({
  page,
}) => {
  await page.goto('/');
  await mount(page, '<p id="quote" style="font:20px monospace">One highlighted passage</p>');
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  await page.evaluate(() => {
    (
      window as unknown as { probe: { handle: { highlight(value: unknown[]): void } } }
    ).probe.handle.highlight([
      { id: 'one', selector: { exact: 'One highlighted passage', prefix: '', suffix: '' } },
    ]);
  });
  await expect(page.locator('#probe')).toHaveAttribute('data-resolved', '["one"]');
  const frame = page.frameLocator('#probe iframe');
  const quote = frame.locator('#quote');
  await quote.scrollIntoViewIfNeeded();
  const box = (await quote.boundingBox())!;
  await page.clock.install({ time: new Date('2026-01-01T00:00:00Z') });
  await page.clock.pauseAt(new Date('2026-01-01T00:00:01Z'));
  // Drain pending size/marker placement before measuring the frozen pointer burst.
  await page.clock.runFor(200);
  await quote.evaluate(() => {
    const original = Range.prototype.getClientRects;
    let count = 0;
    Range.prototype.getClientRects = function () {
      if (
        this.toString() === 'One highlighted passage' &&
        new Error().stack?.includes('highlightAt')
      )
        count++;
      return original.call(this);
    };
    Object.assign(window, { hoverGeometryCount: () => count });
  });
  const reads = () =>
    quote.evaluate(() =>
      (window as unknown as { hoverGeometryCount(): number }).hoverGeometryCount(),
    );
  for (let offset = 0; offset < 12; offset++)
    await page.mouse.move(box.x + 10 + offset, box.y + box.height / 2);
  expect(await reads()).toBe(0);
  await expect(frame.locator('[data-colab-thread-outline]')).toHaveCount(0);
  await page.clock.runFor(20);
  expect(await reads()).toBe(1);
  await expect(frame.locator('[data-colab-thread-outline]')).toHaveAttribute(
    'data-colab-thread-outline',
    'one',
  );
  // The last point wins, even when the burst started on the highlighted text.
  await page.mouse.move(box.x + 12, box.y + box.height / 2);
  await page.mouse.move(box.x + box.width - 2, box.y + box.height / 2);
  await page.clock.runFor(20);
  expect(await reads()).toBe(2);
  await expect(frame.locator('[data-colab-thread-outline]')).toHaveCount(0);
  // A move out and back within the frozen frame must remain a drag, never a click.
  await page.mouse.move(box.x + 10, box.y + box.height / 2);
  await page.mouse.down();
  await page.mouse.move(box.x + 100, box.y + box.height / 2);
  await page.mouse.move(box.x + 10, box.y + box.height / 2);
  await page.mouse.up();
  await expect(page.locator('#probe')).not.toHaveAttribute('data-opened', /.+/);
  await page.clock.runFor(20);
  expect(await reads()).toBe(3);
  await page.mouse.move(box.x + 11, box.y + box.height / 2);
  await quote.evaluate(() => dispatchEvent(new Event('scroll')));
  await page.clock.runFor(20);
  expect(await reads()).toBe(3);
  await expect(frame.locator('[data-colab-thread-outline]')).toHaveCount(0);
  await page.mouse.move(box.x + 12, box.y + box.height / 2);
  await quote.evaluate(() => dispatchEvent(new PageTransitionEvent('pagehide')));
  await page.clock.runFor(20);
  expect(await reads()).toBe(3);
});

test('a hovered thread passage is tinted through the highlight API, without an outline box', async ({
  page,
}) => {
  await page.goto('/');
  await mount(page, '<p id="quote" style="font:20px monospace">One highlighted passage</p>');
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  await page.evaluate(() => {
    (
      window as unknown as { probe: { handle: { highlight(value: unknown[]): void } } }
    ).probe.handle.highlight([
      { id: 'one', selector: { exact: 'One highlighted passage', prefix: '', suffix: '' } },
    ]);
  });
  await expect(page.locator('#probe')).toHaveAttribute('data-resolved', '["one"]');
  const frame = page.frameLocator('#probe iframe');
  const quote = frame.locator('#quote');
  const box = (await quote.boundingBox())!;
  const tinted = () => quote.evaluate(() => CSS.highlights.has('colab-hover'));
  expect(await tinted()).toBe(false);
  await page.mouse.move(box.x + 10, box.y + box.height / 2);
  await expect.poll(tinted).toBe(true);
  expect(await quote.evaluate(() => CSS.highlights.get('colab-hover')?.size)).toBe(1);
  const outline = frame.locator('[data-colab-thread-outline]');
  await expect(outline).toHaveAttribute('data-colab-thread-outline', 'one');
  expect(
    await readFrameStyle(frame, (body) => {
      const node = body.ownerDocument.querySelector('[data-colab-thread-outline]');
      return node?.isConnected ? getComputedStyle(node).outlineStyle : undefined;
    }),
  ).toBe('none');
  // Past the end of the line of text, still inside the frame: the pointer leaves the passage.
  await page.mouse.move(box.x + box.width - 2, box.y + box.height / 2);
  await expect.poll(tinted).toBe(false);
  await expect(outline).toHaveCount(0);
});

test('the rest highlight underlines the passage in the annotation rule colour', async ({
  page,
}) => {
  await page.goto('/');
  await mount(page, '<p id="quote">One highlighted passage</p>');
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  const frame = page.frameLocator('#probe iframe');
  const rules = await frame.locator('body').evaluate(() => {
    const read = (selector: string) =>
      [...document.styleSheets]
        .flatMap((sheet) => [...sheet.cssRules])
        .filter((rule): rule is CSSStyleRule => (rule as CSSStyleRule).selectorText === selector)
        .map((rule) => ({
          line: rule.style.getPropertyValue('text-decoration-line'),
          style: rule.style.getPropertyValue('text-decoration-style'),
          color: rule.style.getPropertyValue('text-decoration-color'),
          thickness: rule.style.getPropertyValue('text-decoration-thickness'),
          skipInk: rule.style.getPropertyValue('text-decoration-skip-ink'),
          background: rule.style.getPropertyValue('background'),
        }));
    const root = getComputedStyle(document.documentElement);
    return {
      rest: read('::highlight(colab-comments)'),
      hover: read('::highlight(colab-hover)'),
      quiet: read('::highlight(colab-quiet)'),
      accent: root.getPropertyValue('--tmt-ui-color-annotation-rule-selected').trim(),
    };
  });
  expect(rules.accent).toMatch(/^#[0-9a-f]{6}$/i);
  // One accent at three strengths: a light tint under a 1 px rule at rest, a stronger tint under a
  // 2 px rule for the pointer.
  expect(rules.rest).toMatchObject([
    {
      line: 'underline',
      color: 'color-mix(in srgb,var(--tmt-ui-color-annotation-rule-selected) 45%,transparent)',
      thickness: '1px',
      skipInk: 'none',
      background: 'color-mix(in srgb,var(--tmt-ui-color-annotation-rule-selected) 14%,transparent)',
    },
  ]);
  expect(rules.hover).toMatchObject([
    {
      line: 'underline',
      color: 'color-mix(in srgb,var(--tmt-ui-color-annotation-rule-selected) 45%,transparent)',
      thickness: '2px',
      skipInk: 'none',
      background: 'color-mix(in srgb,var(--tmt-ui-color-annotation-rule-selected) 20%,transparent)',
    },
  ]);
  // A resolved thread that is open keeps only a quiet dashed rule: no tint.
  expect(rules.quiet).toEqual([
    {
      line: 'underline',
      style: 'dashed',
      color: 'color-mix(in srgb,var(--tmt-ui-color-annotation-rule-selected) 45%,transparent)',
      thickness: '1px',
      skipInk: 'none',
      background: '',
    },
  ]);
});

/** A renderer frame bound by a test-owned parent that keeps its port, to send the frame raw messages. */
async function bindPort(page: Page, id: string, source: string) {
  const renderId = `00000000-0000-4000-8000-000000000004:${'d'.repeat(64)}`;
  await page.evaluate(
    async ({ id, source, renderId }) => {
      const target = document.createElement('iframe');
      target.id = id;
      target.setAttribute('sandbox', 'allow-scripts');
      target.src = '/renderer.html';
      await new Promise<void>((resolve) => {
        target.onload = () => resolve();
        document.body.append(target);
      });
      const { port1, port2 } = new MessageChannel();
      const waiting = new Map<string, () => void>();
      port1.onmessage = (event) => {
        if (event.data?.type === 'colab.render.anchors') waiting.get(event.data.requestId)?.();
      };
      Object.assign(window, { [`port_${id}`]: { port: port1, waiting } });
      target.contentWindow!.postMessage(
        {
          type: 'colab.render.bind',
          renderId,
          sourceDigest: 'd'.repeat(64),
          source,
          theme: 'light',
        },
        '*',
        [port2],
      );
    },
    { id, source, renderId },
  );
  return renderId;
}
type PortWindow = Window & Record<string, { port: MessagePort; waiting: Map<string, () => void> }>;
/** A highlight request and the frame's answer to it, which comes after every earlier port message. */
const requestHighlight = (
  page: Page,
  id: string,
  renderId: string,
  requestId: string,
  anchors: {
    id: string;
    ordinal: number;
    selector: { exact: string; prefix: string; suffix: string };
  }[],
  unsent: unknown = [],
) =>
  page.evaluate(
    ({ id, renderId, requestId, anchors, unsent }) =>
      new Promise<void>((resolve) => {
        const bound = (window as unknown as PortWindow)[`port_${id}`]!;
        bound.waiting.set(requestId, resolve);
        bound.port.postMessage({
          type: 'colab.render.highlight',
          renderId,
          requestId,
          anchors,
          threadCount: Math.max(0, ...anchors.map((anchor) => anchor.ordinal)),
          draft: null,
          quiet: null,
          unsent,
        });
      }),
    { id, renderId, requestId, anchors, unsent },
  );
const sendToFrame = (page: Page, id: string, message: unknown) =>
  page.evaluate(
    ({ id, message }) => (window as unknown as PortWindow)[`port_${id}`]!.port.postMessage(message),
    { id, message },
  );
/** The passages the frame paints in the selected look, or null when it paints none. */
const selectedPassages = (page: Page, id: string) =>
  page
    .frameLocator(`#${id}`)
    .locator('html')
    .evaluate(() => {
      const selected = CSS.highlights.get('colab-selected');
      return selected
        ? { passages: [...selected].map((range) => range.toString()), priority: selected.priority }
        : null;
    });

/** The labels of the lane markers that wear the open-thread ring. */
const ringedMarkers = (page: Page, id: string) =>
  page
    .frameLocator(`#${id}`)
    .locator('.annotation-number[data-colab-selected]')
    .evaluateAll((nodes) => nodes.map((node) => node.textContent));

test('focus restoration admits only a current rendered thread marker', async ({ page }) => {
  await page.goto('/');
  const id = 'focus-thread';
  const renderId = await bindPort(
    page,
    id,
    '<p>First focus passage.</p><p>Second focus passage.</p>',
  );
  const anchors = [
    { id: 'first', ordinal: 1, selector: { exact: 'First focus passage', prefix: '', suffix: '' } },
    {
      id: 'second',
      ordinal: 2,
      selector: { exact: 'Second focus passage', prefix: '', suffix: '' },
    },
  ];
  const request = '00000000-0000-4000-8000-0000000000a1';
  const barrier = '00000000-0000-4000-8000-0000000000a2';
  await requestHighlight(page, id, renderId, request, anchors);
  const frame = page.frameLocator(`#${id}`);
  await page.evaluate((id) => {
    const bound = (window as unknown as PortWindow)[`port_${id}`]!;
    const receive = bound.port.onmessage!;
    const opened: string[] = [];
    Reflect.set(window, '__scriptOpens', opened);
    bound.port.onmessage = (event) => {
      if (
        event.data?.type === 'colab.render.open-thread' ||
        event.data?.type === 'colab.render.open-list'
      )
        opened.push(event.data.type);
      receive.call(bound.port, event);
    };
  }, id);
  await frame.locator('html').evaluate(() => {
    const messages: string[] = [];
    Reflect.set(window, '__focusMessages', messages);
    window.addEventListener('message', (event) => messages.push(String(event.data?.type)));
  });
  await frame.locator('[data-colab-thread="second"]').evaluate((node: HTMLElement) => node.click());
  await sendToFrame(page, id, {
    type: 'colab.render.focus-thread',
    renderId,
    requestId: request,
    id: 'first',
  });
  await expect(frame.locator('[data-colab-thread="first"]')).toBeFocused();
  await frame.locator('[data-colab-thread="second"]').focus();
  await sendToFrame(page, id, {
    type: 'colab.render.focus-thread',
    renderId,
    requestId: request,
    id: 'first',
  });
  for (const message of [
    { type: 'colab.render.focus-thread', renderId, requestId: barrier, id: 'second' },
    { type: 'colab.render.focus-thread', renderId: 'other', requestId: request, id: 'second' },
    { type: 'colab.render.focus-thread', renderId, requestId: request, id: 'second', extra: true },
    { type: 'colab.render.focus-thread', renderId, requestId: request, id: 'unknown' },
    { type: 'colab.render.focus-thread', renderId, requestId: request, id: null },
    { type: 'colab.render.focus-thread', renderId, requestId: request, id: 2 },
  ])
    await sendToFrame(page, id, message);
  await requestHighlight(page, id, renderId, barrier, anchors);
  expect(await page.evaluate(() => Reflect.get(window, '__scriptOpens'))).toEqual([]);
  expect(
    await frame.locator('html').evaluate(() => Reflect.get(window, '__focusMessages')),
  ).toEqual([]);
  await expect(frame.locator('[data-colab-thread="second"]')).toBeFocused();
  await page.evaluate(() => {
    document.body.tabIndex = -1;
    document.body.focus();
  });
  await requestHighlight(page, id, renderId, '00000000-0000-4000-8000-0000000000a3', anchors);
  await expect(page.locator('body')).toBeFocused();
});

test('a press on a marker opens its thread though the page draws its marks again before the release (#9672)', async ({
  page,
}) => {
  await page.goto('/');
  const id = 'pressed-marker';
  const renderId = await bindPort(
    page,
    id,
    '<p>First pressed passage.</p><p>Second pressed passage.</p><p>Third pressed passage.</p>',
  );
  const anchor = (key: string, ordinal: number, exact: string) => ({
    id: key,
    ordinal,
    selector: { exact, prefix: '', suffix: '' },
  });
  const second = anchor('second', 2, 'Second pressed passage');
  const third = anchor('third', 3, 'Third pressed passage');
  const request = (last: number) => `00000000-0000-4000-8000-0000000000b${last}`;
  await requestHighlight(page, id, renderId, request(1), [second, third]);
  await page.evaluate((id) => {
    const bound = (window as unknown as PortWindow)[`port_${id}`]!;
    const receive = bound.port.onmessage!;
    const opened: unknown[] = [];
    Reflect.set(window, '__opened', opened);
    bound.port.onmessage = (event) => {
      if (event.data?.type === 'colab.render.open-thread')
        opened.push([event.data.requestId, event.data.id]);
      receive.call(bound.port, event);
    };
  }, id);
  const opened = () => page.evaluate(() => Reflect.get(window, '__opened'));
  const marker = page.frameLocator(`#${id}`).locator('[data-colab-thread="second"]');
  await marker.hover();
  await page.mouse.down();
  // Another thread arrives above the pressed one: every mark is drawn again.
  await requestHighlight(page, id, renderId, request(2), [
    anchor('first', 1, 'First pressed passage'),
    second,
    third,
  ]);
  await expect(page.frameLocator(`#${id}`).locator('[data-colab-thread]')).toHaveText([
    '1',
    '2',
    '3',
  ]);
  await page.mouse.up();
  await expect.poll(opened).toEqual([[request(2), 'second']]);
  // A thread that left the page takes its marker with it: that press opens nothing.
  await marker.hover();
  await page.mouse.down();
  await requestHighlight(page, id, renderId, request(3), [third]);
  await page.mouse.up();
  await expect(marker).toHaveCount(0);
  await requestHighlight(page, id, renderId, request(4), []);
  await expect(page.frameLocator(`#${id}`).locator('[data-colab-markers]')).toHaveCount(0);
  expect(await opened()).toEqual([[request(2), 'second']]);
});

test('a selection paints one passage in the selected look, and anything that is not a selection of the current request is refused', async ({
  page,
}) => {
  await page.goto('/');
  const id = 'selecting';
  const renderId = await bindPort(
    page,
    id,
    '<p>First passage of the page.</p><p>Second passage of the page.</p><p>Third passage.</p>',
  );
  const anchor = (key: string, ordinal: number, exact: string) => ({
    id: key,
    ordinal,
    selector: { exact, prefix: '', suffix: '' },
  });
  const anchors = [
    anchor('t0', 1, 'First passage'),
    anchor('t1', 2, 'Second passage'),
    anchor('t2', 3, 'Third passage'),
  ];
  const first = '00000000-0000-4000-8000-0000000000a1';
  const second = '00000000-0000-4000-8000-0000000000a2';
  const third = '00000000-0000-4000-8000-0000000000a3';
  await requestHighlight(page, id, renderId, first, anchors);
  // No selection: today's look, nothing in the selected highlight.
  expect(await selectedPassages(page, id)).toBeNull();
  const select = (requestId: string, value: unknown = 't1', extra: object = {}) =>
    sendToFrame(page, id, {
      type: 'colab.render.select',
      renderId,
      requestId,
      id: value,
      ...extra,
    });
  await select(first);
  await requestHighlight(page, id, renderId, second, anchors);
  // The selection outlives a new request, painted above the hover tint.
  expect(await selectedPassages(page, id)).toEqual({ passages: ['Second passage'], priority: 2 });
  // Its lane marker, and only that one, wears the ring.
  expect(await ringedMarkers(page, id)).toEqual(['2']);
  // Each of these is refused and leaves the selection as it was: a stale request, another render, an
  // extra key, a missing id, an id that is not text, empty (the draft), unknown, or a list.
  for (const message of [
    { type: 'colab.render.select', renderId, requestId: first, id: 't0' },
    { type: 'colab.render.select', renderId: 'other', requestId: second, id: 't0' },
    { type: 'colab.render.select', renderId, requestId: second, id: 't0', extra: true },
    { type: 'colab.render.select', renderId, requestId: second },
    { type: 'colab.render.select', renderId, requestId: second, id: 7 },
    { type: 'colab.render.select', renderId, requestId: second, id: '' },
    { type: 'colab.render.select', renderId, requestId: second, id: 'not-a-thread' },
    { type: 'colab.render.select', renderId, requestId: second, id: ['t0'] },
    { type: 'colab.render.select', renderId, requestId: second, id: { id: 't0' } },
  ])
    await sendToFrame(page, id, message);
  await requestHighlight(page, id, renderId, third, anchors);
  expect(await selectedPassages(page, id)).toEqual({ passages: ['Second passage'], priority: 2 });
  expect(await ringedMarkers(page, id)).toEqual(['2']);
  // Another thread replaces it; there is one selected passage at a time.
  const fourth = '00000000-0000-4000-8000-0000000000a4';
  await select(third, 't0');
  await requestHighlight(page, id, renderId, fourth, anchors);
  expect(await selectedPassages(page, id)).toEqual({ passages: ['First passage'], priority: 2 });
  expect(await ringedMarkers(page, id)).toEqual(['1']);
  // A request that no longer holds the thread paints nothing, and null clears the selection.
  const fifth = '00000000-0000-4000-8000-0000000000a5';
  await requestHighlight(page, id, renderId, fifth, anchors.slice(1));
  expect(await selectedPassages(page, id)).toBeNull();
  expect(await ringedMarkers(page, id)).toEqual([]);
  await requestHighlight(page, id, renderId, '00000000-0000-4000-8000-0000000000a6', anchors);
  expect(await selectedPassages(page, id)).toEqual({ passages: ['First passage'], priority: 2 });
  await select('00000000-0000-4000-8000-0000000000a6', null);
  await requestHighlight(page, id, renderId, '00000000-0000-4000-8000-0000000000a7', anchors);
  expect(await selectedPassages(page, id)).toBeNull();
  expect(await ringedMarkers(page, id)).toEqual([]);
});

test('the ring marks the open thread on a +n pill that holds it, and changes no size', async ({
  page,
}) => {
  await page.goto('/');
  await mount(
    page,
    '<style>body{margin:0}p{font:16px/32px system-ui;margin:0 0 0 24px}</style><p>Alpha beta and gamma delta on one line</p><p>Second paragraph on its own line</p>',
  );
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  const frame = page.frameLocator('#probe iframe');
  await page.evaluate(() => {
    const { handle } = (
      window as unknown as {
        probe: { handle: { highlight(value: unknown[]): void } };
      }
    ).probe;
    handle.highlight([
      { id: 'one', selector: { exact: 'Alpha beta', prefix: '', suffix: '' } },
      { id: 'two', selector: { exact: 'gamma delta', prefix: '', suffix: '' } },
      { id: 'three', selector: { exact: 'Second paragraph', prefix: '', suffix: '' } },
    ]);
  });
  const markers = frame.locator('.annotation-number');
  await expect(markers).toHaveText(['+2', '3']);
  const geometry = () =>
    readFrameStyle(frame, (body) => {
      const nodes = [...body.ownerDocument.querySelectorAll('.annotation-number')];
      if (nodes.length === 0 || nodes.some((node) => !node.isConnected)) return undefined;
      return nodes.map((node) => {
        const box = node.getBoundingClientRect();
        const style = getComputedStyle(node);
        return {
          width: box.width,
          height: box.height,
          ring:
            style.outlineStyle === 'none' ? 'none' : `${style.outlineWidth} ${style.outlineOffset}`,
          color: style.outlineColor,
        };
      });
    });
  const rest = await geometry();
  expect(rest.map((marker) => marker.ring)).toEqual(['none', 'none']);
  const select = (id: string | null) =>
    page.evaluate(
      (id) =>
        (
          window as unknown as { probe: { handle: { select(id: string | null): void } } }
        ).probe.handle.select(id),
      id,
    );
  // A member of the pill is open: the pill wears the ring and the single marker does not.
  await select('two');
  await expect(frame.locator('.annotation-number[data-colab-selected]')).toHaveText(['+2']);
  const ringed = await geometry();
  const ring = rgb(tokens.browser.color['annotation-rule-selected'].light);
  expect(ringed[0]).toMatchObject({ ring: '2px -2px', color: ring });
  expect(ringed[1]).toMatchObject({ ring: 'none' });
  // The ring changes no size: it is drawn inside the 24 px target.
  expect(ringed.map(({ width, height }) => ({ width, height }))).toEqual(
    rest.map(({ width, height }) => ({ width, height })),
  );
  await select('three');
  await expect(frame.locator('.annotation-number[data-colab-selected]')).toHaveText(['3']);
  await select(null);
  await expect(frame.locator('.annotation-number[data-colab-selected]')).toHaveCount(0);
});

test('the selected highlight is the deepest tint under a solid 2 px accent rule, above the hover look', async ({
  page,
}) => {
  await page.goto('/');
  await mount(page, '<p id="quote">One highlighted passage</p>');
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  const frame = page.frameLocator('#probe iframe');
  const rules = await frame.locator('body').evaluate(() => {
    const read = (selector: string) => {
      const rule = [...document.styleSheets]
        .flatMap((sheet) => [...sheet.cssRules])
        .find((value): value is CSSStyleRule => (value as CSSStyleRule).selectorText === selector);
      return {
        line: rule?.style.getPropertyValue('text-decoration-line'),
        color: rule?.style.getPropertyValue('text-decoration-color'),
        thickness: rule?.style.getPropertyValue('text-decoration-thickness'),
        skipInk: rule?.style.getPropertyValue('text-decoration-skip-ink'),
        background: rule?.style.getPropertyValue('background'),
      };
    };
    const root = getComputedStyle(document.documentElement);
    return {
      hover: read('::highlight(colab-hover)'),
      selected: read('::highlight(colab-selected)'),
      stroke: root.getPropertyValue('--tmt-ui-color-annotation-rule-selected').trim(),
    };
  });
  expect(rules.selected).toEqual({
    line: 'underline',
    color: 'var(--tmt-ui-color-annotation-rule-selected)',
    thickness: '2px',
    skipInk: 'none',
    background: 'var(--tmt-ui-surface-annotation-highlight-selected)',
  });
  // Between the pointer's look and the open thread's: the same thickness, so the two do not read
  // alike by the rule's colour (the accent whole, not at 45 %) and the ground under it (its own against a 20 % tint).
  expect(rules.hover.thickness).toBe(rules.selected.thickness);
  expect(rules.hover.color).not.toBe(rules.selected.color);
  expect(rules.stroke).toBe(tokens.browser.color['annotation-rule-selected'].light.toLowerCase());
});

/** The pixel row of the clip that one colour other than the page's or the tint's covers most: how much
 * of the clip's width the rule covers there and how much shows the tint instead, which is a gap in the
 * rule. A glyph's tail crossing the rule is neither. The rule is translucent, so its colour is the one
 * the row shows, not a token's. */
async function ruleRow(
  page: Page,
  clip: { x: number; y: number; width: number; height: number },
  tint: string,
) {
  const png = (await page.screenshot({ clip })).toString('base64');
  return page.evaluate(
    async ({ png, tint }) => {
      const image = new Image();
      image.src = `data:image/png;base64,${png}`;
      await image.decode();
      const canvas = document.createElement('canvas');
      canvas.width = image.width;
      canvas.height = image.height;
      const context = canvas.getContext('2d')!;
      context.drawImage(image, 0, 0);
      const { data, width, height } = context.getImageData(0, 0, image.width, image.height);
      const channels = (hex: string) => [1, 3, 5].map((at) => parseInt(hex.slice(at, at + 2), 16));
      const near = (at: number, colour: number[], tolerance: number) =>
        colour.every((channel, index) => Math.abs(data[at + index]! - channel) <= tolerance);
      const page = [255, 255, 255];
      let best = { rule: 0, gaps: 1 };
      for (let y = 0; y < height; y++) {
        const colours = new Map<string, number>();
        let gaps = 0;
        for (let x = 0; x < width; x++) {
          const at = (y * width + x) * 4;
          if (near(at, channels(tint), 4)) gaps++;
          else if (!near(at, page, 4)) {
            const key = `${data[at]},${data[at + 1]},${data[at + 2]}`;
            colours.set(key, (colours.get(key) ?? 0) + 1);
          }
        }
        const ruled = Math.max(0, ...colours.values());
        if (ruled / width > best.rule) best = { rule: ruled / width, gaps: gaps / width };
      }
      return best;
    },
    { png, tint },
  );
}

test('the hover and selected rules run unbroken under descenders', async ({ page }) => {
  await page.goto('/');
  await mount(
    page,
    '<style>body{margin:24px;font:28px/2 system-ui;background:#fff;color:#343434}</style><p id="quote">typography, jumping quickly</p><p id="other">Another paragraph</p>',
  );
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  const frame = page.frameLocator('#probe iframe');
  await page.evaluate(() =>
    (
      window as unknown as { probe: { handle: { highlight(value: unknown[]): void } } }
    ).probe.handle.highlight([
      { id: 'one', selector: { exact: 'typography, jumping quickly', prefix: '', suffix: '' } },
    ]),
  );
  await expect
    .poll(() => frame.locator('html').evaluate(() => CSS.highlights.has('colab-comments')))
    .toBe(true);
  // The passage's box on the page, where the rule runs along the foot of the tint.
  const passage = async () => {
    const frameBox = (await page.locator('#probe iframe').boundingBox())!;
    const text = await frame.locator('#quote').evaluate((node) => {
      const range = document.createRange();
      range.selectNodeContents(node);
      const { left, top, width, height } = range.getBoundingClientRect();
      return { left, top, width, height };
    });
    return {
      x: frameBox.x + text.left,
      y: frameBox.y + text.top,
      width: text.width,
      height: text.height + 8,
    };
  };
  const clip = await passage();
  // Hover: the 2 px rule in the annotation rule colour, in one run across the passage.
  await page.mouse.move(clip.x + 20, clip.y + 10);
  await expect
    .poll(() => frame.locator('html').evaluate(() => CSS.highlights.has('colab-hover')))
    .toBe(true);
  const accent = tokens.browser.color['annotation-rule-selected'].light;
  const hovered = await ruleRow(page, clip, over(accent, 0.2, '#ffffff'));
  expect(hovered.rule).toBeGreaterThan(0.7);
  expect(hovered.gaps).toBeLessThan(0.01);
  // Selected: the 2 px rule in the accent, with the pointer away.
  await page.evaluate(() =>
    (
      window as unknown as { probe: { handle: { select(id: string | null): void } } }
    ).probe.handle.select('one'),
  );
  await page.mouse.move(clip.x + 20, clip.y + clip.height + 120);
  await expect
    .poll(() => frame.locator('html').evaluate(() => CSS.highlights.has('colab-selected')))
    .toBe(true);
  const selected = await ruleRow(page, clip, over(accent, 0.28, '#ffffff'));
  expect(selected.rule).toBeGreaterThan(0.7);
  expect(selected.gaps).toBeLessThan(0.01);
});

test('without the Highlight API the selected passage keeps the same look on its overlay marks', async ({
  page,
}) => {
  await page.goto('/');
  await mount(
    page,
    '<style>body{margin:24px;font:20px/1.6 sans-serif}</style><p>First passage here.</p><p>Second passage here.</p><script>window.Highlight=undefined;</script>',
  );
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  const frame = page.frameLocator('#probe iframe');
  const marks = () =>
    frame.locator('body').evaluate(() =>
      [...document.querySelectorAll<HTMLElement>('[data-colab-highlight] > div[data-thread]')].map(
        (mark) => ({
          thread: mark.dataset.thread,
          background: mark.style.background,
          border: mark.style.borderBottom,
        }),
      ),
    );
  await page.evaluate(() => {
    const probe = (
      window as unknown as {
        probe: { handle: { highlight(value: unknown[]): void; select(id: string | null): void } };
      }
    ).probe;
    probe.handle.highlight([
      { id: 'one', selector: { exact: 'First passage', prefix: '', suffix: '' } },
      { id: 'two', selector: { exact: 'Second passage', prefix: '', suffix: '' } },
    ]);
  });
  await expect.poll(async () => (await marks()).length).toBe(2);
  // The overlay's rule is a border, unbroken at descenders; its marks carry the same setting.
  expect(
    await readFrameStyle(frame, (body) => {
      const mark = body.ownerDocument.querySelector('[data-colab-highlight] > div[data-thread]');
      return mark?.isConnected ? getComputedStyle(mark).textDecorationSkipInk : undefined;
    }),
  ).toBe('none');
  const rest = {
    background: 'color-mix(in srgb,var(--tmt-ui-color-annotation-rule-selected) 14%,transparent)',
    border:
      '1px solid color-mix(in srgb,var(--tmt-ui-color-annotation-rule-selected) 45%,transparent)',
  };
  const selected = {
    background: 'color-mix(in srgb,var(--tmt-ui-color-annotation-rule-selected) 28%,transparent)',
    border: '2px solid var(--tmt-ui-color-annotation-rule-selected)',
  };
  expect(await marks()).toEqual([
    { thread: 'one', ...rest },
    { thread: 'two', ...rest },
  ]);
  await page.evaluate(() =>
    (
      window as unknown as { probe: { handle: { select(id: string | null): void } } }
    ).probe.handle.select('two'),
  );
  await expect.poll(marks).toEqual([
    { thread: 'one', ...rest },
    { thread: 'two', ...selected },
  ]);
  await page.evaluate(() =>
    (
      window as unknown as { probe: { handle: { select(id: string | null): void } } }
    ).probe.handle.select(null),
  );
  await expect.poll(marks).toEqual([
    { thread: 'one', ...rest },
    { thread: 'two', ...rest },
  ]);
});

type QuietHandle = {
  highlight(
    anchors: { id: string; selector: unknown; ordinal: number }[],
    draft?: unknown,
    threadCount?: number,
    quiet?: { id: string; selector: unknown },
  ): void;
  select(id: string | null): void;
  scrollAnchor(id: string): void;
};
const quietQuote = (exact: string) => ({ exact, prefix: '', suffix: '' });

test('a quiet thread draws only a dashed rule, reports its passage and scrolls to it, and is no marker, hover target or selection', async ({
  page,
}) => {
  await page.goto('/');
  await mount(
    page,
    '<style>body{margin:20px;position:relative}.space{height:1800px}</style><div class="space"></div><p id="quote">Resolved passage</p><p id="other">Open passage</p><div class="space"></div>',
  );
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  await page.evaluate(
    ([resolved, open]) =>
      (window as unknown as { probe: { handle: QuietHandle } }).probe.handle.highlight(
        [{ id: 'open', selector: open, ordinal: 1 }],
        undefined,
        1,
        {
          id: 'done',
          selector: resolved,
        },
      ),
    [quietQuote('Resolved passage'), quietQuote('Open passage')],
  );
  const frame = page.frameLocator('#probe iframe');
  // Both passages resolve; only the open thread is a marker.
  await expect(page.locator('#probe')).toHaveAttribute('data-resolved', '["open","done"]');
  await expect(frame.locator('[data-colab-thread]')).toHaveCount(1);
  expect(
    await frame
      .locator('html')
      .evaluate(() => [CSS.highlights.has('colab-quiet'), CSS.highlights.has('colab-comments')]),
  ).toEqual([true, true]);
  // It is not a selection: the page's selected look stays off, and the pointer over it draws nothing.
  await page.evaluate(() =>
    (window as unknown as { probe: { handle: QuietHandle } }).probe.handle.select('done'),
  );
  const box = (await frame.locator('#quote').boundingBox())!;
  await page.mouse.move(box.x + 10, box.y + 8);
  expect(
    await frame
      .locator('html')
      .evaluate(() => [CSS.highlights.has('colab-selected'), CSS.highlights.has('colab-hover')]),
  ).toEqual([false, false]);
  // The page scrolls to it like to any anchor.
  await page.evaluate(() =>
    (window as unknown as { probe: { handle: QuietHandle } }).probe.handle.scrollAnchor('done'),
  );
  await expect.poll(() => page.evaluate(() => window.scrollY)).toBeGreaterThan(1700);
  // A new request without it takes the rule off again.
  await page.evaluate(() =>
    (window as unknown as { probe: { handle: QuietHandle } }).probe.handle.highlight(
      [],
      undefined,
      0,
    ),
  );
  await expect
    .poll(() => frame.locator('html').evaluate(() => CSS.highlights.has('colab-quiet')))
    .toBe(false);
});

test('a quiet thread whose ID is an anchor, or whose quote does not resolve, is refused or drawn nowhere', async ({
  page,
}) => {
  await page.goto('/');
  await mount(page, '<p id="quote">Only passage</p>');
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  await page.evaluate(
    (quote) =>
      (window as unknown as { probe: { handle: QuietHandle } }).probe.handle.highlight(
        [{ id: 'one', selector: quote, ordinal: 1 }],
        undefined,
        1,
      ),
    quietQuote('Only passage'),
  );
  await expect(page.locator('#probe')).toHaveAttribute('data-resolved', '["one"]');
  // The same ID twice is refused as a whole: nothing changes.
  await page.evaluate(
    (quote) =>
      (window as unknown as { probe: { handle: QuietHandle } }).probe.handle.highlight(
        [{ id: 'one', selector: quote, ordinal: 1 }],
        undefined,
        1,
        {
          id: 'one',
          selector: quote,
        },
      ),
    quietQuote('Only passage'),
  );
  const frame = page.frameLocator('#probe iframe');
  expect(await frame.locator('html').evaluate(() => CSS.highlights.has('colab-quiet'))).toBe(false);
  // A quote the page no longer holds draws nothing and is not reported as resolved.
  await page.evaluate(() =>
    (window as unknown as { probe: { handle: QuietHandle } }).probe.handle.highlight(
      [],
      undefined,
      0,
      {
        id: 'gone',
        selector: { exact: 'A passage that is not here', prefix: '', suffix: '' },
      },
    ),
  );
  await expect(page.locator('#probe')).toHaveAttribute('data-resolved', '[]');
  expect(await frame.locator('html').evaluate(() => CSS.highlights.has('colab-quiet'))).toBe(false);
});

test('without the Highlight API a quiet thread is one dashed overlay rule and no marked thread', async ({
  page,
}) => {
  await page.goto('/');
  await mount(
    page,
    '<style>body{margin:24px;font:20px/1.6 sans-serif}</style><p>Resolved passage here.</p><script>window.Highlight=undefined;</script>',
  );
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  await page.evaluate(
    (quote) =>
      (window as unknown as { probe: { handle: QuietHandle } }).probe.handle.highlight(
        [],
        undefined,
        0,
        { id: 'done', selector: quote },
      ),
    quietQuote('Resolved passage'),
  );
  const frame = page.frameLocator('#probe iframe');
  await expect(page.locator('#probe')).toHaveAttribute('data-resolved', '["done"]');
  const marks = () =>
    frame.locator('body').evaluate(() =>
      [...document.querySelectorAll<HTMLElement>('[data-colab-highlight] > div')].map((mark) => ({
        thread: mark.dataset.thread,
        background: mark.style.background,
        border: mark.style.borderBottom,
      })),
    );
  await expect.poll(async () => (await marks()).length).toBeGreaterThan(0);
  for (const mark of await marks())
    expect(mark).toEqual({
      thread: undefined,
      background: '',
      border:
        '1px dashed color-mix(in srgb,var(--tmt-ui-color-annotation-rule-selected) 45%,transparent)',
    });
});

for (const layout of [undefined, 'column'] as const)
  for (const width of [1440, 390])
    test(`range-end markers stand in the lane of a ${layout ?? 'frameless'} page, never on text, and the first thread moves no text at ${width}px`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 844 });
      await page.goto('/');
      // One line per paragraph, so every marker has a line of its own except the two threads on the third.
      await mount(
        page,
        '<style>body{margin:0}p{font:16px/32px system-ui;margin:0 0 0 24px}</style>' +
          '<p>Alpha beta gamma delta epsilon zeta eta theta iota kappa lambda mu nu xi omicron pi rho sigma tau upsilon phi chi psi omega and then some words that wrap to a second line of the first paragraph</p>' +
          '<p>Second paragraph with a passage that ends before the line does and then runs on</p>' +
          '<p>Third paragraph holds two threads on its one line</p>' +
          '<p>Fourth paragraph holds the last thread, ending mid-line and running on to the very edge</p>',
        layout,
      );
      await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
      const frame = page.frameLocator('#probe iframe');
      const textRects = () =>
        frame.locator('body').evaluate((body) => {
          const doc = body.ownerDocument;
          const walker = doc.createTreeWalker(body, NodeFilter.SHOW_TEXT);
          const rects: number[][] = [];
          for (let node = walker.nextNode(); node; node = walker.nextNode()) {
            const parent = node.parentElement;
            if (!parent || parent.closest('[data-colab-markers], style, script')) continue;
            const range = doc.createRange();
            range.selectNodeContents(node);
            for (const rect of range.getClientRects())
              if (rect.width && rect.height)
                rects.push([rect.left, rect.top, rect.right, rect.bottom]);
          }
          return rects;
        });
      // The lane is part of the frame from its first paint: there is no thread yet.
      expect(
        await frame.locator('html').evaluate((node) => getComputedStyle(node).paddingRight),
      ).toBe('28px');
      const before = await textRects();
      const passages = [
        'Alpha beta',
        'Second paragraph with a passage',
        'holds two threads',
        'two threads on its one line',
        'ending mid-line',
      ];
      await page.evaluate((passages) => {
        (
          window as unknown as { probe: { handle: { highlight(value: unknown[]): void } } }
        ).probe.handle.highlight(
          passages.map((exact, index) => ({
            id: `t${index}`,
            selector: { exact, prefix: '', suffix: '' },
          })),
        );
      }, passages);
      const markers = frame.locator('[data-colab-thread], [data-colab-group]');
      await expect(markers).toHaveCount(4);
      await expect(markers).toHaveText(['1', '2', '+2', '5']);
      // One synchronous snapshot: markers are replaced when the renderer re-places them.
      const snapshot = await frame.locator('body').evaluate((body) => {
        const doc = body.ownerDocument;
        const text: number[][] = [];
        const walker = doc.createTreeWalker(body, NodeFilter.SHOW_TEXT);
        for (let node = walker.nextNode(); node; node = walker.nextNode()) {
          const parent = node.parentElement;
          if (!parent || parent.closest('[data-colab-markers], style, script')) continue;
          const range = doc.createRange();
          range.selectNodeContents(node);
          for (const rect of range.getClientRects())
            if (rect.width && rect.height)
              text.push([rect.left, rect.top, rect.right, rect.bottom]);
        }
        return {
          text,
          viewport: doc.documentElement.clientWidth,
          blockRight: doc.querySelector('p')!.getBoundingClientRect().right,
          placed: [...doc.querySelectorAll('[data-colab-thread], [data-colab-group]')].map(
            (node) => {
              const box = node.getBoundingClientRect();
              const style = getComputedStyle(node);
              return {
                x: box.x,
                y: box.y,
                width: box.width,
                height: box.height,
                group: node.hasAttribute('data-colab-group'),
                padding: style.paddingTop,
                border: style.borderTopWidth,
                clip: style.backgroundClip,
                background: style.backgroundColor,
              };
            },
          ),
        };
      });
      const { blockRight, placed, text, viewport } = snapshot;
      expect(text.length).toBeGreaterThan(3);
      for (const marker of placed) {
        // A number is a 16 px circle in a 24 px target; a `+n` is a pill, 16 px tall and at least 16 px
        // wide with 4 px inside each end, in the same 24 px target.
        if (marker.group) {
          expect(marker).toMatchObject({
            height: 24,
            padding: '0px',
            border: '4px',
            clip: 'padding-box',
          });
          expect(marker.width).toBeGreaterThanOrEqual(24);
        } else {
          expect(marker).toMatchObject({
            width: 24,
            height: 24,
            padding: '4px',
            clip: 'content-box',
          });
        }
        expect(marker.background).not.toBe('rgba(0, 0, 0, 0)');
        if (layout) {
          // A framed page stands its markers right after the end of the reading column, close to the
          // passage they belong to.
          expect(marker.x - blockRight).toBeGreaterThanOrEqual(4);
          expect(marker.x - blockRight).toBeLessThanOrEqual(32);
        } else if (marker.group) {
          // A page that is not framed spans the frame: its lane is the frame's edge, and a pill stays inside.
          expect(marker.x + marker.width).toBeCloseTo(viewport - 2, 0);
        } else {
          // The 28 px lane at the right edge, the 24 px target centred in it.
          expect(marker.x).toBe(viewport - 26);
        }
      }
      for (let first = 0; first < placed.length; first++)
        for (let second = first + 1; second < placed.length; second++) {
          const a = placed[first]!;
          const b = placed[second]!;
          expect(
            a.y + a.height + 4 <= b.y || b.y + b.height + 4 <= a.y,
            `markers ${first} and ${second} stand closer than 4 px`,
          ).toBe(true);
        }
      // Ben's rule: no element over text, whatever the width.
      for (const [index, marker] of placed.entries())
        for (const [left, top, right, bottom] of text)
          expect(
            marker.x < right &&
              marker.x + marker.width > left &&
              marker.y < bottom &&
              marker.y + marker.height > top,
            `marker ${index} covers text at ${[left, top, right, bottom]}`,
          ).toBe(false);
      // The first thread moved no text.
      expect(await textRects()).toEqual(before);
      // A single marker opens its thread; the `+n` marker opens the thread list and no thread.
      await markers.filter({ hasText: /^2$/ }).click();
      await expect(page.locator('#probe')).toHaveAttribute('data-opened', 't1');
      await markers.filter({ hasText: /^\+2$/ }).click();
      await expect(page.locator('#probe')).toHaveAttribute('data-list-opened', '1');
      await expect(page.locator('#probe')).toHaveAttribute('data-opened', 't1');
    });

test('cosmetic key notifications admit only the current render and closed Escape/@ set', async ({
  page,
}) => {
  await page.goto('/');
  const snapshot = await mount(page, '<p id="quote" tabindex="0">Quote</p><input id="edit">');
  const probe = page.locator('#probe');
  await expect(probe).toHaveAttribute('data-state', 'ready');
  const frame = page.frames().find((frame) => frame.url().endsWith('/renderer.html'))!;
  const send = (value: unknown) => frame.evaluate((value) => parent.postMessage(value, '*'), value);
  for (const value of [
    { type: 'colab.render.key', renderId: snapshot.renderId, key: 'Enter' },
    { type: 'colab.render.key', renderId: 'old', key: 'Escape' },
    { type: 'colab.render.key', renderId: snapshot.renderId, key: 'Escape', extra: true },
  ])
    await send(value);
  // A later admitted message is an ordering fence for the preceding refusals.
  await send({ type: 'colab.render.key', renderId: snapshot.renderId, key: '@' });
  await expect(probe).toHaveAttribute('data-keys', '["@"]');
  await frame.locator('#quote').focus();
  for (const key of ['Shift+Escape', 'Alt+Escape', 'Control+Escape', 'Meta+Escape'])
    await page.keyboard.press(key);
  await page.keyboard.down('Escape');
  await page.keyboard.down('Escape');
  await page.keyboard.up('Escape');
  await expect(probe).toHaveAttribute('data-keys', '["@","Escape"]');
  await frame.locator('#edit').focus();
  await page.keyboard.press('Escape');
  await page.keyboard.press('@');
  const client = await page.context().newCDPSession(page);
  await frame.locator('#quote').focus();
  await client.send('Input.dispatchKeyEvent', {
    type: 'rawKeyDown',
    key: 'Escape',
    code: 'Escape',
    windowsVirtualKeyCode: 229,
  });
  await client.send('Input.dispatchKeyEvent', {
    type: 'keyUp',
    key: 'Escape',
    code: 'Escape',
    windowsVirtualKeyCode: 229,
  });
  await client.detach();
  await page.keyboard.press('@');
  await expect(probe).toHaveAttribute('data-keys', '["@","Escape","@"]');
});

test('reading headings resolve only requested IDs and jumps only highlight without opening a thread', async ({
  page,
}) => {
  const id = '10000000-0000-4000-8000-000000000401';
  await page.goto('/');
  await mount(
    page,
    `<tmt-read data-id="${id}" data-agent="Agent 1" data-why="Read this"><h2 data-title>Hosting</h2><p>The passage.</p></tmt-read>`,
  );
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  await page.evaluate((id) => {
    const w = window as unknown as {
      probe: { handle: Awaited<ReturnType<typeof import('../src/renderer.js').mountRenderer>> };
    };
    w.probe.handle.questions([], [], [], [], [{ id, title: 'Hosting', closed: false }]);
  }, id);
  await expect.poll(() => page.locator('#probe').getAttribute('data-readings')).toContain(id);
  const readings = JSON.parse((await page.locator('#probe').getAttribute('data-readings'))!);
  expect(readings).toEqual([
    { id, selector: expect.objectContaining({ exact: 'Hosting' }), threads: [] },
  ]);
  await page.evaluate((id) => {
    const w = window as unknown as {
      probe: { handle: Awaited<ReturnType<typeof import('../src/renderer.js').mountRenderer>> };
    };
    w.probe.handle.scrollReading(id);
  }, id);
  const frame = page.frameLocator('#probe iframe');
  await expect
    .poll(() => frame.locator('body').evaluate(() => CSS.highlights.has('colab-reading')))
    .toBe(true);
  await expect(page.locator('#probe')).not.toHaveAttribute('data-opened');
});

test('reveal scrolls to the one element with an exact id and reports none or several', async ({
  page,
}) => {
  await page.goto('/');
  await mount(
    page,
    `<h1>Top</h1><div style="height:3000px">spacer</div><section id="decisions"><h2>Decisions</h2></section><p id="dup">a</p><p id="dup">b</p><div style="height:3000px">end</div>`,
  );
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  const reveal = (id: string) =>
    page.evaluate((id) => {
      const w = window as unknown as {
        probe: { handle: { reveal(id: string): Promise<boolean> } };
      };
      return w.probe.handle.reveal(id);
    }, id);
  expect(await reveal('decisions')).toBe(true);
  await expect.poll(() => page.evaluate(() => window.scrollY)).toBeGreaterThan(2500);
  const scrolled = await page.evaluate(() => window.scrollY);
  // Several matches, no match and an id outside the anchor grammar are all "not found", and
  // none of them moves the page.
  expect(await reveal('dup')).toBe(false);
  expect(await reveal('absent')).toBe(false);
  expect(await reveal('has space')).toBe(false);
  expect(await reveal('-leading')).toBe(false);
  expect(await page.evaluate(() => window.scrollY)).toBe(scrolled);
});

const frameHeight = (page: Page) =>
  page.locator('#probe iframe').evaluate((node) => node.clientHeight);

/** The target sits in the last screen of the page, so the host can never scroll all the way to it
 * (the page ends below it), and a spacer after it grows once, `delay` ms after the document loads. */
async function revealNearTheEnd(page: Page, delay: number) {
  await page.goto('/');
  await mount(
    page,
    `<style>@keyframes late{to{height:6000px}}.late{height:0;animation:late 10ms ${delay}ms forwards}</style><h1>Top</h1><div style="height:3000px">spacer</div><section id="decisions"><h2>Decisions</h2></section><p>tail</p><div class="late"></div>`,
  );
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  // The frame has its first height, the spacer before the target included.
  await expect.poll(() => frameHeight(page)).toBeGreaterThan(3000);
  // Nothing below the frame: the page ends with it.
  await page.evaluate(() => {
    for (const node of document.querySelectorAll('body > :not(#probe)'))
      (node as HTMLElement).style.display = 'none';
  });
  const found = await page.evaluate(() => {
    const w = window as unknown as {
      probe: { handle: { reveal(id: string): Promise<boolean> } };
    };
    return w.probe.handle.reveal('decisions');
  });
  expect(found).toBe(true);
  await expect.poll(() => page.evaluate(() => window.scrollY)).toBeGreaterThan(2500);
  return page.evaluate(() => window.scrollY);
}

test('a reveal finishes its scroll when the frame grows soon after it', async ({ page }) => {
  const reached = await revealNearTheEnd(page, 1200);
  await expect.poll(() => frameHeight(page)).toBeGreaterThan(8000);
  await expect.poll(() => page.evaluate(() => window.scrollY)).toBeGreaterThan(reached + 100);
});

test('a frame growing long after a reveal does not pull the reader back to it', async ({
  page,
}) => {
  const reached = await revealNearTheEnd(page, 3500);
  await expect.poll(() => frameHeight(page)).toBeGreaterThan(8000);
  expect(await page.evaluate(() => window.scrollY)).toBe(reached);
});

test('a reader who scrolled after a reveal is not pulled back when the frame grows', async ({
  page,
}) => {
  const reached = await revealNearTheEnd(page, 1200);
  await page.evaluate(() => window.scrollBy(0, -500));
  await expect.poll(() => frameHeight(page)).toBeGreaterThan(8000);
  expect(await page.evaluate(() => window.scrollY)).toBe(reached - 500);
});

for (const admitted of [false, true])
  test(`an ${admitted ? 'admitted' : 'unadmitted'} reading tag cannot steal an existing question slot`, async ({
    page,
  }) => {
    const id = '10000000-0000-4000-8000-000000000401';
    await page.goto('/');
    await mount(
      page,
      `<tmt-question data-id="${id}" data-kind="short"><p data-question>Question</p></tmt-question><tmt-read data-id="${id}" data-agent="Agent 1" data-why="Read this"><h2 data-title>Reading</h2></tmt-read>`,
    );
    await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
    await page.evaluate(
      ({ id, admitted }) => {
        const w = window as unknown as {
          probe: { handle: Awaited<ReturnType<typeof import('../src/renderer.js').mountRenderer>> };
        };
        w.probe.handle.questions(
          [],
          [],
          [],
          [],
          admitted ? [{ id, title: 'Reading', closed: false }] : [],
        );
        w.probe.handle.slots([{ id, height: 20 }]);
      },
      { id, admitted },
    );
    await expect.poll(() => page.locator('#probe').getAttribute('data-slots')).toContain(id);
    expect(JSON.parse((await page.locator('#probe').getAttribute('data-slots'))!)).toHaveLength(1);
  });

test('the first slot report matches the final spacers in reverse document order', async ({
  page,
}) => {
  const question = '80000000-0000-4000-8000-000000000091';
  const review = '80000000-0000-4000-8000-000000000093';
  await page.goto('/');
  await mount(
    page,
    `<tmt-question data-id="${question}" data-kind="short"><p data-question>Which heading?</p></tmt-question>
     <tmt-review data-id="${review}"><h2 data-title>Review</h2><p>Review body</p></tmt-review>`,
    'column',
  );
  const probe = page.locator('#probe');
  await expect(probe).toHaveAttribute('data-state', 'ready');
  await page.evaluate(
    ({ question, review }) => {
      const w = window as unknown as {
        probe: { handle: Awaited<ReturnType<typeof import('../src/renderer.js').mountRenderer>> };
      };
      // The review layer requests its band before the question layer moves it down.
      w.probe.handle.slots([
        { id: review, height: 84 },
        { id: question, height: 245 },
      ]);
    },
    { question, review },
  );
  await expect(probe).toHaveAttribute('data-first-slots', /.+/);
  const first = JSON.parse((await probe.getAttribute('data-first-slots'))!);
  const spacers = page.frameLocator('#probe iframe').locator('[data-colab-block-slot]');
  await expect(spacers).toHaveCount(2);
  const [questionTop, reviewTop] = await spacers.evaluateAll((nodes) =>
    nodes.map((node) => node.getBoundingClientRect().top + scrollY),
  );
  expect(first).toEqual([
    { id: review, top: reviewTop },
    { id: question, top: questionTop },
  ]);
});

test('all slot kinds including before-answer hide under closed and nested details', async ({
  page,
}) => {
  await page.goto('/');
  const id = (n: number) => `80000000-0000-4000-8000-${String(n).padStart(12, '0')}`;
  const question = id(91),
    group = id(92),
    review = id(93),
    reading = id(95);
  await mount(
    page,
    `<details id="outer"><summary>Review decisions</summary><details id="inner" open><summary>Section details</summary><tmt-questions data-id="${group}"><p data-title>Questions</p><tmt-question data-id="${question}" data-kind="short"><p data-question>Which heading?</p></tmt-question></tmt-questions><tmt-review data-id="${review}"><h2 data-title>Review</h2><p>Review body</p></tmt-review><tmt-read data-id="${reading}"><h2 data-title>Read</h2><p>Reading body</p></tmt-read></details></details>`,
  );
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  await page.evaluate(
    ({ question, group, review, reading }) => {
      const w = window as unknown as {
        probe: {
          handle: Pick<
            Awaited<ReturnType<typeof import('../src/renderer.js').mountRenderer>>,
            'questions' | 'slots'
          >;
        };
      };
      w.probe.handle.questions(
        [{ id: question, title: 'Which heading?' }],
        [],
        [{ id: group, title: 'Questions', questions: [question], active: question }],
        [{ id: review, title: 'Review', closed: false }],
        [{ id: reading, title: 'Read', closed: false }],
      );
      w.probe.handle.slots([
        { id: group, height: 40, before: 12 },
        { id: review, height: 40 },
        { id: reading, height: 40 },
      ]);
    },
    { question, group, review, reading },
  );
  const slots = () =>
    page
      .locator('#probe')
      .evaluate((node) => JSON.parse((node as HTMLElement).dataset.slots ?? '[]'));
  const hidden = [group, review, reading].map((id) => ({ id, top: 0, hidden: true }));
  await expect.poll(slots).toEqual(hidden);
  const frame = page.frameLocator('#probe iframe');
  await frame.locator('#outer > summary').click();
  await expect
    .poll(async () => {
      const values = await slots();
      return (
        values.length === 3 &&
        values.every((s: { top: number; hidden?: boolean }) => !s.hidden && s.top > 0) &&
        values[0].beforeTop !== undefined &&
        values[0].width > 0
      );
    })
    .toBe(true);
  await frame.locator('#inner > summary').click();
  await expect.poll(slots).toEqual(hidden);
  await frame.locator('#outer > summary').click();
  await frame.locator('#outer > summary').click();
  await expect.poll(slots).toEqual(hidden);
  await frame.locator('#inner > summary').click();
  await expect
    .poll(async () => {
      const current = await slots();
      return current.length === 3 && current.every((s: { hidden?: boolean }) => !s.hidden);
    })
    .toBe(true);
});

test('unsent first comments paint waiting and danger without thread targets or feedback', async ({
  page,
}) => {
  await page.goto('/');
  await mount(page, '<p id="quote">Waiting passage. Failed passage. Recorded passage.</p>');
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  await page.evaluate(() => {
    const handle = (
      window as unknown as { probe: { handle: { highlight(...args: unknown[]): void } } }
    ).probe.handle;
    const selector = (exact: string) => ({ exact, prefix: '', suffix: '' });
    handle.highlight(
      [{ id: 'recorded', selector: selector('Recorded passage.'), ordinal: 1 }],
      undefined,
      1,
      undefined,
      [
        { selector: selector('Waiting passage.'), state: 'sending' },
        { selector: selector('Failed passage.'), state: 'failed' },
      ],
    );
  });
  const frame = page.frameLocator('#probe iframe');
  await expect
    .poll(() =>
      frame.locator('body').evaluate(() => ({
        sending: CSS.highlights.get('colab-unsent-sending')?.size ?? 0,
        failed: CSS.highlights.get('colab-unsent-failed')?.size ?? 0,
      })),
    )
    .toEqual({ sending: 1, failed: 1 });
  await expect(page.locator('#probe')).toHaveAttribute('data-resolved', '["recorded"]');
  await expect(frame.locator('[data-colab-thread]')).toHaveCount(1);
  await expect(frame.locator('[data-colab-thread]')).toHaveAttribute(
    'data-colab-thread',
    'recorded',
  );
  await expect(frame.locator('#quote')).toHaveText(
    'Waiting passage. Failed passage. Recorded passage.',
  );
  const colors = await frame.locator('body').evaluate((node) => {
    const style = getComputedStyle(node);
    const sending = getComputedStyle(node, '::highlight(colab-unsent-sending)');
    const failed = getComputedStyle(node, '::highlight(colab-unsent-failed)');
    const resolve = (value: string) => {
      const el = document.createElement('span');
      el.style.color = value;
      node.append(el);
      const color = getComputedStyle(el).color;
      el.remove();
      return color;
    };
    return {
      sending: sending.textDecorationColor,
      waiting: resolve(style.getPropertyValue('--tmt-ui-color-waiting')),
      failed: failed.textDecorationColor,
      danger: resolve(style.getPropertyValue('--tmt-ui-color-blocked')),
      dangerToken: style.getPropertyValue('--tmt-ui-color-blocked').trim(),
      waitingToken: style.getPropertyValue('--tmt-ui-color-waiting').trim(),
      sendingLine: sending.textDecorationLine,
      failedLine: failed.textDecorationLine,
    };
  });
  expect(colors.waitingToken).not.toBe('');
  expect(colors.dangerToken).not.toBe('');
  expect(colors.sending).toBe(colors.waiting);
  expect(colors.failed).toBe(colors.danger);
  expect(colors.sendingLine).toBe('underline');
  expect(colors.failedLine).toBe('underline');
  await page.evaluate(() =>
    (
      window as unknown as { probe: { handle: { highlight(...args: unknown[]): void } } }
    ).probe.handle.highlight([], undefined, 0, undefined, []),
  );
  await expect
    .poll(() =>
      frame.locator('body').evaluate(() => ({
        sending: CSS.highlights.get('colab-unsent-sending')?.size ?? 0,
        failed: CSS.highlights.get('colab-unsent-failed')?.size ?? 0,
      })),
    )
    .toEqual({ sending: 0, failed: 0 });
  await expect(frame.locator('[data-colab-thread]')).toHaveCount(0);
});

test('the bound frame rejects malformed unsent batches and the shared byte overflow without feedback', async ({
  page,
}) => {
  await page.goto('/');
  const id = 'unsent-protocol';
  const renderId = await bindPort(page, id, '<p>Only this quote</p>');
  await page.evaluate((id) => {
    const bound = (window as unknown as PortWindow)[`port_${id}`]!;
    const requests: string[] = [];
    Object.assign(window, { unsentResponses: requests });
    bound.port.addEventListener('message', (event) => {
      if (event.data?.type === 'colab.render.anchors') requests.push(event.data.requestId);
    });
  }, id);
  const item = { selector: { exact: 'Only this quote', prefix: '', suffix: '' }, state: 'sending' };
  const message = (requestId: string, unsent: unknown) => ({
    type: 'colab.render.highlight',
    renderId,
    requestId,
    anchors: [],
    threadCount: 0,
    draft: null,
    quiet: null,
    unsent,
  });
  const positive = '00000000-0000-4000-8000-0000000000c1';
  await requestHighlight(
    page,
    id,
    renderId,
    positive,
    [],
    Array.from({ length: 64 }, () => item),
  );
  const frame = page.frameLocator(`#${id}`);
  await expect
    .poll(() =>
      frame.locator('body').evaluate(() => CSS.highlights.get('colab-unsent-sending')?.size),
    )
    .toBe(64);
  const invalid = [
    undefined,
    null,
    {},
    [null],
    Array.from({ length: 65 }, () => item),
    [{ ...item, state: 'unknown' }],
    [{ ...item, label: 'Comment body must not enter' }],
    [{ ...item, selector: { ...item.selector, extra: true } }],
    [{ ...item, selector: { ...item.selector, exact: '' } }],
    [{ ...item, selector: { ...item.selector, suffix: 'x'.repeat(33) } }],
    Array.from({ length: 17 }, () => ({
      ...item,
      selector: { ...item.selector, exact: 'x'.repeat(16 * 1024) },
    })),
  ];
  for (const [index, unsent] of invalid.entries())
    await sendToFrame(
      page,
      id,
      message(`00000000-0000-4000-8000-${String(index).padStart(12, '0')}`, unsent),
    );
  await sendToFrame(page, id, {
    ...message('00000000-0000-4000-8000-0000000000c2', [item]),
    extra: true,
  });
  await sendToFrame(page, id, {
    ...message('00000000-0000-4000-8000-0000000000c3', [item]),
    renderId: 'stale',
  });
  const barrier = '00000000-0000-4000-8000-0000000000c4';
  await requestHighlight(page, id, renderId, barrier, []);
  expect(
    await page.evaluate(() => (window as unknown as { unsentResponses: string[] }).unsentResponses),
  ).toEqual([positive, barrier]);
  await expect(frame.locator('[data-colab-thread]')).toHaveCount(0);
  expect(await selectedPassages(page, id)).toBeNull();
});

test('unsent fallback underlines are inert, preserve layout and detach on source changes', async ({
  page,
}) => {
  await page.goto('/');
  await mount(page, '<p id="quote">Only this unsent quote</p><p>same same</p>');
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  const frame = page.frameLocator('#probe iframe');
  const before = await frame.locator('#quote').boundingBox();
  await frame
    .locator('body')
    .evaluate(() => Object.defineProperty(window, 'Highlight', { value: undefined }));
  await page.evaluate(() => {
    const handle = (
      window as unknown as { probe: { handle: { highlight(...args: unknown[]): void } } }
    ).probe.handle;
    handle.highlight([], undefined, 0, undefined, [
      { selector: { exact: 'Only this unsent quote', prefix: '', suffix: '' }, state: 'failed' },
      { selector: { exact: 'same', prefix: '', suffix: '' }, state: 'sending' },
      { selector: { exact: 'missing', prefix: '', suffix: '' }, state: 'sending' },
    ]);
  });
  const mark = frame.locator('[data-colab-unsent="failed"]');
  await expect(mark).toHaveCount(1);
  await expect(frame.locator('[data-colab-unsent="sending"]')).toHaveCount(0);
  await expect(mark).toHaveCSS('pointer-events', 'none');
  await expect(mark).toHaveCSS('border-bottom-color', rgb(tokens.browser.color.blocked.light));
  expect(await frame.locator('#quote').boundingBox()).toEqual(before);
  await expect(frame.locator('[data-colab-thread]')).toHaveCount(0);
  await expect(page.locator('#probe')).toHaveAttribute('data-resolved', '[]');
  await frame.locator('#quote').hover();
  await frame.locator('#quote').click();
  await expect(frame.locator('[data-colab-thread-outline]')).toHaveCount(0);
  await expect(page.locator('#probe')).not.toHaveAttribute('data-opened');
  await frame.locator('#quote').evaluate((node) => {
    node.textContent = 'Changed quote';
  });
  await expect(mark).toHaveCount(0);
});

test('the parent rebuilds unsent selector/state objects and clears paint when the shared envelope overflows', async ({
  page,
}) => {
  await page.goto('/');
  await page.evaluate(() => {
    const Original = MessageChannel;
    Object.assign(window, {
      MessageChannel: class extends Original {
        constructor() {
          super();
          const post = this.port1.postMessage.bind(this.port1);
          this.port1.postMessage = (message: unknown) => {
            if ((message as { type?: string })?.type === 'colab.render.highlight')
              Object.assign(window, { lastHighlight: message });
            post(message);
          };
        }
      },
    });
  });
  await mount(page, '<p>Paint only</p>');
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  const outbound = await page.evaluate(() => {
    const w = window as unknown as {
      probe: { handle: { highlight(...args: unknown[]): void } };
      lastHighlight: unknown;
    };
    w.probe.handle.highlight([], undefined, 0, undefined, [
      {
        selector: { exact: 'Paint only', prefix: '', suffix: '' },
        state: 'sending',
        comment: 'PRIVATE BODY',
        label: 'PRIVATE LABEL',
        id: 'PRIVATE KEY',
      },
    ]);
    return w.lastHighlight;
  });
  expect(outbound).toMatchObject({
    anchors: [],
    draft: null,
    quiet: null,
    threadCount: 0,
    unsent: [{ selector: { exact: 'Paint only', prefix: '', suffix: '' }, state: 'sending' }],
  });
  expect(Object.keys(outbound as object).sort()).toEqual([
    'anchors',
    'draft',
    'quiet',
    'renderId',
    'requestId',
    'threadCount',
    'type',
    'unsent',
  ]);
  expect(JSON.stringify(outbound)).not.toContain('PRIVATE');
  const frame = page.frameLocator('#probe iframe');
  await expect
    .poll(() =>
      frame.locator('body').evaluate(() => CSS.highlights.get('colab-unsent-sending')?.size ?? 0),
    )
    .toBe(1);
  await page.evaluate(() => {
    const w = window as unknown as {
      probe: { handle: { highlight(...args: unknown[]): void } };
      lastHighlight: { unsent: unknown[] };
    };
    w.probe.handle.highlight(
      [],
      undefined,
      0,
      undefined,
      Array.from({ length: 17 }, () => ({
        selector: { exact: 'x'.repeat(16 * 1024), prefix: '', suffix: '' },
        state: 'sending',
      })),
    );
  });
  expect(
    await page.evaluate(
      () => (window as unknown as { lastHighlight: { unsent: unknown[] } }).lastHighlight.unsent,
    ),
  ).toEqual([]);
  await expect
    .poll(() =>
      frame.locator('body').evaluate(() => CSS.highlights.get('colab-unsent-sending')?.size ?? 0),
    )
    .toBe(0);
});
