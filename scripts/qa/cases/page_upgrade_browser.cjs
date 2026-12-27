// The browser of QA-198. It lives over the whole upgrade, as the browser of a person does. One JSON command per
// line on stdin, one JSON answer per line. Each device has a profile of its own. NODE_PATH holds Playwright.
const { chromium } = require('playwright');
const readline = require('node:readline');

const devices = {};
const composer = (page) => page.getByTestId('chat-panel').getByRole('combobox', { name: 'Message' });
const written = async (page) => ((await composer(page).textContent()) ?? '').replaceAll('\u200b', '');

async function chat(page) {
  const button = page.getByRole('button', { name: /^(Open chat|Chat)/i }).first();
  await composer(page).filter({visible:true}).or(button).first().waitFor({state:'visible'});
  if (!(await composer(page).isVisible())) await button.click();
  await composer(page).waitFor({ state: 'visible', timeout: 20_000 });
}

// QA-417 from Page .820 acceptance/reload-place.spec.ts, using the paired installed release.
const {expect} = require('playwright/test');
const {randomUUID} = require('node:crypto');
const {writeFileSync} = require('node:fs');
const {join} = require('node:path');
const {execFileSync} = require('node:child_process');
const WORDS = 'A sentence that fills the page a little more. '.repeat(6);
const SIZE = 60;

/** A picture that is higher than a phone is wide. */
async function drawing(page) {
  const data = await page.evaluate(() => {
    const canvas = document.createElement('canvas');
    canvas.width = 640;
    canvas.height = 480;
    canvas.getContext('2d').fillRect(0, 0, 640, 240);
    return canvas.toDataURL('image/png').split(',')[1];
  });
  return Buffer.from(data, 'base64');
}

/** Records, per frame, how deep the window was once the page had something to read. */
async function watchFrames(page) {
  await page.addInitScript(() => {
    const depths = [];
    Object.assign(window, { depths });
    const step = () => {
      if (document.querySelector('[data-block-id]')) depths.push(Math.round(scrollY));
      requestAnimationFrame(step);
    };
    requestAnimationFrame(step);
  });
}

/** While `late-pictures` is set, a picture reaches the page 1.5 s after its text; it counts them. */
async function latePictures(page) {
  await page.addInitScript(() => {
    const set = Element.prototype.setAttribute;
    Element.prototype.setAttribute = function (name, value) {
      const count = sessionStorage.getItem('late-pictures');
      if (count === null || name !== 'src' || !(this instanceof HTMLImageElement))
        return set.call(this, name, value);
      setTimeout(() => {
        set.call(this, name, value);
        sessionStorage.setItem('late-pictures', String(Number(count) + 1));
      }, 1_500);
    };
  });
}

/** The height of the document has stood still for a while. */
async function settle(page) {
  let before = -1;
  let same = 0;
  await expect
    .poll(
      async () => {
        const now = await page.evaluate(() => document.documentElement.scrollHeight);
        same = now === before ? same + 1 : 0;
        before = now;
        return same;
      },
      { intervals: [100], timeout: 20_000 },
    )
    .toBeGreaterThanOrEqual(8);
}

