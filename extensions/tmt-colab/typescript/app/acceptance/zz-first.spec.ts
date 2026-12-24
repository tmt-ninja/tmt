// @ts-nocheck: temporary reproduction of #9095 for #9123, never merge.
import { mkdirSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { DatabaseSync } from 'node:sqlite';
import { expect, test } from '@playwright/test';
import { pairBrowser, startDoor } from './harness/browser.js';
import { freePort, run } from './harness/ask.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

// The time from the address to the first paint and to the content, on a page of blocks, a plain
// HTML page, an HTML page that names the built-in system, and a page of one mockup.
test.afterEach(disposeActiveWorlds);
const out = process.env.SPEED_DIR!;
const ROUNDS = Number(process.env.ROUNDS);
const CPU = Number(process.env.CPU);
const at = (values, part) => {
  const sorted = [...values].sort((a, b) => a - b);
  return Math.round(sorted[Math.max(0, Math.ceil(sorted.length * part) - 1)]);
};
test('first load', async () => {
  test.setTimeout(40 * 60_000);
  mkdirSync(out, { recursive: true });
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'first-load');
    const cli = (args) => JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const text = 'A paragraph of the page, long enough to fill a line or two of it. '.repeat(4);
    const pages = {};
    pages.Blocks = cli(['page', 'create', '--title', 'Blocks', '--no-open']);
    for (let n = 0; n < 30; n++)
      cli(['block', 'insert', pages.Blocks.pageId, '--type', 'paragraph', '--text', `${n === 0 ? 'Measured. ' : ''}${text}`]);
    pages.Mockup = cli(['page', 'create', '--title', 'Mockup', '--no-open']);
    cli(['block', 'insert', pages.Mockup.pageId, '--type', 'mockup', '--props', JSON.stringify({ preset: '390', theme: 'light', markup: '<div data-tmt-ds-scope style="width:390px;height:640px"><tmt-ui-button>Measured.</tmt-ui-button></div>' })]);
    const html = (name, source) => {
      const file = join(world.root, `${name}.html`);
      writeFileSync(file, source);
      pages[name] = cli(['page', 'create', '--title', name, '--html', '--reason', 'A measurement of an HTML page', '--file', file, '--no-open']);
    };
    html('HTML', `<h1>Measured.</h1>${`<p>${text}</p>`.repeat(30)}`);
    html('System', `<meta name="tmt-ds" content="tmt-gui"><tmt-ui-button>Measured.</tmt-ui-button>${`<p>${text}</p>`.repeat(30)}`);
    const mode = process.env.MODE;
    if (mode === 'plain') for (const key of ['System','Blocks','Mockup']) delete pages[key];
    const budget = () => {
      const db = new DatabaseSync(join(world.dataRoot, 'remote', 'remote.db'), {readOnly:true});
      try {
        return db.prepare("SELECT used, ? - started_ms AS ageMs FROM budgets WHERE kind='call'").all(Date.now());
      } finally { db.close(); }
    };
    let opens = 0;
    // Round 0 warms the serve up and is not counted.
    for (let round = 0; round <= (mode === 'plain' ? 19 : ROUNDS); round++)
      for (const [name, made] of Object.entries(pages))
        for (const cache of ['empty', 'full']) {
          const page = await browser.context.newPage();
          await page.setViewportSize({ width: 1440, height: 900 });
          const cdp = await browser.context.newCDPSession(page);
          if (mode === 'original' && cache === 'empty') await cdp.send('Network.clearBrowserCache');
          await cdp.send('Emulation.setCPUThrottlingRate', { rate: CPU });
          await page.addInitScript(() => {
            // A timer, not a frame callback: a frame below the fold gets no frame callbacks.
            const timer = setInterval(() => {
              if (!(document.body?.innerText ?? '').includes('Measured.')) return;
              window.measured = performance.timeOrigin + performance.now();
              clearInterval(timer);
            }, 4);
            window.shift = 0;
            new PerformanceObserver((list) => list.getEntries().forEach((e) => { if (!e.hadRecentInput) window.shift += e.value; })).observe({ type: 'layout-shift', buffered: true });
          });
          const errors = [], pending = new Map();
          const kind = req => ['append','subscribe','ack','renderer.html'].find(x => new URL(req.url()).pathname.endsWith('/'+x)) ?? req.resourceType();
          page.on('request', req => pending.set(req,kind(req)));
          page.on('requestfinished', req => pending.delete(req));
          page.on('requestfailed', req => {pending.delete(req); errors.push([kind(req),'failed'])});
          const calls = [];
          page.on('response', res => {
            const req = res.request();
            if (kind(req) === 'append') {
              const operation = req.postDataJSON()?.operation;
              const op = ['session.open','capabilities','status','describe','extensions.list','members.list','settings.get'].includes(operation) ? operation : 'other';
              calls.push([op,res.status()]);
              if (res.status() >= 400) console.log(JSON.stringify({label,op,status:res.status(),atRefusal:budget()}));
            }
            if(res.status() >= 400) errors.push([kind(req), res.status()]);
          });
          page.on('pageerror', e => errors.push(['exception', ['TypeError','SyntaxError','RangeError'].includes(e.name)?e.name:'other']));
          const label = {mode, opens: ++opens, round, name, cache: mode === 'original' ? cache : 'retained'};
          const inspect = async () => console.log(JSON.stringify({...label,errors:errors.slice(-12),pending:[...pending.values()].slice(-10),frames:await Promise.all(page.frames().map(f=>f.evaluate(()=>{
            const b = document.querySelector('tmt-ui-button'), rect = b?.getBoundingClientRect();
            const t = document.body?.innerText ?? '';
            return {ready:document.readyState, measured:!!window.measured, text:t.includes('Measured.'), paragraphs:document.querySelectorAll('p').length,button:!!b,visible:!!(rect?.width && rect.height && b.checkVisibility({visibilityProperty:true,opacityProperty:true})),bound:!!document.querySelector('iframe[data-render-id]'),alerts:document.querySelectorAll('[role="alert"]').length,markers:['Opening','Live','Stopped','Reconnecting','failed','unavailable','Code:','limit'].filter(m=>t.includes(m))};
          }).catch(()=>({gone:true}))))}));
          const before = budget();
          await page.goto(new URL(made.path, door.origin).href);
          let content = 0;
          try { await expect.poll(async () => {
            for (const frame of page.frames()) content ||= await frame.evaluate(() => window.measured ?? 0).catch(() => 0);
            return content;
          }, { timeout: 30_000, intervals: [50], message: `${name}, ${cache}, round ${round}` }).toBeGreaterThan(0);
          } catch (error) {
            await inspect();
            const alert = page.getByRole('alert').first();
            const visible = await alert.isVisible();
            const words = visible ? (await alert.innerText()).match(/\b(connection|session|failed|unavailable|reload|later|try|again|page|open|pairing|refused|device|access|browser|machine|server|reconnect|check|minute|service|retry|loading|disconnected)\b/gi) : [];
            console.log(JSON.stringify({label,before,calls,visible,words,after:budget()}));
            throw error;
          }
          // Keep the historical inter-tab cadence, independent of the readiness assertion.
          await page.waitForTimeout(400);
          console.log(JSON.stringify({label,before,calls,after:budget()}));
          await page.close();
        }
  });
});
