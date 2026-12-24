// @ts-nocheck
import { DatabaseSync } from 'node:sqlite';
import { expect, test } from '@playwright/test';
import { appendFileSync, mkdirSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { execFileSync } from 'node:child_process';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
import { startDoor, pairBrowser } from './harness/browser.js';
import { freePort } from './harness/ask.js';
test.afterEach(disposeActiveWorlds);
const out = process.env.SPEED_DIR;
const ROUNDS = Number(process.env.ROUNDS ?? 10);
const WORDS = 'The project has a long list of people who review these notes every week. '.repeat(4);
test('what is under the marked tab', async () => {
  test.setTimeout(3_000_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const { TMT_AGENT: _, ...person } = world.env();
    const cli = (...args) =>
      JSON.parse(
        execFileSync(world.binaries.colab, [...args, '--json'], {
          env: person,
          encoding: 'utf8',
          maxBuffer: 1 << 28,
        }),
      );
    const make = (name, count) => {
      const p = cli('page', 'create', '--title', name, '--no-open', '--structured');
      const ids = Array.from({ length: count }, () => crypto.randomUUID());
      for (let from = 0; from < count; from += 100) {
        const file = join(world.root, name + from + '.json');
        writeFileSync(
          file,
          JSON.stringify(
            ids
              .slice(from, from + 100)
              .map((id, n) => ({
                op: 'insert',
                id,
                type: 'paragraph',
                text: `${name} ${from + n}. ${WORDS}`,
              })),
          ),
        );
        cli('block', 'batch', p.pageId, '--file', file);
      }
      return { id: p.pageId, path: p.path, name };
    };
    const size = Number(process.env.TABS);
    const a = make('LargeA', size);
    const b = make('LargeB', size);
    for (const cpu of [1]) {
      // A device holds a limited number of page sessions: each cell has its own.
      const owner = await pairBrowser(world, `owner-${size}-${cpu}`, { talk: true });
      const db = new DatabaseSync(join(world.dataRoot,'remote','remote.db'),{readOnly:true,timeout:1500});
      const count = () => db.prepare("SELECT used, ? - started_ms AS ageMs FROM budgets WHERE kind='call'").all(Date.now());
      const ops = {};
      try {
      for (let round = 0; round <= ROUNDS; round++) {
        // Round 0 takes pictures and does not count.
        const page = await owner.context.newPage();
        await page.setViewportSize({ width: 1440, height: 900 });
        await page.addInitScript((source) => {
          const names = new RegExp(source);
          if (window !== top) return;
          window.shifts = [];
          new PerformanceObserver((list) => {
            for (const e of list.getEntries())
              window.shifts.push([e.startTime, e.value, e.hadRecentInput]);
          }).observe({ type: 'layout-shift', buffered: true });
          window.seen = [];
          window.pressed = 0;
          addEventListener(
            'pointerdown',
            () => {
              window.pressed ||= performance.now();
            },
            true,
          );
          let last = '';
          requestAnimationFrame(function read(now) {
            const tab = document.querySelector(
              '[data-document-tab][aria-selected="true"],[data-document-tab] [aria-selected="true"]',
            );
            const block = document.querySelector('[data-block-id]');
            const state = [
              tab?.textContent?.match(names)?.[0] ?? '-',
              block?.textContent?.match(names)?.[0] ?? (block ? 'empty' : 'none'),
              document.querySelector('.page-mobile-title')?.textContent?.match(names)?.[0] ?? '-',
              document.querySelector('[data-page-frame]') ? 'spinner' : '',
              document.querySelectorAll('.tmt-ui-document-tabs [aria-busy="true"]').length
                ? 'tab-busy'
                : '',
              document.querySelectorAll('[data-block-id]').length,
            ];
            if (String(state) !== last) {
              last = String(state);
              window.seen.push([performance.now(), ...state]);
            }
            requestAnimationFrame(read);
          });
        }, '(Small|Large)[AB]');
        const cdp = await owner.context.newCDPSession(page);
        const url = new URL(a.path, door.origin);
        url.searchParams.set('tabs', '-,' + b.id);
        const drawn = (d) =>
          page.waitForFunction(
            (n) =>
              document.querySelector('[data-block-id]')?.textContent?.startsWith(n + ' 0.') &&
              !document.querySelector('[data-page-frame]'),
            d.name,
            { timeout: 90_000, polling: 'raf' },
          );
        const ready = async (d) => {
          await drawn(d);
          await expect(page.locator('.page-connection .status-label')).toHaveText('Live', {
            timeout: 60_000,
          });
          await page.waitForFunction(() => performance.now() - window.seen.at(-1)[0] > 700, null, {
            timeout: 60_000,
          });
        };
        const log = (event,extra={})=>console.log(JSON.stringify({event,size,opening:round+1,budget:count(),ops,...extra}));
        page.on('request',req=>{
          if(!new URL(req.url()).pathname.endsWith('/append'))return;
          const op=req.postDataJSON()?.operation;
          const key=['session.open','capabilities','remote.devices.list','agents.list'].includes(op)?op:'other';
          ops[key]=(ops[key]??0)+1;
        });
        page.on('response',r=>{
          if(r.status()>=400 && new URL(r.url()).pathname.endsWith('/append'))
            log('refused',{status:r.status(),open:r.request().postDataJSON()?.operation==='session.open'});
        });
        log('before navigation');
        await page.goto(url.href);
        await ready(a).catch(async (error) => {
          log('failed after wait',{generic:await page.getByText('Could not open this paired space. Reload to retry.').isVisible()});
          throw error;
        });
        await cdp.send('Emulation.setCPUThrottlingRate', { rate: cpu });
        const record = async (kind, act, end) => {
          const shots = [];
          const take = async (f) => {
            shots.push([f.metadata.timestamp * 1000, f.data]);
            await cdp.send('Page.screencastFrameAck', { sessionId: f.sessionId }).catch(() => {});
          };
          if (round === 0) {
            cdp.on('Page.screencastFrame', take);
            await cdp.send('Page.startScreencast', {
              format: 'jpeg',
              quality: 60,
              maxWidth: 960,
              maxHeight: 600,
            });
          }
          await page.evaluate(() => {
            window.pressed = 0;
            window.seen = [window.seen.at(-1)];
            window.shifts = [];
          });
          await act();
          await ready(end);
          const r = await page.evaluate(() => ({
            origin: performance.timeOrigin,
            pressed: window.pressed,
            seen: window.seen,
            shifts: window.shifts,
          }));
          const at = (t) => Math.round(t - r.pressed);
          appendFileSync(
            join(out, 'oldpage.jsonl'),
            JSON.stringify({
              size,
              cpu,
              round,
              kind,
              seen: r.seen.map(([t, ...s]) => [at(t), ...s]),
              shifts: r.shifts.map(([t, v, i]) => [at(t), +v.toFixed(4), i]),
            }) + '\n',
          );
          if (round === 0) {
            await cdp.send('Page.stopScreencast');
            cdp.off('Page.screencastFrame', take);
            const dir = join(out, 'frames', `${size}-${cpu}x-${kind}`);
            mkdirSync(dir, { recursive: true });
            for (const [t, data] of shots)
              writeFileSync(
                join(dir, String(Math.round(t - r.origin - r.pressed)).padStart(6, '0') + '.jpg'),
                Buffer.from(data, 'base64'),
              );
          }
        };
        const tab = (d) => page.locator(`[data-document-tab="${d.id}"]`);
        await record('first', () => tab(b).click(), b);
        await record('return', () => tab(a).click(), a);
        await record(
          'quick',
          async () => {
            await tab(b).click();
            await drawn(b);
            await page.evaluate(() => {
              window.pressed = 0;
            });
            await tab(a).click();
          },
          a,
        );
        await record(
          'changed-mind',
          async () => {
            await tab(b).click();
            await page.waitForTimeout(120);
            await tab(a).click();
          },
          a,
        );
        await page.close();
        log('closed');
      }
      } finally {db.close();}
    }
  });
});