const steps = {
  async place({device,origin,root,shot}) {
    const page = await devices[device].context.newPage();
    let stage='open';
    const faults=[];
    page.on('response', r=>{if (r.status()>=400) faults.push(r.status());});
    page.on('pageerror', e=>faults.push(e.name));

    try {
      const {width,height} = page.viewportSize();
      const machine = JSON.parse(execFileSync('tmt',['remote','status','--machine','--json'],{encoding:'utf8',timeout:15000}));
      if (!machine.path || !machine.path.startsWith('/r/')) throw Error('Missing machine path');
      const door = {origin,mounts:origin+machine.path+'/x/'};
      const world = {root};
      const colab = async (...args) => JSON.parse(execFileSync('tmt',['page',...args,'--json'],{encoding:'utf8',timeout:30000}));
      page.setDefaultTimeout(20000);
      const plan = await colab('create', '--title', 'Plan', '--no-open', '--structured');
      const picture = join(world.root, 'picture.png');
      writeFileSync(picture, await drawing(page));
      const { attachment } = await colab('attachment', 'attach', plan.pageId, picture);
      const src = `colab-attachment:${attachment.attachmentId}`;
      const ids = Array.from({ length: SIZE }, () => randomUUID());
      const batch = join(world.root, 'plan.json');
      writeFileSync(
        batch,
        JSON.stringify(
          ids.map((id, n) => ({
            op: 'insert',
            id,
            ...(n % 6 === 3
              ? { type: 'image', props: { images: [{ src, alt: `Picture ${n}` }] } }
              : { type: 'paragraph', text: `Plan ${n}. ${WORDS}` }),
          })),
        ),
      );
      await colab('block', 'batch', plan.pageId, '--file', batch);
      const html = join(world.root, 'article.html');
      writeFileSync(
        html,
        `<h1>Article</h1>${Array.from({ length: 50 }, (_, n) => `<p id="p${n}">Passage ${n}. ${WORDS}</p>`).join('')}`,
      );
      const article = await colab(
        'create',
        '--title',
        'Article',
        '--no-open',
        '--html',
        '--reason',
        'A long HTML page',
        '--file',
        html,
      );

      const at = new URL(plan.path, door.origin).href;
      const depth = () => page.evaluate(() => Math.round(scrollY));
      const held = page.locator(`[data-block-id="${ids[20]}"]`);
      const top = async () => (await held.boundingBox()).y;
      const last = page.locator(`[data-block-id="${ids[SIZE - 1]}"]`);
      const wheelTo = async (target) => {
        await page.mouse.move(width / 2, height / 2);
        await expect
          .poll(async () => {
            const away = (await top()) - target;
            if (Math.abs(away) > 60) await page.mouse.wheel(0, away);
            return Math.abs(away);
          })
          .toBeLessThanOrEqual(60);
        await settle(page);
      };

      await page.goto(at);
      await expect(last).toBeAttached();
      await settle(page);
      expect(await depth()).toBe(0);
      await wheelTo(120);
      const left = { depth: await depth(), top: await top() };
      expect(left.depth).toBeGreaterThan(height);

      const measurements = {left, reloads:[]};
      stage='reload';
      await watchFrames(page);
      await latePictures(page);
      // Twice: the place is also kept when nothing was scrolled in between.
      for (const time of ['first', 'second']) {
        await page.reload();
        await expect(last).toBeAttached();
        await settle(page);
        expect(Math.abs((await top()) - left.top), `${time} reload`).toBeLessThanOrEqual(2);
        expect(Math.abs((await depth()) - left.depth), `${time} reload`).toBeLessThanOrEqual(2);
        const depths = await page.evaluate(
          () => window.depths,
        );
        measurements.reloads.push({depth: await depth(),top: await top(),frames:depths.length,min:Math.min(...depths)});
        expect(depths.length).toBeGreaterThan(0);
        expect(
          depths.filter((y) => y < height),
          `${time} reload: frames near the top`,
        ).toEqual([]);
      }

      await page.screenshot({path:shot,animations:'disabled'});
      stage='pictures';
      // Pictures that come after the text do not carry the reader away.
      await page.evaluate(() => sessionStorage.setItem('late-pictures', '0'));
      await page.reload();
      await expect(last).toBeAttached();
      const late = () => page.evaluate(() => Number(sessionStorage.getItem('late-pictures')));
      await expect.poll(late).toBeGreaterThan(0);
      await settle(page);
      expect(Math.abs((await top()) - left.top), 'late pictures').toBeLessThanOrEqual(2);
      await page.evaluate(() => sessionStorage.removeItem('late-pictures'));

      stage='fresh';
      // A new visit to the same address starts at the top, and so does its own reload there.
      await page.goto('about:blank');
      await page.goto(at);
      await expect(last).toBeAttached();
      await settle(page);
      expect(await depth()).toBe(0);
      await page.reload();
      await expect(last).toBeAttached();
      await settle(page);
      expect(await depth()).toBe(0);

      stage='anchor';
      // An address that names a block opens at the block again, wherever the reader went.
      await wheelTo(120);
      await page.goto('about:blank');
      await page.goto(`${at}#anchor=block-${ids[40]}`);
      const named = page.locator(`[data-block-id="${ids[40]}"]`);
      await expect(named).toBeInViewport();
      await settle(page);
      await page.mouse.move(width / 2, height / 2);
      await page.mouse.wheel(0, -2 * height);
      await expect(named).not.toBeInViewport();
      expect(page.url()).toContain(`block-${ids[40]}`);
      await page.reload();
      await expect(named).toBeInViewport();

      stage='owner';
      // An owner route has the page itself in its fragment, which is no place in it.
      const { spaceId } = await colab('show', plan.pageId);
      await page.goto('about:blank');
      await page.goto(`${door.mounts}colab/#space=${spaceId}&path=%2Fpages%2F${plan.pageId}`);
      await expect(last).toBeAttached();
      await settle(page);
      expect(await depth()).toBe(0);
      await wheelTo(120);
      const routed = await top();
      await page.reload();
      await expect(last).toBeAttached();
      await settle(page);
      expect(Math.abs((await top()) - routed), 'owner route').toBeLessThanOrEqual(2);

      stage='html';
      // A page of HTML.
      await page.goto(new URL(article.path, door.origin).href);
      const passage = page.frameLocator('.frame-host iframe').locator('#p30');
      await expect(passage).toBeAttached();
      await settle(page);
      await page.mouse.move(width / 2, height / 2);
      await page.mouse.wheel(0, 1_200);
      await expect.poll(depth).toBe(1_200);
      await page.reload();
      await expect(passage).toBeAttached();
      await settle(page);
      expect(await depth()).toBe(1_200);

      return {ok:true,measurements};
    } catch (e) {
      await page.screenshot({path:shot.replace('.png','-failure.png')}).catch(()=>{});
      const state = await page.evaluate(()=>({blocks:document.querySelectorAll('[data-block-id]').length, y:scrollY, text:document.body.innerText.slice(0,170)})).catch(()=>null);
      return {ok:false,stage,state,faults:faults.slice(-10),error:String(e).slice(0,500)};
    } finally { await page.close(); }
  },

  async pair({ device, link, profile, phone }) {
    const size = phone ? { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true } : { viewport: { width: 1440, height: 900 } };
    const context = await chromium.launchPersistentContext(profile, { headless: true, ...size });
    const page = await context.newPage();
    devices[device] = { context, page, loads: 0 };
    await page.goto(link);
    const submit = page.locator('form#pair').getByRole('button', { name: 'Pair', exact: true });
    await submit.click({ trial: true, timeout: 30_000 }); // It is enabled last; text typed before that is lost.
    await page.fill('#name', device);
    await submit.click();
    await page.locator('#words').waitFor({ state: 'visible' });
    return { words: await page.locator('#words').textContent() };
  },
  async paired({ device }) {
    const status = devices[device].page.locator('#status:is([data-state="paired"], [data-state="blocked"])');
    await status.waitFor({ timeout: 30_000 });
    return { state: await status.getAttribute('data-state') };
  },
  async phonePanel({address,words,draft,shots}) {
    const {context,page}=devices.phone;
    const control=await context.newPage();
    const result={};
    async function record(tab,name,open) {
      const text=tab.getByText(words,{exact:true}).first();
      await text.waitFor({state:'visible'});
      await settle(tab);
      const panel=tab.getByTestId('chat-panel');
      const visible=await panel.isVisible();
      result[name]={visible,remembered:await tab.evaluate(()=>sessionStorage.getItem('tmt:colab:side-panel'))};
      await tab.screenshot({path:shots+'/phone-'+name+'.png',animations:'disabled'});
      expect(visible).toBe(open);
      if (!open) await text.click({trial:true,timeout:6000});
    }
    try {
      await control.goto(address);
      await record(control,'never-opened',false);
      await page.goto(address);
      await record(page,'closed-draft',false);
      await chat(page);
      await expect.poll(()=>written(page)).toContain(draft);
      await page.reload();
      await expect.poll(()=>written(page)).toContain(draft);
      await record(page,'open-draft',true);
      await page.keyboard.press('Escape');
      await expect(page.getByTestId('chat-panel')).toBeHidden();
      await page.reload();
      await record(page,'closed-again',false);
      return {ok:true,result};
    } catch(e) {return {ok:false,result,error:String(e).slice(0,400)};}
    finally {await control.close();}
  },
  async dismiss({device}) {
    const {page}=devices[device];
    await page.keyboard.press('Escape');
    await page.getByTestId('chat-panel').waitFor({state:'hidden',timeout:5000});
    return {ok:true};
  },
  // Install listeners before navigation and finish evidence collection before the next alias opens.
  async topicVisit(command) {
    const {page} = devices[command.device];
    const {failure, expectedPath, title, excluded} = command;
    const clean = value => String(value)
      .replace(/(?:https?|wss?):\/\/[^\s]+/gi, '[url]')
      .replace(/(?:authorization|cookie|token|secret|password|bearer)\b.*/gi, '[redacted]')
      .replace(/[A-Za-z0-9_-]{32,}/g, '[redacted]');
    const lines = [];
    const record = (kind, text) => {
      if (lines.length >= 200) lines.shift();
      lines.push(new Date().toISOString() + ' ' + kind + ' ' + clean(text).slice(0, 2000));
    };
    const message = msg => record(msg.type(), msg.text());
    const exception = error => record('pageerror', error.stack || error.message);
    page.on('console', message);
    page.on('pageerror', exception);
    try {
      const seen = await steps.visit(command);
      if (!seen.ok || seen.path !== expectedPath) throw Error('Wrong topic route');
      if (!seen.body.includes(title) || excluded.some(text => seen.body.includes(text)))
        throw Error('Wrong topic contents');
      return {ok:true};
    } catch (error) {
      const reason = clean(error).slice(0, 1500);
      const path = new URL(page.url()).pathname;
      const route = /^\/page\/T-[A-Z0-9]+$/.test(path) ? path : '[other route]';
      const [shot, body] = await Promise.allSettled([
        page.screenshot({path:failure+'.png', timeout:5000}),
        page.locator('body').innerText({timeout:3000}),
      ]);
      const report = [
        'Expected '+expectedPath, 'Observed '+route, reason,
        shot.status === 'fulfilled' ? 'Screenshot saved' : 'Screenshot failed: '+clean(shot.reason),
        'Visible text', clean(body.status === 'fulfilled' ? body.value : body.reason),
        'Console and page errors (last 200)', ...lines,
      ];
      writeFileSync(failure+'.txt', report.join('\n')+'\n');
      return {ok:false,error:reason+' (see '+failure.split('/').pop()+'.txt)'};
    } finally {
      page.off('console', message);
      page.off('pageerror', exception);
    }
  },
  async visit({device,address,words,theme,shot}) {
    const {page}=devices[device];
    await page.emulateMedia({colorScheme:theme});
    await page.goto(address);
    await page.getByText(words,{exact:true}).first().waitFor({state:'visible',timeout:12000});
    const panel = page.getByTestId('chat-panel');
    if (await panel.isVisible()) {
      await page.keyboard.press('Escape');
      await panel.waitFor({state:'hidden', timeout:5000});
    }
    await page.getByText(words,{exact:true}).first().click({trial:true,timeout:6000});
    await page.evaluate(() => document.fonts.ready.then(() => true));
    if (shot) await page.screenshot({path:shot,animations:'disabled'});
    const path = new URL(page.url()).pathname;
    return {ok:path.startsWith('/page/'),path,body:await page.locator('body').innerText()};
  },
  async reload({device,words}) {
    await devices[device].page.reload();
    return steps.look({device,words});
  },
  async open({ device, address, words }) {
    const { page } = devices[device];
    await page.goto(address);
    return steps.look({ device, words });
  },
  /** What the person sees now. It loads nothing. */
  async look({ device, words, seconds = 30 }) {
    const { page } = devices[device];
    const seen = await page.getByText(words).first().waitFor({ timeout: seconds * 1000 }).then(() => true, () => false);
    return { seen, address: page.url(), title: await page.title(), text: await page.locator('body').innerText() };
  },
  async draft({ device, text }) {
    const { page } = devices[device];
    await chat(page);
    await composer(page).pressSequentially(text, { delay: 20 });
    await page.waitForTimeout(1500); // A person stops typing; the app keeps the draft by itself.
    return { draft: await written(page) };
  },
  async drafted({ device, text }) {
    const { page } = devices[device];
    await chat(page);
    const end = Date.now() + 15_000;
    while (!(await written(page)).includes(text) && Date.now() < end) await page.waitForTimeout(200);
    return { draft: await written(page) };
  },
  async send({ device }) {
    await composer(devices[device].page).press('Enter');
    return {};
  },
  async picture({ device, file }) {
    await devices[device].page.screenshot({ path: file });
    return {};
  },
};

(async () => {
  for await (const line of readline.createInterface({ input: process.stdin })) {
    const command = JSON.parse(line);
    const answer = await steps[command.do](command).catch((error) => ({ error: String(error).slice(0, 1500) }));
    process.stdout.write(`${JSON.stringify(answer)}\n`);
  }
  for (const { context } of Object.values(devices)) await context.close();
})();
