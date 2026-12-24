// @ts-nocheck: a measurement on a throwaway branch, never to merge (#9038).
import { readFileSync, appendFileSync, mkdirSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { expect, test } from '@playwright/test';
import { buildTabWorld } from './harness/tab-world.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

// The time of a tab switch, first visit and return, on five kinds of page (#9038).
// PANEL: `closed` or `comments`, the side panel. SCROLL: leave each page 1,500 px down, and time until the
// return shows that place again. TABS: 2, 4 or 8. CPU: the slowdown of the page's main thread. ROUNDS: samples of each switch.
test.afterEach(disposeActiveWorlds);
const out = process.env.SPEED_DIR!;
const [TABS, CPU, ROUNDS] = [process.env.TABS, process.env.CPU, process.env.ROUNDS].map(Number);
const PANEL = process.env.PANEL || 'closed';
const SCROLL = process.env.SCROLL === 'true';
const FEW = process.env.FEW_COMMENTS === 'true';
// LARGE: only two pages of 600 blocks, as in the test of QA.
const LARGE = process.env.LARGE === 'true';
const save = (name, value) => writeFileSync(join(out, name), typeof value === 'string' ? value : JSON.stringify(value));

async function watch(page) {
  await page.addInitScript(({ panel, place, off, names }) => {
    if (window === top) sessionStorage.setItem('zz-off', off);
    if (window === top && panel !== 'closed') sessionStorage.setItem('tmt:colab:side-panel', panel);
    const log = { shots: [], long: [], still: [], live: 0, click: 0, html: 0 };
    window.speed = log;
    if (window !== top) {
      // The HTML page's own frame says when its document is there, on the clock all frames share.
      const look = () => {
        if (document.querySelector('#measured')) log.html = performance.timeOrigin + performance.now();
        else requestAnimationFrame(look);
      };
      return void requestAnimationFrame(look);
    }
    const labels=new WeakMap();
    window.zz=(i,...fs)=>fs.forEach((f,k)=>labels.set(f,names[i-1][k]));
    const detail=x=>x===null?'null':typeof x==='string'?'string '+x.length:Array.isArray(x)?'array '+x.length:x instanceof Element?x.tagName:typeof x==='object'?Object.keys(x).slice(0,4).join(','):String(x).slice(0,20);
    const diff=(a,b)=>Object.keys({...a,...b}).filter(k=>!Object.is(a?.[k],b?.[k]));
    let calls=0, first='', events=[];
    const event=(key,value)=>{if(window.contentCounts) events.push([key,value])};
    window.__why={
      open(f,id,changed){labels.set(f,'OpenPage');event('open',[id,changed])},
      event,
      view(id,a,b){event('view',[id,diff(a,b)])},
      content(id){
        if(!window.contentCounts)return;
        if(!calls) first=id;
        calls++;
        window.contentCounts[id]=(window.contentCounts[id]||0)+1;
      },
      commit(node,component){
        if(!window.contentCounts||!node)return;
        const n=calls;calls=0;
        try{
          const key=Object.keys(node).find(k=>k.startsWith('__reactFiber$'));
          let f=node[key];
          while(f.return) f=f.return;
          const seek=x=>{
            if(x.stateNode===node)return x;
            for(let child=x.child;child;child=child.sibling){const found=seek(child); if(found)return found}
          };
          f=seek(f.stateNode.current);
          const path=[];
          for(;f;f=f.return){
            if(![0,11,15].includes(f.tag))continue;
            const old=f.alternate;
            const changed=[];
            let h=f.memoizedState,prev=old?.memoizedState;
            for(let i=0;h&&i<1000;i++,h=h.next,prev=prev?.next){
              if(!h.queue||!prev||Object.is(h.memoizedState,prev.memoizedState))continue;
              const name=labels.get(h.queue.dispatch)??labels.get(h.queue.getSnapshot)??'hook';
              changed.push([i,name,detail(prev.memoizedState),detail(h.memoizedState)]);
            }
            let context=false;
            for(let a=f.dependencies?.firstContext,b=old?.dependencies?.firstContext;a&&b;a=a.next,b=b.next)
              if(a.context===b.context&&!Object.is(a.memoizedValue,b.memoizedValue)) context=true;
            path.push([f.type===component?'StructuredPage':labels.get(f.type)??f.type?.name??'anon',!!(f.flags&1),old?diff(old.memoizedProps,f.memoizedProps):'mount',changed,context]);
          }
          event('commit',{first,n,path});
        }catch(e){event('error',String(e))}
      },
      reset(){events=[];calls=0},
      read(){return events}
    };
    new PerformanceObserver((list) => list.getEntries().forEach((e) => log.long.push([e.startTime, e.duration]))).observe({ type: 'longtask' });
    addEventListener('pointerdown', (event) => {
      window.__why.reset();log.click = event.timeStamp;
      window.contentCounts = log.count ? Object.create(null) : undefined;
    }, true);
    let last = '';
    let before = performance.now();
    const read = (now) => {
      // As QA counts: every gap of more than 50 ms between two frames, and the first live frame after the content.
      if (now - before > 50) log.still.push([before, now - before]);
      before = now;
      const all = (what) => document.querySelectorAll(what).length;
      const shot = {
        tab: document.querySelector('[data-document-tab][aria-selected="true"]')?.getAttribute('data-document-tab') ?? '',
        first: document.querySelector('[data-block-id]')?.textContent?.slice(0, 12) ?? '',
        blocks: all('[data-block-id]'),
        frames: all('iframe'),
        busy: all('.tmt-block-mockup-frame[aria-busy]'),
        cards: all('.tmt-thread-card'),
        ...(place ? { scroll: Math.round(scrollY) } : {}),
        pictures: [...document.images].filter((one) => one.complete && one.naturalWidth > 0).length,
      };
      if (!log.live && log.click && shot.tab === log.want && shot.first.startsWith(log.name) && document.querySelector('.status.live')) log.live = performance.now();
      const key = JSON.stringify(shot);
      if (key !== last) log.shots.push({ t: performance.now(), ...shot });
      last = key;
      requestAnimationFrame(read);
    };
    requestAnimationFrame(read);
  }, { names:JSON.parse(readFileSync(new URL("./render-labels.json",import.meta.url),"utf8")), panel: PANEL, place: SCROLL, off: process.env.OFF ?? '' });
}

const startTrace = (cdp) =>
  cdp.send('Tracing.start', {
    transferMode: 'ReturnAsStream',
    traceConfig: { includedCategories: ['devtools.timeline', 'disabled-by-default-devtools.timeline', 'disabled-by-default-v8.cpu_profiler', 'blink.user_timing', 'loading', 'latencyInfo', ...(process.env.STRIP === 'true' ? ['disabled-by-default-devtools.screenshot'] : []), ...(process.env.WHY === 'true' ? ['disabled-by-default-devtools.timeline.invalidationTracking', 'disabled-by-default-devtools.timeline.stack', 'disabled-by-default-blink.debug'] : [])] },
  });
async function stopTrace(cdp) {
  const done = new Promise((resolve) => cdp.once('Tracing.tracingComplete', resolve));
  await cdp.send('Tracing.end');
  const { stream: handle } = await done;
  const parts = [];
  for (;;) {
    const { data, base64Encoded, eof } = await cdp.send('IO.read', { handle, size: 1 << 20 });
    parts.push(base64Encoded ? Buffer.from(data, 'base64') : Buffer.from(data));
    if (eof) break;
  }
  await cdp.send('IO.close', { handle });
  return Buffer.concat(parts);
}

const at = (values, part) => {
  const sorted = values.filter((one) => one !== null).sort((a, b) => a - b);
  return sorted.length ? Math.round(sorted[Math.max(0, Math.ceil(sorted.length * part) - 1)]) : '-';
};
function table(results) {
  const rows = [`| Tabs | CPU | Panel | Page | Visit | n | Tab marked | First content | Last change | Longest task | Tasks over 50 ms, sum | Longest frame gap | Live |${SCROLL ? ' Place back | Place back, count | Ends at the place, count |' : ''}`, `| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |${SCROLL ? ' --- | --- | --- |' : ''}`];
  for (const name of ['Text', 'Comments', 'Pictures', 'Mockups', 'HTML', 'Small1', 'Small2', 'Small3', 'Large1', 'Large2'])
    for (const visit of ['first', 'return']) {
      const own = results.filter((one) => one.name === name && one.visit === visit && !one.traced);
      if (!own.length) continue;
      const cell = (key) => `${at(own.map((one) => one[key]), 0.5)} / ${at(own.map((one) => one[key]), 0.95)}`;
      rows.push(`| ${TABS} | ${CPU}x | ${PANEL} | ${name} | ${visit} | ${own.length} | ${['marked', 'content', 'last', 'longest', 'busy', 'gap', 'live'].map(cell).join(' | ')} |${
        !SCROLL ? '' : visit === 'first' ? ' - | - | - |' : ` ${cell('place')} | ${own.filter((one) => one.place !== null).length} | ${own.filter((one) => Math.abs(one.end - one.left) <= 2).length} |`
      }`);
    }
  return rows.join('\n') + '\n';
}

test('tab switches', async () => {
  test.setTimeout(110 * 60_000);
  mkdirSync(out, { recursive: true });
  await withWorld(async (world) => {
    const { door, owner, pages } = await buildTabWorld(world, { fewComments: FEW, large: LARGE });
    save('pages.json', pages);
    const kinds = ['Text', 'Comments', 'Pictures', 'Mockups', 'HTML'];
    const windows = LARGE ? [['Large1', 'Large2']] : {
      2: kinds.map((name) => ['Small1', name]),
      4: [['Small1', 'Text', 'Comments', 'Pictures']],
      8: [['Small1', ...kinds, 'Small2', 'Small3']],
    }[TABS];
    const results = [];
    const failures = [];
    // Round zero counts Content calls and is excluded from timings. No trace recording.
    for (let round = 0; round <= ROUNDS; round++) {
      for (const row of windows) {
        const page = await owner.context.newPage();
        const ended = [];
        page.on('crash', () => ended.push('crashed'));
        page.on('close', () => ended.push('closed'));
        page.on('pageerror', (error) => ended.push(`page error: ${String(error).slice(0, 300)}`));
        let now = '';
        try {
          await page.setViewportSize({ width: 1920, height: 1000 });
          await watch(page);
          const cdp = await owner.context.newCDPSession(page);
          const url = new URL(pages[row[0]].path, door.origin);
          url.searchParams.set('tabs', ['-', ...row.slice(1).map((name) => pages[name].id)].join(','));
          await page.goto(url.href);
          await expect(page.locator('[data-block-id]').first()).toContainText(`${row[0]} 0`, { timeout: 60_000 });
          await expect(page.locator('[data-document-tab]')).toHaveCount(TABS, { timeout: 60_000 });
          await page.waitForTimeout(2000);
          await cdp.send('Emulation.setCPUThrottlingRate', { rate: CPU });
          const others = row.slice(1);
          const left = {};
          /** Leaves the page away from its top, where the next visit should find it. */
          const leave = async (name) => {
            if (!SCROLL) return;
            await page.evaluate(() => scrollTo({ top: 1500, behavior: 'instant' }));
            await page.waitForTimeout(700);
            left[name] = await page.evaluate(() => Math.round(scrollY));
            expect(left[name]).toBeGreaterThan(300);
          };
          await leave(row[0]);
          for (const [visit, name] of [...others.map((one) => ['first', one]), ['return', row[0]], ...others.map((one) => ['return', one])]) {
            const traced = round === 0;
            now = `${name}, ${visit}`;
            const id = pages[name].id;
            await page.evaluate(({ id, name, count }) => { const log = window.speed; log.count=count; log.shots.length = log.long.length = log.still.length = 0; log.live = log.click = 0; log.want = id; log.name = `${name} 0`; }, { id, name, count:traced });

            await page.locator(`[data-document-tab="${id}"]`).click({ timeout: 60_000 });
            // No expect between the press and the quiet page: each failed look of an expect draws up a
            // snapshot of the whole page on the thread that is measured.
            let html = null;
            if (name === 'HTML') {
              // The document is in one of the page's frames; only one that came after the press counts.
              const pressed = await page.evaluate(() => performance.timeOrigin + window.speed.click);
              for (const until = Date.now() + 60_000; ; await page.waitForTimeout(100)) {
                const stamps = await Promise.all(page.frames().slice(1).map((frame) => frame.evaluate(() => window.speed?.html ?? 0).catch(() => 0)));
                html = Math.max(0, ...stamps);
                if (html > pressed) break;
                if (Date.now() > until) throw new Error('The HTML document did not come within 60 s');
              }
            } else
              await page.waitForFunction(
                ({ id, start }) => window.speed.shots.some((shot) => shot.t >= window.speed.click && shot.tab === id && shot.first.startsWith(start)),
                { id, start: `${name} 0` },
                { timeout: 60_000, polling: 100 },
              );
            // Quiet: nothing counted here changed and no long task ended for a second.
            await page.waitForFunction(() => {
              const { shots, long, click } = window.speed;
              const end = Math.max(click, shots.at(-1)?.t ?? 0, ...long.map(([from, took]) => from + took));
              return performance.now() - end > 1000;
            }, undefined, { timeout: 60_000, polling: 100 });
            const log = await page.evaluate(() => ({ ...window.speed, origin: performance.timeOrigin }));
            const since = (t) => Math.round(t - log.click);
            const shots = log.shots.map((shot) => ({ ...shot, t: since(shot.t) }));
            const long = log.long.map(([t, took]) => [since(t), Math.round(took)]).filter(([t, took]) => t + took > 0);
            const still = log.still.map(([t, took]) => [since(t), Math.round(took)]).filter(([t, took]) => t + took > 0);
            const first = name === 'HTML' ? since(html - log.origin) : (shots.find((shot) => shot.t >= 0 && shot.tab === id && shot.first.startsWith(`${name} 0`))?.t ?? null);
            let counts;
            if (traced) {
              counts = await page.evaluate(() => {
              const ids = [...document.querySelectorAll('.structured-page-stage [data-block-id]')].map(n => n.dataset.blockId);
              const byBlock = Object.fromEntries(ids.map(id => [id, window.contentCounts[id] ?? 0]));
              const histogram = {};
              for (const n of Object.values(byBlock)) histogram[n] = (histogram[n] || 0) + 1;
              return { byBlock, histogram, mounted: ids.length, all: Object.keys(window.contentCounts).length };
            });
            console.log('CONTENT', name, visit, JSON.stringify(counts.histogram), counts.mounted, counts.all);
            const why=await page.evaluate(()=>window.__why.read());
            save(name+'-'+visit+'.json',why);
            expect(why.filter(e=>e[0]==='error')).toEqual([]);
            expect(why.some(e=>e[0]==='commit' && e[1].path.some(p=>p[0]==='StructuredPage'))).toBe(true);
            const expected = {Text:135,Comments:90,Pictures:48,Mockups:50,HTML:0,Large1:522,Large2:522}[name] ?? 30;
            expect(counts.mounted).toBe(expected);
            expect(Object.keys(counts.byBlock)).toHaveLength(expected);
            expect(counts.histogram[0]).toBeUndefined();
            }
            results.push({ counts,
              round, tabs: TABS, cpu: CPU, panel: PANEL, name, visit, traced,
              marked: shots.find((shot) => shot.t >= 0 && shot.tab === id)?.t ?? null,
              content: first,
              last: Math.max(shots.at(-1)?.t ?? 0, first ?? 0),
              ...(SCROLL && visit === 'return'
                ? {
                    left: left[name],
                    end: shots.at(-1)?.scroll,
                    place: shots.find((shot) => shot.t >= (first ?? Infinity) && Math.abs(shot.scroll - left[name]) <= 2)?.t ?? null,
                  }
                : {}),
              longest: Math.max(0, ...long.map(([, took]) => took)),
              busy: long.reduce((sum, [, took]) => sum + took, 0),
              gap: Math.max(0, ...still.map(([, took]) => took)),
              live: log.live ? since(log.live) : null,
              shots, long, still,
            });
            await leave(name);
          }
          if (round === 0) await page.screenshot({ path: join(out, `end-${row.at(-1)}.png`) });
        } catch (error) {
          console.log('FAILED', round, row.join(','), 'at', now, JSON.stringify(ended), String(error).slice(0, 3000));
          failures.push({ round, row, at: now, ended: [...ended], error: String(error).slice(0, 3000) });
          await page.screenshot({ path: join(out, `failed-${failures.length}.png`) }).catch(() => {});
        }
        save('results.json', { results, failures });
        await page.close();
      }
      if (round % 5 === 0) console.log('ROUND', round, new Date().toISOString());
    }
    const summary = table(results);
    save('summary.md', summary);
    console.log(summary);
    if (process.env.GITHUB_STEP_SUMMARY) appendFileSync(process.env.GITHUB_STEP_SUMMARY, `Milliseconds, median / 95%. Windows that failed: ${failures.length}\n\n${summary}`);
    expect(failures).toEqual([]);
    expect(results.filter((one) => one.marked === null || one.content === null)).toEqual([]);
  });
});