if(process.env.VERSION_SIDE==='after')test('full device budget recovers in the same document',async()=>{
  test.setTimeout(145000);
  await withWorld(async world=>{
    const door=await startDoor(world,await freePort());
    const owner=await pairBrowser(world,'fresh-device');
    const {TMT_AGENT:_,...person}=world.env();
    const created=JSON.parse(execFileSync(world.binaries.colab,['page','create','--title','After a minute','--no-open','--structured','--json'],{env:person,encoding:'utf8'}));
    execFileSync(world.binaries.colab,['block','insert',created.pageId,'--type','paragraph','--text','Content recovered','--json'],{env:person});
    const db=new DatabaseSync(join(world.dataRoot,'remote','remote.db'),{readOnly:true,timeout:1500});
    const count=()=>db.prepare("SELECT used, ? - started_ms AS ageMs FROM budgets WHERE kind='call'").get(Date.now());
    try{
      const fill=await owner.context.newPage();
      await fill.route('**/colab/assets/*.js',route=>route.abort());
      await fill.goto(door.mounts+'colab/');
      await fill.evaluate(async remaining=>{
        const sdk=await import('/sdk/remote-v1.js');
        const ops=sdk.operations(await sdk.reopenSession());
        for(let i=1;i<remaining;i++)await ops.listAgents();
      },120-(count()?.used??0));
      expect(count().used).toBe(120);
      await fill.close();
      const tab=await owner.context.newPage();
      const opens=[];
      let documents=0;
      tab.on('request',r=>{
        if(r.isNavigationRequest() && r.frame()===tab.mainFrame())documents++;
        if(new URL(r.url()).pathname.endsWith('/append') && r.postDataJSON()?.operation==='session.open')opens.push(Date.now());
      });
      tab.on('response',r=>{
        if(new URL(r.url()).pathname.endsWith('/append'))console.log(JSON.stringify({event:'recovery response',status:r.status(),budget:count(),opens:opens.length}));
      });
      await tab.goto(new URL(created.path,door.origin).href);
      await expect(tab.getByRole('alert')).toContainText('Colab will try again in one minute.');
      await expect(tab.getByText('Content recovered',{exact:true})).toBeVisible({timeout:90000});
      await expect(tab.locator('.page-connection .status-label')).toHaveText('Live');
      console.log(JSON.stringify({event:'live after refusal',elapsed:opens[1]-opens[0],documents,opens:opens.length,budget:count()}));
      expect(documents).toBe(1);
      expect(opens.length).toBe(2);
      expect(opens[1]-opens[0]).toBeGreaterThanOrEqual(60000);
    }finally{db.close();}
  });
});
