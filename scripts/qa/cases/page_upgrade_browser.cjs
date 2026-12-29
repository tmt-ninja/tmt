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

const steps = {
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
  async dismiss({device}) {
    const {page}=devices[device];
    await page.keyboard.press('Escape');
    await page.getByTestId('chat-panel').waitFor({state:'hidden',timeout:5000});
    return {ok:true};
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
