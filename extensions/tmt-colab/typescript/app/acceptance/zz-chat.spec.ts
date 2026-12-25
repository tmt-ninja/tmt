import { execFile } from 'node:child_process';
import { mkdirSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { promisify } from 'node:util';
import { expect, test } from '@playwright/test';
import { pairBrowser, startDoor } from './harness/browser.js';
import { freePort, openChat, run } from './harness/ask.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
test.afterEach(disposeActiveWorlds);
test.use({ trace: 'off' });
// CELLS: cpu/blocks/load/field, comma-separated. The largest page is 1,840 blocks, so that 200 more fit.
const CELLS = (process.env.ZZ_CELLS ?? [1, 4].flatMap((cpu) => [600, 1840].flatMap((n) => ['quiet/chat', 'burst/chat', 'elsewhere/chat', 'second/chat', 'quiet/page', 'burst/page'].map((x) => `${cpu}/${n}/${x}`))).concat('1/600/burst/chat/profile', '1/1840/burst/chat/profile', '1/1840/quiet/chat/profile').join(',')).split(',');
const EVERY = 90;
const LONG = 9_000;
test('chat', async () => {
  test.setTimeout(3_000_000);
  const out = process.env.ZZ_OUT ?? `${process.env.GITHUB_WORKSPACE}/zz-out`;
  mkdirSync(out, { recursive: true });
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    await world.startAgent('typing-agent');
    const anna = await pairBrowser(world, 'chat-anna', { talk: true });
    const json = (...args: string[]) => JSON.parse(run(world, world.binaries.colab, [...args, '--json'])) as any;
    const { TMT_AGENT: _, ...person } = world.env();
    const command = async (...args: string[]) => { const t = performance.now(); await promisify(execFile)(world.binaries.colab, [...args, '--json'], { env: person }).catch(() => void refused++); return performance.now() - t; };
    const id = (n: number) => `10000000-0000-4000-8000-${String(n).padStart(12, '0')}`;
    let files = 0; let refused = 0;
    const file = (ops: object[]) => { const f = join(world.root, `ops-${files++}.json`); writeFileSync(f, JSON.stringify({ ops })); return f; };
    for (const cell of CELLS) {
      const [cpuText, countText, load, field, round = 'times'] = cell.split('/') as [string, string, string, string, string?];
      const [cpu, count] = [Number(cpuText), Number.parseInt(countText)];
      // 600m300: with 300 messages in Chat; 600t4: with four tabs open.
      const messages = Number(/m(\d+)/.exec(countText)?.[1] ?? 0);
      const tabs = Number(/t(\d+)/.exec(countText)?.[1] ?? 1);
      const fill = (title: string) => {
        const one = json('page', 'create', '--title', title, '--no-open');
        for (let from = 0; from < count; from += 200)
          json('block', 'batch', one.pageId, '--file', file(Array.from({ length: Math.min(200, count - from) }, (_, n) => ({ op: 'insert', id: id(from + n), type: 'paragraph', text: process.env.ZZ_LONG ? `Line ${from + n}. ${'Some words to read, 也有中文. '.repeat(Number(process.env.ZZ_LONG))}` : `Part ${from + n} of a line with a few more words.` }))));
        return one;
      };
      const made = fill(`C ${cell}`);
      // The same work of the agent on a page nobody looks at: what the busy machine alone costs.
      const others = Array.from({ length: Math.max(tabs - 1, load === 'elsewhere' || load === 'other' ? 1 : 0) }, (_, n) => fill(`Other ${n} ${cell}`).pageId as string);
      const target = load === 'elsewhere' || load === 'other' ? others[0]! : made.pageId;
      const page = await anna.context.newPage();
      await page.setViewportSize({ width: 1440, height: 900 });
      const cdp = await anna.context.newCDPSession(page);
      await page.addInitScript(() => {
        const w = window as any;
        w.zz = { keys: [], long: [], gaps: [], commits: 0, on: false };
        Object.defineProperty(window, '__REACT_DEVTOOLS_GLOBAL_HOOK__', { value: { supportsFiber: true, renderers: new Map(), inject: () => 1, onCommitFiberRoot: () => void w.zz.commits++, onCommitFiberUnmount() {}, onPostCommitFiberRoot() {}, checkDCE() {} } });
        // From the press (the browser's own time stamp) to just after the frame that follows it.
        addEventListener('keydown', (e) => { if (!w.zz.on) return; const t = e.timeStamp; const late = performance.now() - t; const c = w.zz.commits; requestAnimationFrame(() => { const m = new MessageChannel(); m.port1.onmessage = () => w.zz.keys.push([Math.round(t), Math.round(performance.now() - t), Math.round(late), w.zz.commits - c]); m.port2.postMessage(0); }); }, true);
        new PerformanceObserver((l) => { for (const e of l.getEntries()) if (w.zz.on) w.zz.long.push([Math.round(e.startTime), Math.round(e.duration)]); }).observe({ type: 'longtask' });
        let last = 0; const tick = (now: number) => { if (w.zz.on && last && now - last > 34) w.zz.gaps.push([Math.round(last), Math.round(now - last)]); last = now; requestAnimationFrame(tick); }; requestAnimationFrame(tick);
      });
      const url = new URL(made.path, `${door.address}/`);
      if (tabs > 1) url.searchParams.set('tabs', ['-', ...others].join(','));
      await page.goto(url.href);
      const blocks = page.locator('[data-block-id]');
      await expect(blocks).toHaveCount(count, { timeout: 60_000 });
      await expect(page.locator('.page-connection .status-label')).toHaveText('Live');
      if (tabs > 1) {
        for (const id of [...others, made.pageId]) {
          await page.locator(`[data-document-tab="${id}"]`).click();
          await page.waitForTimeout(2500);
        }
        await expect(blocks).toHaveCount(count, { timeout: 60_000 });
      }
      await openChat(page);
      const input = page.getByTestId('chat-panel').getByRole('combobox', { name: 'Message' });
      await expect(input).toBeEditable();
      const entries = page.getByTestId('chat-panel').getByTestId('comment-entry');
      for (let n = 0; n < messages; n++) {
        await input.fill(`Message ${n} of a long talk about this page.${process.env.ZZ_CITE === 'cite' ? ` See colab://block/${made.pageId}/${id(n % count)} there.` : process.env.ZZ_CITE === 'address' ? ` See https://example.com/part/${n} there.` : ''}`);
        // Enter does nothing while the message before it is on its way.
        await expect(async () => {
          if ((await input.textContent()) !== '') await input.press('Enter');
          await expect(input).toHaveText('', { timeout: 300 });
        }).toPass({ timeout: 30_000 });
        // Two at a time wait for the page at most, so that none is refused.
        if (n % 5 === 4) await expect.poll(() => entries.count(), { timeout: 30_000 }).toBeGreaterThan(Math.min(n - 3, 20));
      }
      if (process.env.ZZ_LOOK) {
        const say = ['First paragraph of a message.\n\nSecond paragraph, with **bold** and `code`.\n\n- one\n- two\n  - inner\n\n1. first\n2. second\n\n> A quote.\n>\n> Its second paragraph.\n\n```\nconst a = 1;\n```\n\n### A heading\n\nLast words.', 'One line only.', '- a list first\n- then more\n\nAnd text.'];
        for (const words of say) {
          await input.click();
          for (const [n, line] of words.split('\n').entries()) { if (n) await page.keyboard.press('Shift+Enter'); if (line) await page.keyboard.insertText(line); }
          await page.keyboard.press('Escape'); await input.click();
          await expect(async () => { if ((await input.textContent()) !== '') await page.getByTestId('chat-panel').getByRole('button', { name: /^Send/ }).first().click({ timeout: 500 }); await expect(input).toHaveText('', { timeout: 500 }); }).toPass({ timeout: 30_000 });
          await page.waitForTimeout(1500);
        }
        for (const theme of ['light', 'dark']) for (const [width, height] of [[1440, 1400], [390, 1400]] as const) {
          await page.evaluate((t) => localStorage.setItem('tmt-ui-theme', t), theme);
          await page.setViewportSize({ width, height }); await page.reload();
          await expect(blocks.first()).toBeAttached(); 
          if (!(await page.getByTestId('chat-panel').isVisible().catch(() => false))) await openChat(page);
          await expect(entries).toHaveCount(3, { timeout: 30_000 });
          await page.waitForTimeout(1500);
          const boxes = await page.evaluate(() => [...document.querySelectorAll('.tmt-chat-bubble-body, .tmt-chat-bubble-body *')].map((e) => { const r = e.getBoundingClientRect(); return `${e.tagName}.${String((e as any).className).slice(0, 40)} ${r.x.toFixed(1)} ${r.width.toFixed(1)} ${r.height.toFixed(1)} mt ${getComputedStyle(e).marginBlockStart}`; }));
          const name = `look-${width}-${theme}`;
          writeFileSync(`${out}/${name}.txt`, boxes.join('\n'));
          console.log('LOOK', name, boxes.length, 'elements, with a gap', boxes.filter((b) => !b.endsWith('mt 0px')).length, 'theme', await page.evaluate(() => getComputedStyle(document.body).backgroundColor));
          await page.screenshot({ path: `${out}/${name}.png`, animations: 'disabled', caret: 'hide' });
        }
        return;
      }
      if (messages) console.log('links in messages', await page.evaluate(() => [...document.querySelectorAll('[data-testid="comment-entry"]')].filter((e) => e.querySelector('a[href], .block-reference, [data-reference], [data-block-reference]')).length), 'first', (await entries.first().innerHTML()).replace(/\s+/g, ' ').slice(0, 900));
      if (messages) console.log('messages shown', await entries.count(), 'first', (await entries.first().innerText()).slice(0, 60).replaceAll('\n', ' '));
      await page.waitForTimeout(3000);
      await cdp.send('Emulation.setCPUThrottlingRate', { rate: cpu });
      let text: () => Promise<string>;
      if (field === 'comment') {
        await blocks.nth(5).hover();
        await blocks.nth(5).locator('.structured-comment-action button').first().click();
        const box = page.getByRole('dialog').getByRole('combobox', { name: 'Message', exact: true });
        await expect(box).toBeEditable();
        await box.click();
        text = async () => (await box.textContent()) ?? '';
      } else if (field === 'chat' || field === 'zhuyin') { await input.click(); text = async () => (await input.textContent()) ?? ''; }
      else { await blocks.nth(5).click(); await page.keyboard.press('End'); text = async () => (await blocks.nth(5).textContent()) ?? ''; }
      await page.waitForTimeout(1500);
      const was = await text();
      {
        if (process.env.ZZ_FIND) {
          const found = await page.evaluate(() => {
            const blocks = [...document.querySelectorAll('.structured-page-stage .tmt-block')].filter((b) => !b.parentElement!.closest('.tmt-block'));
            const at = blocks[40]!; const model = blocks[60]!;
            const once = () => {
              const added: Element[] = []; const some = document.createDocumentFragment();
              for (let i = 0; i < 200; i++) { const c = model.cloneNode(true) as Element; c.setAttribute('data-block-id', `zz${i}`); added.push(c); some.append(c); }
              document.body.getBoundingClientRect();
              const t = performance.now(); at.after(some); getComputedStyle(blocks.at(-1)!).color; const style = performance.now() - t;
              for (const c of added) c.remove(); document.body.getBoundingClientRect();
              return style;
            };
            const cost = () => { const all = [once(), once(), once(), once(), once()].sort((x, y) => x - y); return Math.round(all[1]! * 10) / 10; };
            type Rule = { owner: any; rule: any; text: string; sel: string };
            const rules: Rule[] = [];
            const walk = (owner: any) => { for (const r of owner.cssRules) { if (r.selectorText && /[+~]|:nth-|:first-|:last-|:only-|:empty/.test(r.selectorText)) rules.push({ owner, rule: r, text: r.cssText, sel: r.selectorText }); if (r.cssRules?.length) walk(r); } };
            for (const sheet of [...document.styleSheets, ...document.adoptedStyleSheets]) { try { walk(sheet); } catch { /* another origin */ } }
            const out: string[] = [`blocks ${blocks.length} parent ${at.parentElement!.className} rules ${rules.length} cost ${cost()} ${cost()}`];
            const drop = (r: Rule) => { const i = [...r.owner.cssRules].indexOf(r.rule); if (i < 0) return () => {}; r.owner.deleteRule(i); return () => { r.owner.insertRule(r.text, i); r.rule = r.owner.cssRules[i]; }; };
            // Each rule alone on a page without the others.
            const base = cost(); for (const r of [...rules].reverse()) drop(r); const none = cost(); out.push(`all ${base} without any ${none}`);
            for (const r of rules) {
              const put = (text: string) => { const n = r.owner.cssRules.length; r.owner.insertRule(text, n); const c = cost(); r.owner.deleteRule(n); return c; };
              let c = put(r.text); if (c > none * 1.4) { c = put(r.text); if (c > none * 1.4) out.push(`alone ${c} ${r.sel.replace(/\s+/g, ' ').slice(0, 300)}`); }
            }
            const last = document.styleSheets[document.styleSheets.length - 1]!;
            const tried = (sel: string) => { const n = last.cssRules.length; last.insertRule(`${sel} { margin-block-start: 1px; }`, n); const c = [cost(), cost()]; last.deleteRule(n); out.push(`tried ${c} ${sel}`); };
            for (const x of ['.zz > * + *', '.zz > :where(* + *)', '.zz > :where(:not(:first-child))', '.zz > :not(:first-child)', '.zz > :where(:nth-child(n + 2))']) tried(x);
            out.push(`end ${cost()}`);
            return out;
          });
          for (const l of found) console.log('FIND', l);
          return;
        }
        if (process.env.ZZ_DROP) {
          const dropped = await page.evaluate((kind) => {
            const outer = /(^|,\s*)(:root|html|body|:is\(\.tmt-ui-shell|\.tmt-ui-shell|\.workspace|\.structured|main|\.page|\.canvas|\.colab|:has)[^\s,]*:has\(/;
            const hit = (sel: string) => kind === 'has' ? sel.includes(':has(') : kind === 'outer' ? outer.test(sel) : kind === 'bare' ? /(^|,\s*):has\(/.test(sel) : kind === 'sibling' ? /[+~]|:nth-|:first-|:last-|:only-|:empty/.test(sel.replace(/:has\([^)]*\)/g, '')) : false;
            let n = 0;
            const walk = (owner: any) => { for (let i = owner.cssRules.length - 1; i >= 0; i--) { const r = owner.cssRules[i]; if (r.selectorText && hit(r.selectorText)) { owner.deleteRule(i); n++; } else if (r.cssRules?.length) walk(r); } };
            for (const sheet of [...document.styleSheets, ...document.adoptedStyleSheets]) { try { walk(sheet); } catch { n += 0; } }
            document.body.getBoundingClientRect();
            return n;
          }, process.env.ZZ_DROP);
          console.log(`DROPPED ${process.env.ZZ_DROP} ${dropped} rules`);
          await page.waitForTimeout(500);
        }
        if (round === 'profile') {
          await cdp.send('Profiler.enable'); await cdp.send('Profiler.setSamplingInterval', { interval: 500 }); await cdp.send('Profiler.start');
        }
        const events: any[] = [];
        if (round === 'trace') {
          cdp.on('Tracing.dataCollected', ({ value }: any) => void events.push(...value));
          await cdp.send('Tracing.start', { transferMode: 'ReportEvents', traceConfig: { recordMode: 'recordAsMuchAsPossible', includedCategories: (process.env.ZZ_TRACE ?? 'devtools.timeline').split(',') } } as any);
        }
        await page.evaluate(() => Object.assign((window as any).zz, { keys: [], long: [], gaps: [], on: true }));
        refused = 0;
        const start = performance.now();
        const at = (ms: number) => new Promise((r) => setTimeout(r, Math.max(0, start + ms - performance.now())));
        const took: number[] = []; const writes: Promise<unknown>[] = [];
        const change = (n: number) => writes.push(command('block', 'text', target, id(n), '--find', 'a few more', '--replace', 'some a few more').then((ms) => took.push(ms)));
        const agent = (async () => {
          // As an agent works: each command starts when the one before it ended.
          if (load === 'series' || load === 'other') { await at(1000); for (let n = 0; n < 20; n++) { change(10 + n); await Promise.all(writes); } writes.push(command('block', 'batch', target, '--file', file(Array.from({ length: 200 }, (_, n) => ({ op: 'insert', id: id(100_000 + n), type: 'paragraph', after: n ? id(100_000 + n - 1) : id(40), text: `Written ${n} by the agent in one batch.` }))))); }
          if (load === 'second') for (let s = 0; s < 8; s++) { await at(500 + s * 1000); change(10 + s); }
          if (load === 'burst' || load === 'elsewhere' || load === 'batch') {
            for (let n = 0; n < (load === 'batch' ? 0 : 20); n++) { await at(1000 + n * 100); change(10 + n); }
            await at(5000);
            const base = 100_000;
            writes.push(command('block', 'batch', target, '--file', file(Array.from({ length: 200 }, (_, n) => ({ op: 'insert', id: id(base + n), type: 'paragraph', after: n ? id(base + n - 1) : id(40), text: `Written ${n} by the agent in one batch.` })))));
          }
        })();
        // Keys come at the pace of a person who does not wait for the page.
        const sent: Promise<unknown>[] = []; let typed = '';
        for (let k = 0; k * EVERY < LONG; k++) {
          await at(k * EVERY);
          if (field === 'zhuyin') {
            const step = k % 4;
            typed += ['', '', '', '中'][step];
            sent.push(cdp.send('Input.dispatchKeyEvent', { type: 'rawKeyDown', key: 'Process', code: 'KeyA', windowsVirtualKeyCode: 229 }));
            const now = ['ㄓ', 'ㄓㄨ', 'ㄓㄨㄥ'][step];
            sent.push(now ? cdp.send('Input.imeSetComposition', { text: now, selectionStart: now.length, selectionEnd: now.length }) : cdp.send('Input.insertText', { text: '中' }));
            sent.push(cdp.send('Input.dispatchKeyEvent', { type: 'keyUp', key: 'Process', code: 'KeyA', windowsVirtualKeyCode: 229 }));
            continue;
          }
          const key = 'abcdefghijklmnopqrstuvwxyz'[k % 26]!; typed += key;
          sent.push(cdp.send('Input.dispatchKeyEvent', { type: 'keyDown', key, code: `Key${key.toUpperCase()}`, text: key, windowsVirtualKeyCode: key.toUpperCase().charCodeAt(0) }), cdp.send('Input.dispatchKeyEvent', { type: 'keyUp', key, code: `Key${key.toUpperCase()}`, windowsVirtualKeyCode: key.toUpperCase().charCodeAt(0) }));
        }
        await Promise.all([...sent, agent]); await Promise.all(writes);
        await expect.poll(() => page.evaluate(() => (window as any).zz.keys.length), { timeout: 60_000 }).toBe(Math.ceil(LONG / EVERY));
        const got = await page.evaluate(() => { const z = (window as any).zz; z.on = false; return z; });
        if (round === 'trace') {
          const done = new Promise((resolve) => cdp.once('Tracing.tracingComplete', resolve));
          await cdp.send('Tracing.end'); await done;
          const rules = new Map<string, [number, number, number]>(); const names = new Map<string, [number, number, number]>(); const why = new Map<string, number>(); const slow: string[] = [];
          for (const e of events) {
            if (e.dur) { const n = names.get(e.name) ?? [0, 0, 0]; n[0] += e.dur / 1000; n[1]++; n[2] = Math.max(n[2], e.dur / 1000); names.set(e.name, n); if (e.dur > 40_000 && /Layout|Style|Paint|Hit/.test(e.name)) slow.push(`${e.name} ${Math.round(e.dur / 1000)} ${JSON.stringify({ ...e.args, beginData: { ...e.args?.beginData, stackTrace: undefined } }).slice(0, 420)}`); }
            const timings = e.args?.selector_stats?.selector_timings;
            for (const t of timings ?? []) { const n = rules.get(t.selector) ?? [0, 0, 0]; n[0] += t['elapsed (us)'] / 1000; n[1] += t.match_attempts; n[2] += t.match_count; rules.set(t.selector, n); }
            if (/InvalidationTracking/.test(e.name)) { const d = e.args?.data ?? {}; const k = `${e.name} ${d.reason ?? ''} ${d.extraData ?? ''} ${String(d.nodeName ?? '').slice(0, 80)} ${d.selectorPart ?? ''}`; why.set(k, (why.get(k) ?? 0) + 1); if (/^(HTML|BODY)|tmt-ui-shell'|class='workspace/.test(String(d.nodeName ?? ''))) slow.unshift(`${e.name} ${JSON.stringify({ ...d, stackTrace: d.stackTrace?.slice?.(0, 3) }).slice(0, 380)}`); }
          }
          writeFileSync(`${out}/trace-${cell.replaceAll('/', '-')}.json`, JSON.stringify(events.filter((e) => e.dur || e.ph === 'M' || /Frame|Raster|Draw|EventLatency|Commit/.test(e.name)).map((e) => ({ name: e.name, ph: e.ph, ts: e.ts, dur: e.dur, tid: e.tid, pid: e.pid, id: e.id, args: /Layout|Style|Paint|EventDispatch|M/.test(e.name + e.ph) ? { ...e.args, selector_stats: undefined, data: e.args?.data && { type: e.args.data.type, clip: e.args.data.clip, nodeName: e.args.data.nodeName }, beginData: e.args?.beginData && { dirtyObjects: e.args.beginData.dirtyObjects, totalObjects: e.args.beginData.totalObjects, partialLayout: e.args.beginData.partialLayout } } : undefined }))));
          const top = (m: Map<string, any>, by: (v: any) => number, n: number) => [...m].sort((a, b) => by(b[1]) - by(a[1])).slice(0, n);
          const threads = new Map<string, string>(); for (const e of events) if (e.name === 'thread_name') threads.set(`${e.pid}/${e.tid}`, e.args.name);
          const by = new Map<string, [number, number, number]>(); for (const e of events) if (e.dur) { const k = `${threads.get(`${e.pid}/${e.tid}`) ?? '?'} | ${e.name}`; const n = by.get(k) ?? [0, 0, 0]; n[0] += e.dur / 1000; n[1]++; n[2] = Math.max(n[2], e.dur / 1000); by.set(k, n); }
          console.log(`TRACE ${cell} long ${process.env.ZZ_LONG ?? '-'} height ${await page.evaluate(() => Math.max(...[...document.querySelectorAll('*')].map((e) => e.scrollHeight)))}`);
          for (const [k, v] of [...by].sort((a, b) => b[1][0] - a[1][0]).slice(0, 60)) console.log('  H', Math.round(v[0]), v[1], 'max', Math.round(v[2]), k); for (const [k, v] of top(names, (v) => v[0], 25)) console.log('  T', Math.round(v[0]), v[1], 'max', Math.round(v[2]), k);
          for (const [k, v] of top(rules, (v) => v[0], 40)) console.log('  R', v[0].toFixed(1), v[1], v[2], k.slice(0, 220));
          for (const [k, v] of top(why, (v) => v, 25)) console.log('  W', v, k.slice(0, 220));
          for (const l of slow.slice(0, 40)) console.log('  S', l);
        }
        if (round === 'profile') { writeFileSync(`${out}/profile-${cell.replaceAll('/', '-')}.json`, JSON.stringify((await cdp.send('Profiler.stop')).profile)); }
        const s = got.keys.map((k: number[]) => k[1]).sort((a: number, b: number) => a - b);
        const q = (p: number) => s[Math.min(s.length - 1, Math.floor(p * s.length))];
        const gap = Math.max(0, ...got.gaps.map((g: number[]) => g[1])); const long = Math.max(0, ...got.long.map((g: number[]) => g[1]));
        const lost = (await text()).replace(was, '').length < typed.length ? 'LOST KEYS?' : '';
        console.log('CHAT', process.env.ZZ_NAME ?? '-', process.env.ZZ_CITE ?? '', process.env.ZZ_LONG ? `long${process.env.ZZ_LONG}` : '', round, cell, 'median', q(0.5), 'p95', q(0.95), 'worst', s.at(-1), 'late p50/p95', got.keys.map((k: number[]) => k[2]).sort((a: number, b: number) => a - b)[s.length >> 1], got.keys.map((k: number[]) => k[2]).sort((a: number, b: number) => a - b)[Math.floor(0.95 * s.length)], 'standstill', gap, 'longtask', long, 'tasks>50', got.long.length, '| commits per key', (got.keys.reduce((a: number, k: number[]) => a + k[3]!, 0) / s.length).toFixed(1), '| agent command ms', took.length ? Math.round(took.sort((a, b) => a - b)[took.length >> 1]!) : '-', 'max', Math.round(Math.max(0, ...took)), 'refused', refused, 'long total', got.long.reduce((a: number, g: number[]) => a + g[1]!, 0), lost);
        writeFileSync(`${out}/keys-${round}-${cell.replaceAll('/', '-')}.json`, JSON.stringify({ start: got.keys[0]?.[0], ...got }));
        await page.waitForTimeout(1500);
      }
      await page.close();
    }
  }, undefined, { pageStore: true });
});
