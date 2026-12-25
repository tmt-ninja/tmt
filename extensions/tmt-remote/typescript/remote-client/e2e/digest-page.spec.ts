import { expect, test, type Locator, type Page } from '@playwright/test';
import { mkdtemp, readFile, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { build } from 'vite';

// This hand-calculated public report is also checked by Digest's native test.
test('provider usage renders native records independently of prices and allowance', async ({
  page,
}, info) => {
  const vectors = JSON.parse(
    await readFile(
      new URL('../../../../tmt-digest/contracts/vectors/usage-report-v1.json', import.meta.url),
      'utf8',
    ),
  );
  const fixture = vectors.cases[1].expected;
  fixture.usage.providers.push({
    driver: 'pi',
    totals: { input: 0, output: 0, cached: 0 },
    seats: [],
    partialSeats: 0,
    inputCost: { usdMicros: 0 },
    costUnavailable: [],
  });
  await page.addInitScript((doc) => {
    window.digestProviderDocument = doc;
  }, fixture);
  const errors = await open(page, '?provider-fixture');
  const card = page.locator('#digest-provider-usage');
  await expect(card.getByRole('heading')).toHaveText('Provider usage');
  await expect(card.locator('tbody tr')).toHaveCount(4);
  await expect(card.locator('tbody tr').first()).toContainText('Codex');
  const agy = card.locator('tbody tr').filter({ has: page.locator('th [title="agy"]') });
  await expect(agy).toContainText('$0.00015');
  await expect(agy.getByRole('cell').first()).toHaveText('100');
  await expect(card.getByRole('rowheader', { name: 'pi', exact: true })).toHaveCount(0);
  await expect(
    card.getByRole('rowheader', { name: 'future-provider-with-a-long-name' }),
  ).toBeVisible();
  await expect(card).toContainText('A recorded model has no list price.');
  await expect(card).toContainText('Input cost estimate (list price)');
  await expect(card).toContainText(fixture.pricing.version);
  const shares = page.locator('#digest-shares');
  const modelRows = shares.locator('#digest-shares-models .digest-share');
  const seatRow = (name: string) =>
    shares.locator('#digest-shares-seats .digest-share').filter({ hasText: name });
  await expect(seatRow('claude-seat')).toContainText('$0.00582');
  await expect(seatRow('codex-a')).toContainText('at least $0.0332');
  await expect(seatRow('retired-seat (retired)')).toContainText(
    'Cost unknown. A model has no list price.',
  );
  await expect(modelRows.filter({ hasText: 'gpt-6-astra' })).toContainText(
    '2,300 tokens · at least $0.026 · 66.1% of priced cost',
  );
  await expect(shares.locator('.digest-share-cost')).toContainText('Excluded: future-model.');
  await shares.getByText(/^Other \(1 model\):/).press('Enter');
  await expect(modelRows.filter({ hasText: 'future-model' })).toContainText('No price');
  // Every provider with recorded usage has an allowance card (#6751 A); agy reports no window, so
  // its card says so beside its usage, with no meter and never 0%.
  const agyCard = page.locator('#digest-provider-agy');
  // One sentence says it, with the heading's name form; no second label beside the name.
  await expect(agyCard.locator('.digest-provider-label')).toHaveText(/^○\s*Agy$/);
  await expect(agyCard).toContainText('No allowance reported by Agy.');
  await expect(agyCard.locator('.digest-provider-usage')).toContainText(
    'tokens in the last 7 days',
  );
  await expect(agyCard.locator('.tmt-ui-meter')).toHaveCount(0);
  await expect(agyCard).not.toContainText('%');
  await expect(agyCard.locator('.digest-provider-symbol')).toHaveText('○');
  // The name keeps the heading size of a card with a meter; only the percent is small.
  const nameSize = (id: string) =>
    page
      .locator(
        `#digest-provider-${id} > .digest-provider-label strong, #digest-provider-${id} > .digest-provider .digest-provider-label strong`,
      )
      .first()
      .evaluate((node) => getComputedStyle(node).fontSize);
  expect(await nameSize('agy')).toBe(await nameSize('codex'));
  for (const width of [1440, 390])
    for (const colorScheme of ['light', 'dark'] as const) {
      await page.setViewportSize({ width, height: 1000 });
      await page.emulateMedia({ colorScheme });
      await card.scrollIntoViewIfNeeded();
      expect(
        await page.evaluate(
          () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
        ),
      ).toBeLessThanOrEqual(0);
      await card.getByRole('region').focus();
      await expect(card.getByRole('region')).toHaveCSS('outline-style', 'solid');
      if (width === 1440) {
        const bodyFont = await card
          .locator('tbody th')
          .first()
          .evaluate((node) => getComputedStyle(node).fontFamily);
        await expect(card.locator('tbody tr').last().locator('td').nth(3)).toHaveCSS(
          'font-family',
          bodyFont,
        );
        await expect(agy.locator('td').last()).toHaveCSS('font-family', bodyFont);
        await expect(agy.locator('td').last()).toHaveCSS('white-space', 'nowrap');
      }
      const dir = process.env.DIGEST_CAPTURE_DIR;
      if (dir) {
        for (const [key, panel] of [
          ['providers', card],
          ['shares', shares],
        ] as const)
          await panel.screenshot({
            path: path.join(dir, `pricing-v2-${key}-${width}-${colorScheme}.png`),
            animations: 'disabled',
          });
      }
      const file = info.outputPath(`provider-usage-${width}-${colorScheme}.png`);
      await page.screenshot({ path: file, fullPage: true, animations: 'disabled' });
      await info.attach(`provider-usage-${width}-${colorScheme}`, {
        path: file,
        contentType: 'image/png',
      });
    }
  await page.getByRole('tab', { name: '7d', exact: true }).click();
  await expect(card).toContainText('$0.00015');
  await page.evaluate(() => {
    window.digestProviderDocument.usage.providers![2]!.inputCost = { usdMicros: -1 };
    window.digestProviderDocument.usage.providers![3]!.costUnavailable = ['constructor'];
    const seats = window.digestProviderDocument.usage.seats;
    Object.assign(
      seats.find(({ name }) => name === 'claude-seat')!,
      {
        cost: { usdMicros: 0, lowerBound: false },
      },
    );
    Object.assign(
      seats.find(({ name }) => name === 'codex-a')!,
      {
        cost: { usdMicros: -1, lowerBound: false },
        costUnavailable: ['class_price_missing', 'unsafe_cost'],
      },
    );
    Object.assign(
      seats.find(({ name }) => name === 'codex-b')!,
      {
        cost: null,
        costUnavailable: ['unattributed', 'constructor'],
      },
    );
  });
  await page.getByRole('tab', { name: '30d', exact: true }).click();
  await expect(card.locator('tbody tr')).toHaveCount(4);
  await expect(card.locator('tbody tr').first()).toContainText('Codex');
  await expect(card).toContainText('The cost evidence could not be read.');
  await expect(card).toContainText('constructor');
  await expect(card).not.toContainText('function Object');
  await expect(seatRow('claude-seat')).toContainText('tokens · $0.00');
  await expect(seatRow('codex-a')).toContainText(
    'Cost unknown. A token type has no list price. The cost exceeds the supported range.',
  );
  await expect(seatRow('codex-b')).toContainText(
    'Cost unknown. Some tokens have no recorded model. The report could not estimate the cost.',
  );
  await page.evaluate(() => {
    window.digestProviderDocument.usage.providers![2]!.inputCost = { usdMicros: 26000 };
    window.digestProviderDocument.pricing!.basis = 'unsupported';
  });
  await page.getByRole('tab', { name: '24h', exact: true }).click();
  await expect(card.locator('tbody tr')).toHaveCount(4);
  await expect(card).toContainText('The pricing basis or version was not reported.');
  await expect(seatRow('claude-seat')).toContainText(
    'Cost unknown. The list-price basis or version is unavailable.',
  );
  await page.evaluate(() => {
    const doc = window.digestProviderDocument;
    Object.assign(doc.usage, {
      seats: [],
      unavailable: [],
      lines: [],
      providers: [],
      providerUnattributed: { input: 0, output: 0, cached: 0 },
    });
    Object.assign(doc, {
      limits: [],
      limitsUnavailable: [],
      window: null,
      credits: null,
      exchange: {
        sinceMs: doc.observedAtMs - 86_400_000,
        observedAtMs: doc.observedAtMs,
        pairs: [],
        bySender: [],
        byRecipient: [],
      },
    });
  });
  await page.getByRole('tab', { name: '7d', exact: true }).click();
  await expect(card).toContainText('No attributed provider usage was recorded');
  await expect(page.locator('#digest-allowance')).toContainText('No weekly allowance observations');
  await expect(page.locator('.digest-provider-group')).toHaveCount(0);
  await page.evaluate(() => {
    delete window.digestProviderDocument.usage.providers;
  });
  await page.getByRole('tab', { name: '30d', exact: true }).click();
  await expect(card).toContainText('Provider usage is unavailable');
  expect(errors).toEqual([]);
});

const assets = new URL('../../../assets/', import.meta.url);
// Intercepted pages need the same trustworthy WebCrypto context as the real loopback door.
// Digest is served on its own machine only, so the origin is loopback: a secure context over HTTP.
const origin = 'http://digest.localhost';
let harness = '';
let page_html = '';
let css = '';
let root = '';
let shell_harness = '';
let shell_html = '';

test.beforeAll(async () => {
  root = await mkdtemp(path.join(tmpdir(), 'digest-page-'));
  await build({
    root: new URL('..', import.meta.url).pathname,
    logLevel: 'silent',
    build: {
      outDir: root,
      emptyOutDir: true,
      minify: false,
      lib: {
        entry: new URL('./digest-harness.ts', import.meta.url).pathname,
        formats: ['es'],
        fileName: () => 'harness.js',
      },
      rollupOptions: { output: { inlineDynamicImports: true } },
    },
  });
  harness = await readFile(path.join(root, 'harness.js'), 'utf8');
  // The whole web app with the sample source swapped in for the product one.
  const sample = new URL('./digest-sample-source.ts', import.meta.url).pathname;
  await build({
    root: new URL('..', import.meta.url).pathname,
    logLevel: 'silent',
    plugins: [
      {
        name: 'digest-sample-source',
        enforce: 'pre',
        resolveId(source, importer) {
          if (
            source === './digest-source.js' &&
            /\/src\/(digest-page|shell-app)\.ts$/.test(importer ?? '')
          )
            return sample;
        },
      },
    ],
    build: {
      outDir: root,
      emptyOutDir: false,
      minify: false,
      lib: {
        entry: new URL('./shell-harness.ts', import.meta.url).pathname,
        formats: ['es'],
        fileName: () => 'shell-harness.js',
      },
      rollupOptions: { output: { inlineDynamicImports: true } },
    },
  });
  shell_harness = await readFile(path.join(root, 'shell-harness.js'), 'utf8');
  shell_html = (await readFile(new URL('shell.html', assets), 'utf8')).replace(
    '<script type="module" src="/sdk/shell.js"></script>',
    '<script type="module" src="/shell-harness.js"></script>',
  );
  // The door serves the leaf's static CSS then the pages' own, as one sheet.
  css =
    (await readFile(
      new URL('../../../../../design/browser-ui/generated/static.css', import.meta.url),
      'utf8',
    )) + (await readFile(new URL('pages.css', assets), 'utf8'));
  page_html = (await readFile(new URL('digest.html', assets), 'utf8')).replace(
    '<script type="module" src="/sdk/shell.js"></script>',
    '<script type="module" src="/harness.js"></script>',
  );
});
test.afterAll(async () => root && rm(root, { recursive: true, force: true }));

async function open(
  page: Page,
  query = '',
  size = { width: 1280, height: 900 },
  readFailed = false,
) {
  await page.setViewportSize(size);
  await page.route(`${origin}/**`, (route) => {
    const url = new URL(route.request().url());
    if (readFailed && url.pathname === '/sdk/mount')
      return route.fulfill({ json: { address: origin } });
    if (readFailed && url.pathname.startsWith('/x/-/'))
      return route.fulfill({
        json: { version: 1, observedAtMs: 1, state: 'unavailable', reason: 'read_failed' },
      });
    if (url.pathname === '/harness.js')
      return route.fulfill({ contentType: 'text/javascript', body: harness });
    if (url.pathname === '/shell-harness.js')
      return route.fulfill({ contentType: 'text/javascript', body: shell_harness });
    if (url.pathname === '/sdk/pages.css')
      return route.fulfill({ contentType: 'text/css', body: css });
    return route.fulfill({ contentType: 'text/html', body: page_html });
  });
  const errors: string[] = [];
  page.on('pageerror', (error) => errors.push(String(error)));
  await page.goto(`${origin}/digest/${query}`);
  return errors;
}

async function openShell(page: Page, size: { width: number; height: number }, query = '') {
  await page.setViewportSize(size);
  await page.route(`${origin}/**`, (route) => {
    const url = new URL(route.request().url());
    if (url.pathname === '/shell-harness.js')
      return route.fulfill({ contentType: 'text/javascript', body: shell_harness });
    if (url.pathname === '/sdk/pages.css')
      return route.fulfill({ contentType: 'text/css', body: css });
    if (url.pathname.endsWith('.js') || url.pathname.endsWith('.css'))
      return route.fulfill({ status: 404, body: '' });
    return route.fulfill({ contentType: 'text/html', body: shell_html });
  });
  const errors: string[] = [];
  page.on('pageerror', (error) => errors.push(String(error)));
  await page.goto(`${origin}/digest/${query}`);
  await expect(page.locator('#digest-sections .digest-card').first()).toBeVisible();
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Digest');
  await expect(page.locator('.root-title-row')).toHaveCount(0);
  await expect(page).toHaveTitle('Digest · TMT');
  return errors;
}

for (const [name, size] of [
  ['1440', { width: 1440, height: 900 }],
  ['390', { width: 390, height: 844 }],
] as const) {
  test(`in the app shell at ${name}px the page has the pill, the header and the shell's width`, async ({
    page,
  }, testInfo) => {
    const errors = await openShell(page, size);
    await expect(page.getByRole('heading', { level: 1 })).toHaveText('Digest');
    await expect(page.locator('.root-title-row')).toHaveCount(0);
    await expect(page).toHaveTitle('Digest · TMT');
    // At every width the bar's pill names Digest and opens the floating menu, which takes no part
    // of the page while closed (#7026).
    await expect(page.getByRole('button', { name: 'tmt · Digest', exact: true })).toBeVisible();
    await expect(page.getByRole('navigation', { name: 'TMT', exact: true })).toBeHidden();
    const title = page.getByRole('heading', { name: 'Digest', level: 1, exact: true });
    const range = page.getByRole('tablist', { name: 'Range' });
    await expect(range.getByRole('tab')).toHaveText(['24h', '7d', '30d']);
    const pill = (await page
      .getByRole('button', { name: 'tmt · Digest', exact: true })
      .boundingBox())!;
    const heading = (await title.boundingBox())!;
    const tabs = (await range.boundingBox())!;
    const main = (await page.locator('main.digest').boundingBox())!;
    const bar = (await page.locator('.tmt-ui-shell-bar').boundingBox())!;
    expect(heading.x).toBe(main.x);
    const width = await page.locator('#digest-sections').evaluate((node) => node.clientWidth);
    const sectionSpacing = await page
      .locator('#digest-sections .tmt-ui-section-heading + .digest-subtitle')
      .evaluateAll((subtitles) =>
        subtitles.map((subtitle) => {
          const head = subtitle.previousElementSibling!;
          const headBox = head.getBoundingClientRect();
          const subtitleBox = subtitle.getBoundingClientRect();
          return {
            section: head.id,
            distance: subtitleBox.top - headBox.bottom,
            headingLineHeight: getComputedStyle(head).lineHeight,
            headingMargin: getComputedStyle(head).marginBlockEnd,
            rowGap: getComputedStyle(subtitle.parentElement!).rowGap,
          };
        }),
      );
    expect(sectionSpacing.map(({ section }) => section)).toEqual(
      expect.arrayContaining([
        'digest-allowance-title',
        'digest-shares-title',
        'digest-trend-title',
      ]),
    );
    for (const spacing of sectionSpacing) expect(spacing.distance, JSON.stringify(spacing)).toBe(4);
    await testInfo.attach('digest-section-spacing.json', {
      body: JSON.stringify(sectionSpacing, null, 2),
      contentType: 'application/json',
    });
    if (name === '1440') {
      expect(heading.y - pill.y - pill.height).toBe(24);
      expect(tabs.y).toBe(heading.y);
      expect(tabs.height).toBe(pill.height);
      expect(tabs.x + tabs.width).toBe(main.x + main.width);
      await expect(page.locator('[data-shell-head-row] #usage-ranges')).toBeVisible();
      expect(width).toBe(960);
      // Only the observed provider has a card; the token chart still sits beside the ranking.
      const beside = async (left: string, right: string) => {
        const a = (await page.locator(left).boundingBox())!;
        const b = (await page.locator(right).boundingBox())!;
        expect(b.x, `${right} beside ${left}`).toBeGreaterThan(a.x + a.width - 1);
        expect(Math.abs(b.y - a.y), `${right} on the same row`).toBeLessThan(2);
      };
      await expect(page.locator('.digest-provider-group')).toHaveCount(1);
      await beside('#digest-tokens .digest-token-chart', '#digest-ranking');
      const tokens = (await page.locator('#digest-tokens').boundingBox())!;
      const messages = (await page.locator('#digest-exchange').boundingBox())!;
      expect(messages.y).toBeGreaterThanOrEqual(tokens.y + tokens.height);
      expect(Math.abs(messages.width - tokens.width)).toBeLessThan(1);
    } else {
      await expect(page.locator('[data-shell-head-row] h1')).toHaveText('Digest');
      await expect(page.locator('.tmt-ui-topbar-actions #usage-ranges')).toBeVisible();
      expect(Math.round((tabs.y + tabs.height / 2) * 64)).toBe((pill.y + pill.height / 2) * 64);
      expect(heading.y).toBe(bar.y + bar.height);
      expect(heading.y - (pill.y + pill.height)).toBeGreaterThanOrEqual(8);
      expect(heading.width).toBe(main.width);
      // One observed provider fits its slot without an invented next-provider card.
      const first = (await page.locator('#digest-provider-codex').boundingBox())!;
      const viewport = (await page.locator('.digest-provider-groups').boundingBox())!;
      expect(first.x + first.width).toBeLessThanOrEqual(viewport.x + viewport.width + 1);
    }
    const overflow = await page.evaluate(
      () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
    );
    expect(overflow).toBeLessThanOrEqual(0);
    if (name === '390') {
      await page.getByRole('tab', { name: '30d' }).click();
      await expect(page.locator('#digest-tokens .digest-total-label')).toContainText('30d');
      const fits = await page.evaluate(
        () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
      );
      expect(fits).toBeLessThanOrEqual(0);
      await page.getByRole('tab', { name: '24h' }).click();
      await expect(page.locator('#digest-tokens .digest-total-label')).toContainText('24h');
      await expect(page.locator('#digest-activity')).toHaveCount(0);
    }
    // Keep the heading proof in the existing CI test-results artifact without an opt-in run.
    for (const colorScheme of ['light', 'dark'] as const) {
      await page.emulateMedia({ colorScheme });
      await page.evaluate(() =>
        Promise.all(
          document
            .getAnimations()
            .filter((animation) => animation instanceof CSSTransition)
            .map((animation) => animation.finished.catch(() => undefined)),
        ),
      );
      const file = `digest-shell-${name}-${colorScheme}.png`;
      const capture = process.env.DIGEST_CAPTURE_DIR
        ? path.join(process.env.DIGEST_CAPTURE_DIR, file)
        : testInfo.outputPath(file);
      await page.screenshot({ path: capture, fullPage: true });
      await testInfo.attach(file, { path: capture, contentType: 'image/png' });
    }
    expect(errors).toEqual([]);
  });
}

test('hovering a large-fleet plot names the six leading seats and neutral Other', async ({
  page,
}) => {
  await open(page, '?seats=24');
  const plot = page.locator('#digest-tokens .tmt-ui-chart-plot');
  const tip = page.locator('#digest-tokens .tmt-ui-chart-tip');
  await expect(tip).toBeHidden();
  // The coverage banner leads the page (#6751 F), so the plot may start below the fold.
  await plot.scrollIntoViewIfNeeded();
  const box = (await plot.boundingBox())!;
  await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
  await expect(tip).toBeVisible();
  await expect(tip.locator('.tmt-ui-chart-tip-row')).toHaveCount(7);
  await expect(tip).toContainText('Other');
  const fills = await tip
    .locator('.tmt-ui-chart-swatch')
    .evaluateAll((nodes) => nodes.map((node) => getComputedStyle(node).backgroundColor));
  expect(new Set(fills).size).toBe(7);
  await page.mouse.move(box.x - 40, box.y - 40);
  await expect(tip).toBeHidden();
});

test('the sample report paints every card once, in the reference order, with the sample badge', async ({
  page,
}) => {
  const errors = await open(page);
  await expect(page.locator('#digest-sections .digest-card')).toHaveCount(9);
  const head = page.locator('.digest-head');
  await expect(head.getByRole('heading', { name: 'Digest', level: 2 })).toBeVisible();
  await expect(head.getByRole('tablist', { name: 'Range' })).toBeVisible();
  const seats = page.locator('#digest-ranking .digest-seats-head');
  await expect(seats.getByRole('heading', { name: 'Seats', level: 3 })).toBeVisible();
  await expect(seats.getByRole('tablist', { name: 'Seat order' })).toBeVisible();
  // With the summaries first, the partial-coverage note still leads the detailed analysis.
  await expect(page.locator('#digest-sections > :first-child')).toHaveId('digest-summary');
  await expect(page.locator('#digest-summary + section')).toHaveId('digest-coverage');
  await expect(page.locator('#digest-coverage h2')).toHaveText(
    '1 of 6 seats covers only part of this range. Totals are lower bounds.',
  );
  await expect(page.locator('#digest-sections .digest-card h2')).toHaveCount(0);
  const headings = await page.locator('#digest-sections > .tmt-ui-section h2').allTextContents();
  expect(headings).toEqual([
    'Allowance',
    'Provider usage',
    'Token usage',
    'Usage share',
    'Trend',
    'Messages between seats',
    'Wake-ups by member',
    'What Digest saved',
    'Data coverage',
  ]);
  await expect(page.locator('#usage-badge')).toHaveText('Sample data');
  await expect(page.locator('#usage-note')).toContainText('Usage preview');
  // Questions the usage read cannot answer: one row each with a badge, never a zero or a chart.
  await expect(page.locator('#digest-missing .digest-gap dt')).toHaveText([
    'Throughput',
    'Gates and queue',
    'Cost per merged PR',
    'Machine load',
  ]);
  await expect(page.locator('#digest-missing .digest-gap dd')).toHaveText([
    'Not connected',
    'Not connected',
    'Not connected',
    'Not connected',
  ]);
  await expect(page.locator('#digest-missing .tmt-ui-chart')).toHaveCount(0);
  // The method sits collapsed at the bottom of the coverage card.
  const method = page.locator('#digest-method');
  await expect(method).not.toHaveAttribute('open', '');
  await method.locator('summary').click();
  await expect(method.locator('p').first()).toBeVisible();
  // The legend rows use the same series hues as the chart, beside it inside one card.
  const dots = page.locator('#digest-ranking .tmt-ui-status-tile-dot');
  await expect(dots).toHaveCount(6);
  expect(
    new Set(
      await dots.evaluateAll((nodes) => nodes.map((n) => getComputedStyle(n).backgroundColor)),
    ).size,
  ).toBe(6);
  expect(errors).toEqual([]);
});

test('summary a single provider shows cached tokens and only talk and reply', async ({ page }) => {
  await open(page, '?one-provider');
  const summary = page.locator('#digest-summary');
  await expect(summary.locator('dt')).toHaveText(['Codex allowance', 'Tokens', 'Conversations']);
  await expect(summary.locator('.tmt-ui-status-tile-value')).toHaveText([
    '45% used',
    '17.2M in 24h',
    '389 in 24h',
  ]);
  const meter = summary.getByRole('meter');
  await expect(meter).toHaveCount(1);
  await expect(meter).toHaveAttribute('aria-valuenow', '45');
  await expect(summary.locator('.tmt-ui-card-meta').nth(0)).toContainText('Resets in 4d 4h.');
  await expect(summary.locator('.tmt-ui-card-meta').nth(1)).toHaveText(
    'Lower bound · Cached 60% of input',
  );
  await page.getByRole('tab', { name: '7d', exact: true }).click();
  await expect(summary.locator('.tmt-ui-status-tile-value')).toHaveText([
    '45% used',
    '22.0M in 7d',
    '389 in 7d',
  ]);
});

test('the section’s primary windows agree with both ranked summary meters', async ({ page }) => {
  await open(page, '?providers=2');
  const summary = page.locator('#digest-summary');
  await expect(summary.locator('dt')).toHaveText([
    'Sample-provider-1 allowance',
    'Codex allowance',
    'Conversations',
  ]);
  await expect(summary.locator('.tmt-ui-status-tile-value')).toHaveText([
    '74% used',
    '45% used',
    '389 in 24h',
  ]);
  await expect(summary.getByRole('meter')).toHaveCount(2);
  const codex = summary.locator('.tmt-ui-status-tile').filter({ hasText: 'Codex allowance' });
  const sectionWindow = page.locator('#digest-provider-codex > .digest-provider');
  await expect(sectionWindow).toContainText('55% left');
  const windowId = (await sectionWindow.getAttribute('id'))!;
  await expect(codex).toHaveAttribute(
    'data-allowance-window',
    windowId.replace(/^digest-window-/, ''),
  );
  await expect(codex.getByRole('meter')).toHaveAttribute('aria-valuenow', '45');
});

test('the Absolute/Share control swaps the stacked chart for a 100 % one and reads shares', async ({
  page,
}) => {
  await open(page);
  const chart = page.locator('#digest-tokens .tmt-ui-chart');
  await expect(chart.locator('.tmt-ui-chart-title')).toHaveText('Tokens by seat');
  await expect(page.getByRole('tab', { name: 'Absolute' })).toHaveAttribute(
    'aria-selected',
    'true',
  );
  await page.getByRole('tab', { name: 'Share' }).click();
  await expect(chart.locator('.tmt-ui-chart-title')).toHaveText('Share of tokens by seat');
  await expect(chart.locator('.tmt-ui-chart-readout')).toContainText('%');
  await expect(page.getByRole('tab', { name: 'Share' })).toHaveAttribute('aria-selected', 'true');
  await expect(page.getByRole('tab', { name: 'Absolute' })).toHaveAttribute(
    'aria-selected',
    'false',
  );
});

test('the plot reads each hour from the keyboard and names every series in its legend', async ({
  page,
}) => {
  await open(page);
  const plot = page.locator('#digest-tokens .tmt-ui-chart-plot');
  const readout = page.locator('#digest-tokens .tmt-ui-chart-readout');
  await plot.focus();
  await page.keyboard.press('Home');
  const first = await readout.textContent();
  await page.keyboard.press('ArrowRight');
  expect(await readout.textContent()).not.toBe(first);
  await page.keyboard.press('End');
  expect(await readout.textContent()).toMatch(/^\d\d:00:/);
  await expect(page.locator('#digest-tokens .tmt-ui-chart-legend-item').first()).toContainText(
    'core-1',
  );
  // The same numbers are in a table for assistive technology.
  expect(await page.locator('#digest-tokens .tmt-ui-chart-data tbody tr').count()).toBeGreaterThan(
    5,
  );
});

test('the matrix marks self with a dash and a known none as zero and counts only talk and reply', async ({
  page,
}) => {
  await open(page);
  const rows = page.locator('#digest-exchange tbody tr');
  expect(await rows.count()).toBeGreaterThan(3);
  await expect(rows.first().locator('td[data-self]')).toHaveText('—');
  const text = await page.locator('#digest-exchange tbody').innerText();
  expect(await rows.locator('td').allTextContents()).toContain('0');
  expect(text).not.toContain('99');
});

test('Lines uses the same seat colours, preserves missing runs and switches ranges without Activity', async ({
  page,
}) => {
  await open(page);
  const colours = await page
    .locator('#digest-ranking .tmt-ui-status-tile-dot')
    .evaluateAll((nodes) => nodes.map((node) => getComputedStyle(node).backgroundColor));
  await page.getByRole('tab', { name: 'Lines', exact: true }).click();
  expect(
    await page
      .locator('#digest-ranking .tmt-ui-status-tile-dot')
      .evaluateAll((nodes) => nodes.map((node) => getComputedStyle(node).backgroundColor)),
  ).toEqual(colours);
  const plot = page.locator('#digest-tokens .tmt-ui-chart-plot');
  await plot.focus();
  await page.keyboard.press('Home');
  await expect(page.locator('#digest-tokens .tmt-ui-chart-readout')).toContainText('—');
  for (const range of ['7d', '30d', '24h']) {
    await page.getByRole('tab', { name: range, exact: true }).click();
    await expect(page.getByRole('tab', { name: 'Lines', exact: true })).toHaveAttribute(
      'aria-selected',
      'true',
    );
    await expect(page.locator('#digest-tokens .digest-total-label')).toContainText(range);
    await expect(page.locator('#digest-tokens .tmt-ui-chart-line')).toHaveCount(6);
  }
  await page.getByRole('tab', { name: 'Share', exact: true }).click();
  await expect(
    page.locator('#digest-tokens .tmt-ui-chart-tick').filter({ hasText: '%' }).first(),
  ).toBeVisible();
  await expect(page.locator('#digest-activity')).toHaveCount(0);
});

test('allowance retains observed Codex windows and omits providers without records', async ({
  page,
}) => {
  await open(page);
  const openai = page.locator('#digest-provider-codex');
  const primary = openai.locator(':scope > .digest-provider');
  await expect(primary.locator('.digest-provider-label strong')).toHaveText(['Codex', '55% left']);
  await expect(primary.locator('.digest-provider-symbol')).toHaveAttribute('aria-hidden', 'true');
  await expect(primary.locator('.digest-provider-symbol')).toHaveText('●');
  await expect(primary.locator('.digest-window-observation')).toBeVisible();
  await expect(primary).toContainText('Observed 10m ago');
  await expect(primary).toContainText('Reported by core-1, feat-1');
  // #6751 B: the week's history and its runway are in view, with no disclosure to open.
  await expect(primary.locator('details')).toHaveCount(0);
  await expect(primary.locator('.tmt-ui-status-tile-label')).toHaveText([
    'Left',
    'Runs out',
    'Resets in',
  ]);
  await expect(primary.locator('.tmt-ui-chart')).toBeVisible();
  const meter = (await primary.locator('.tmt-ui-meter').boundingBox())!;
  const fill = (await primary.locator('.tmt-ui-meter-fill').boundingBox())!;
  expect(Math.abs(fill.width / meter.width - 0.55)).toBeLessThan(0.03);
  const other = openai.locator('.digest-other-windows');
  await expect(other).not.toHaveAttribute('open');
  await expect(other.locator(':scope > summary')).toHaveText(
    'Other Codex windows seen this week (2)',
  );
  await other.locator(':scope > summary').focus();
  await page.keyboard.press('Enter');
  await expect(other).toHaveAttribute('open', '');
  const windows = other.locator('.digest-provider');
  await expect(windows).toHaveCount(2);
  await expect(windows.first()).toContainText('Observed 20m ago');
  await expect(windows.first()).toContainText('Reported by remote-1, tmt-lead, ux-1');
  for (const window of await windows.all()) {
    await expect(window).toContainText('Resets');
    await expect(window.locator('.tmt-ui-chart')).toBeVisible();
  }
  const readings = await openai.locator('.tmt-ui-chart-readout').allTextContents();
  expect(new Set(readings).size).toBe(3);
  const ids = await page.locator('[id]').evaluateAll((nodes) => nodes.map((node) => node.id));
  expect(new Set(ids).size).toBe(ids.length);
  await expect(page.locator('#digest-provider-claude')).toHaveCount(0);
});

test('the same allowance windows and open disclosures survive every usage range', async ({
  page,
}) => {
  await open(page);
  const allowance = page.locator('#digest-allowance');
  await allowance.locator('.digest-other-windows > summary').click();
  const text = await allowance.innerText();
  const tokens = new Set<string>();
  for (const range of ['7d', '30d', '24h']) {
    await page.getByRole('tab', { name: range, exact: true }).click();
    await expect(allowance.locator('.digest-other-windows')).toHaveAttribute('open', '');
    expect(await allowance.innerText()).toBe(text);
    await expect(page.locator('.digest-total-label')).toContainText(range);
    tokens.add((await page.locator('.digest-total').textContent())!);
  }
  expect(tokens.size).toBe(3);
});

test('a team of 24 lists the top 6, one Other row, a single partial note and Show all', async ({
  page,
}) => {
  const errors = await open(page, '?seats=24', { width: 1440, height: 900 });
  const ranking = page.locator('#digest-ranking');
  const names = ranking.locator('tbody th');
  await expect(names).toHaveCount(7);
  await expect(names.last()).toHaveText('Other (18 seats)');
  await expect(ranking.locator('.usage-note')).toHaveText([
    '* Partial: some of this range has no data for the seat.',
  ]);
  await expect(ranking.getByText('(partial)')).toHaveCount(0);
  // Every name is one line: no row is taller than the shortest.
  const heights = await ranking
    .locator('tbody tr')
    .evaluateAll((rows) => rows.map((row) => row.getBoundingClientRect().height));
  expect(Math.max(...heights) - Math.min(...heights)).toBeLessThan(1);
  const toggle = ranking.getByRole('button', { name: 'Show all 24 seats' });
  await expect(toggle).toHaveAttribute('aria-expanded', 'false');
  await toggle.click();
  await expect(names).toHaveCount(24);
  await expect(ranking.getByText(/^Other \(/)).toHaveCount(0);
  await ranking.getByRole('button', { name: 'Show top 6' }).click();
  await expect(names).toHaveCount(7);
  // Cards keep their own height: the ranking does not stretch to the token chart's.
  const tokens = (await page.locator('#digest-tokens').boundingBox())!;
  const listed = (await ranking.boundingBox())!;
  expect(listed.y).toBeGreaterThan(tokens.y);
  expect(listed.x).toBeGreaterThan(tokens.x);
  expect(Math.abs(tokens.height - listed.height)).toBeGreaterThan(1);
  // The complete Messages axes use the same usage order as the expanded seat table.
  await ranking.getByRole('button', { name: 'Show all 24 seats' }).click();
  const ranked = (await names.allTextContents()).map((name) => name.replace(/\*$/, ''));
  await expect(page.locator('#digest-exchange tbody th')).toHaveText(ranked);
  expect(errors).toEqual([]);
});

test('one provider keeps its history under the allowance heading and a single frame', async ({
  page,
}) => {
  const errors = await open(page, '?one-provider', { width: 1440, height: 900 });
  const provider = page.locator('#digest-provider-codex');
  await expect(page.locator('#digest-allowance .digest-provider')).toHaveCount(1);
  await expect(page.locator('#digest-allowance > .digest-allowance-intro h2')).toHaveText(
    'Allowance',
  );
  await expect(page.locator('#digest-allowance > .digest-allowance-intro p')).toHaveText(
    'Latest known weekly windows. Independent of the usage range.',
  );
  await expect(page.locator('#digest-allowance > .tmt-ui-card')).toHaveCSS(
    'border-top-width',
    '1px',
  );
  await expect(provider).toHaveCSS('border-top-width', '0px');
  await expect(page.locator('#digest-provider-claude')).toHaveCount(0);
  await expect(provider.locator('.tmt-ui-chart')).toBeVisible();
  await expect(provider.locator('.digest-runway')).toContainText('runs out in');
  expect(errors).toEqual([]);
});

test('each allowance card says where its window is headed, or why it cannot (#6751 B)', async ({
  page,
}) => {
  const errors = await open(page, '?providers=2', { width: 1440, height: 900 });
  const codex = page.locator('#digest-provider-codex');
  const primary = codex.locator(':scope > .digest-provider');
  await expect(primary.locator('.digest-runway')).toHaveText(
    /^At the last day's pace it runs out in \d+d \d+h, \d+d \d+h before the reset\.$/,
  );
  const runsOut = primary.locator('.tmt-ui-status-tile').nth(1);
  await expect(runsOut).toHaveAttribute('data-tone', 'blocked');
  await expect(runsOut.locator('dd')).toHaveText(
    /^[A-Z][a-z]{2} \d{1,2} [A-Z][a-z]{2}, \d\d:\d\d$/,
  );
  await codex.locator('.digest-other-windows > summary').click();
  const others = codex.locator('.digest-other-windows .digest-provider');
  await expect(others).toHaveCount(2);
  for (const window of await others.all()) {
    await expect(window.locator('.digest-runway')).toHaveText(
      /^Lasts to the reset\. At the last day's pace about \d+% is left at the reset\.$/,
    );
    await expect(window.locator('.tmt-ui-status-tile-label').nth(1)).toHaveText('At the reset');
    await expect(window.locator('.tmt-ui-status-tile').nth(1)).toHaveAttribute(
      'data-tone',
      'working',
    );
  }
  // A window whose history is not served draws no chart and says why there is no runway.
  const unserved = page.locator('[id="digest-provider-sample-provider-1"] > .digest-provider');
  await expect(unserved.locator('.tmt-ui-chart')).toHaveCount(0);
  await expect(unserved.locator('.digest-runway')).toHaveText(
    'No runway: the weekly history is not served yet.',
  );
  await expect(unserved.locator('.tmt-ui-status-tile-value').nth(1)).toHaveText('—');
  expect(errors).toEqual([]);
});

test('usage share names each model and seat, keeps what no model covers apart and states the cached share (#6751 C)', async ({
  page,
}) => {
  const errors = await open(page, '', { width: 1440, height: 900 });
  const models = page.locator('#digest-shares-models');
  await expect(models.locator('.digest-share-name')).toHaveCount(5);
  await expect(models.locator('.digest-share-name').last()).toHaveText('No model recorded');
  const values = (await models.locator('.digest-share-value').allTextContents()).map(
    Number.parseFloat,
  );
  expect(values.slice(0, 4)).toEqual(values.slice(0, 4).sort((a, b) => b - a));
  expect(Math.abs(values.reduce((sum, value) => sum + value, 0) - 100)).toBeLessThan(0.5);
  await expect(models.locator('.tmt-ui-status-tile-value')).toHaveText(/^\d+(\.\d)?% of input$/);
  const seats = page.locator('#digest-shares-seats .digest-share');
  await expect(seats).toHaveCount(6);
  await expect(seats.filter({ hasText: 'night-1' }).locator('.digest-share-detail')).toHaveText(
    /tokens · Cost unknown\. The report has no usable seat cost\. · gpt-6\.2-sol 60(\.\d)?% · gpt-6\.2-astra 15(\.\d)?% · no model 25(\.\d)?%$/,
  );
  // A seat keeps the hue the token chart and its legend draw it in.
  const legend = page.locator('#digest-ranking tbody tr').first();
  await expect(seats.first().locator('.digest-seat')).toHaveText(
    (await legend.locator('.digest-seat').textContent())!,
  );
  const colour = (locator: import('@playwright/test').Locator) =>
    locator.evaluate((node) => getComputedStyle(node).backgroundColor);
  expect(await colour(seats.first().locator('.tmt-ui-meter-fill'))).toBe(
    await colour(legend.locator('.tmt-ui-status-tile-dot')),
  );
  await expect(models.locator('.digest-share').filter({ hasText: 'gpt-6.2-sol' })).toContainText(
    'at least $0.70 · 35% of priced cost',
  );
  await expect(
    models.locator('.digest-share').filter({ hasText: 'claude-fable-5-2' }),
  ).toContainText('No price');
  await expect(page.locator('#digest-shares .digest-share-cost')).toHaveText(
    'Cost shares use only priced models. Excluded: claude-fable-5-2, tokens with no recorded model. Cost shares include lower-bound estimates.',
  );
  await expect(page.locator('#digest-shares-seats')).not.toContainText(
    'Per-seat cost needs seat-level quotes in the report.',
  );
  await expect(page.locator('#digest-shares-seats')).not.toContainText('No price');
  // A large team folds the rest into one row; a Digest without attribution has no model to name.
  await open(page, '?seats=24', { width: 1440, height: 900 });
  await expect(seats.filter({ visible: true })).toHaveCount(6);
  const rest = page.locator('#digest-shares-seats details');
  await expect(rest.locator('summary')).toHaveText(/^Other \(18 seats\): .*% of tokens$/);
  await rest.locator('summary').press('Enter');
  await expect(rest).toHaveAttribute('open', '');
  await expect(rest.locator('.digest-share').filter({ visible: true })).toHaveCount(18);
  await expect(rest.locator('.digest-share-detail').last()).toContainText('Cost unknown.');
  if (process.env.DIGEST_CAPTURE_DIR)
    await rest.screenshot({
      path: path.join(process.env.DIGEST_CAPTURE_DIR, 'seat-cost-overflow-1440.png'),
      animations: 'disabled',
    });
  await open(page, '?older-usage', { width: 1440, height: 900 });
  await expect(models.locator('.digest-share-name')).toHaveText(['No model recorded']);
  await expect(models.locator('.digest-share-value')).toHaveText(['100%']);
  await expect(models.locator('.digest-share-detail')).toHaveText(
    'Core recorded no model for these tokens.',
  );
  expect(errors).toEqual([]);
});

test('the trend adds every seat per bucket and leaves one no seat read blank, never zero (#6751 E)', async ({
  page,
}) => {
  const errors = await open(page, '?asleep', { width: 1440, height: 900 });
  const trend = page.locator('#digest-trend');
  await expect(trend.locator('.digest-subtitle')).toHaveText('Every seat together, hour by hour.');
  // The chart's table reads a blank hour as a dash, never 0.
  const cells = trend.locator('table tbody tr').first().locator('td');
  const dashes = async () =>
    (await cells.allTextContents()).filter((text) => text.trim() === '—').length;
  await expect(cells).toHaveCount(24);
  expect(await dashes()).toBe(5);
  await expect(trend.locator('rect.tmt-ui-chart-bar')).toHaveCount(19);
  await expect(trend.locator('.tmt-ui-status-tile-label')).toHaveText([
    'Busiest hour',
    'Average hour',
    'No data',
  ]);
  await expect(trend.locator('.tmt-ui-status-tile-value').first()).toHaveText(/ at \d\d:00$/);
  await expect(trend.locator('.tmt-ui-status-tile-value').last()).toHaveText('5 hours');
  // No line for the period before: Ben kept the trend simple (#6751 E).
  await expect(trend.locator('.tmt-ui-chart-reference')).toHaveCount(0);
  await expect(trend).toContainText(
    'No seat has a reading for 5 hours of this range: they are left blank, never counted as zero.',
  );
  await page.getByRole('tab', { name: '7d', exact: true }).click();
  await expect(trend.locator('.digest-subtitle')).toHaveText('Every seat together, day by day.');
  await expect(cells).toHaveCount(7);
  expect(await dashes()).toBe(0);
  // Every day has a reading: no "No data" tile.
  await expect(trend.locator('.tmt-ui-status-tile-label')).toHaveText([
    'Busiest day',
    'Average day',
  ]);
  await page.getByRole('tab', { name: '30d', exact: true }).click();
  await expect(cells).toHaveCount(30);
  // No reading at all: the share and the trend say so, with no chart or zero.
  await open(page, '?no-tokens', { width: 1440, height: 900 });
  for (const id of ['#digest-shares', '#digest-trend']) {
    await expect(page.locator(id)).toContainText('No token observations in this range.');
    await expect(page.locator(`${id} .tmt-ui-chart, ${id} .digest-share`)).toHaveCount(0);
  }
  expect(errors).toEqual([]);
});

/** Acceptance captures: the shell at 1440 and 390, light and dark, sample and a 24-seat team. */
for (const [label, query] of [
  ['sample', ''],
  ['asleep', '?asleep'],
  ['no-tokens', '?no-tokens'],
  ['older-usage', '?older-usage'],
  ['stale-allowance', '?stale-allowance'],
  ['providers-2', '?providers=2'],
  ['24-seats', '?seats=24'],
  ['24-seats-one-provider', '?seats=24&one-provider'],
  ['savings-partial', '?savings=partial'],
  ['savings-unavailable', '?savings=unavailable'],
  ['savings-long-30d', '?savings=long'],
  ['savings-mixed', '?savings=mixed'],
  ['savings-unpriced', '?savings=unpriced'],
  ['savings-older', '?savings=older'],
  ['savings-floor', '?savings=floor'],
  ['savings-added', '?savings=added'],
  ['wakes-empty', '?savings=empty'],
] as const)
  for (const scheme of ['light', 'dark'] as const)
    for (const width of [1440, 390])
      test(`capture ${label} ${scheme} ${width}`, async ({ page }) => {
        const dir = process.env.DIGEST_CAPTURE_DIR;
        test.skip(!dir, 'captures only when DIGEST_CAPTURE_DIR is set');
        await page.emulateMedia({ colorScheme: scheme });
        const size = { width, height: 900 };
        const errors =
          label === 'savings-floor'
            ? await open(page, query, size)
            : await openShell(page, size, query);
        await expect(page.locator('#digest-savings')).toBeVisible();
        if (label.endsWith('-30d')) {
          await page.locator('#usage-ranges [data-range="30d"]').click();
          await expect(page.locator('#digest-savings')).toContainText('release-train');
        }
        await page.waitForTimeout(300);
        await page.screenshot({
          path: path.join(dir!, `digest-${label}-${scheme}-${width}.png`),
          fullPage: true,
        });
        for (const card of ['allowance', 'shares', 'trend', 'wakes', 'savings'])
          await page.locator(`#digest-${card}`).screenshot({
            path: path.join(dir!, `digest-${label}-${card}-${scheme}-${width}.png`),
            // The fixed bar would sit over a card scrolled under it.
            style: '.tmt-ui-topbar { visibility: hidden !important; }',
          });
        expect(errors).toEqual([]);
      });

// An interval the machine could not read (#7347): the reason beside the interval choice, and a
// whole report kept from before with its tabs on the interval it shows.
for (const scheme of ['light', 'dark'] as const)
  for (const width of [1440, 390])
    test(`capture interval failures ${scheme} ${width}`, async ({ page }) => {
      const dir = process.env.DIGEST_CAPTURE_DIR;
      test.skip(!dir, 'captures only when DIGEST_CAPTURE_DIR is set');
      await page.emulateMedia({ colorScheme: scheme });
      const size = { width, height: 900 };
      for (const [label, query] of [
        ['interval-fails', '?interval-fails=10m'],
        ['report-fails', '?report-fails=10m'],
      ] as const) {
        const errors = await openShell(page, size, query);
        const card = page.locator('#digest-wakes');
        await card.getByRole('tab', { name: '10m', exact: true }).click();
        await expect(card).not.toHaveAttribute('aria-busy');
        await page.waitForTimeout(300);
        await card.screenshot({
          path: path.join(dir!, `digest-${label}-${scheme}-${width}.png`),
          style: '.tmt-ui-topbar { visibility: hidden !important; }',
        });
        if (label === 'report-fails')
          await page.screenshot({
            path: path.join(dir!, `digest-${label}-page-${scheme}-${width}.png`),
          });
        expect(errors).toEqual([]);
      }
    });

for (const width of [320, 390, 768, 1440]) {
  test(`one scroll at ${width}px: nothing makes the page scroll sideways`, async ({ page }) => {
    await open(page, '', { width, height: 900 });
    await expect(page.locator('#digest-sections .digest-card')).toHaveCount(9);
    await page.waitForTimeout(200);
    const overflow = await page.evaluate(
      () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
    );
    expect(overflow).toBeLessThanOrEqual(0);
  });
}

for (const scheme of ['light', 'dark'] as const) {
  test(`${scheme} theme: chart text and cells stay readable`, async ({ page }) => {
    await page.emulateMedia({ colorScheme: scheme });
    await open(page);
    const ratio = await page.evaluate(() => {
      // A mixed colour computes as `color(srgb r g b)` with 0..1 channels; others as `rgb()`.
      const parse = (value: string) => {
        const channels = value
          .match(/[\d.]+/g)!
          .slice(0, 3)
          .map(Number);
        return value.startsWith('color(') ? channels.map((c) => c * 255) : channels;
      };
      const lum = ([r, g, b]: number[]) => {
        const lin = (c: number) =>
          (c /= 255) <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
        return 0.2126 * lin(r!) + 0.7152 * lin(g!) + 0.0722 * lin(b!);
      };
      const worst: number[] = [];
      const bad: string[] = [];
      for (const cell of document.querySelectorAll('#digest-exchange td')) {
        if (!cell.textContent) continue;
        const style = getComputedStyle(cell);
        const [hi, lo] = [lum(parse(style.color)), lum(parse(style.backgroundColor))].sort(
          (a, b) => b - a,
        );
        worst.push((hi! + 0.05) / (lo! + 0.05));
        if ((hi! + 0.05) / (lo! + 0.05) < 4.5)
          bad.push(`${cell.className}|${cell.textContent}|${style.color}|${style.backgroundColor}`);
      }
      return { min: Math.min(...worst), sample: bad.slice(0, 3) };
    });
    expect(ratio.min, JSON.stringify(ratio.sample)).toBeGreaterThanOrEqual(4.5);
  });
}

test('the product source reads the owner reads and, without an owner session, says so and draws nothing', async ({
  page,
}) => {
  const errors = await open(page, '?product');
  await expect(page.locator('#usage-note')).toHaveText(
    'This browser has no owner session for your machine. Pair it from Remote to see your usage.',
  );
  await expect(page.locator('#usage-badge')).toBeHidden();
  await expect(page.locator('#digest-sections .tmt-ui-chart')).toHaveCount(0);
  await expect(page.locator('#digest-sections .digest-card')).toHaveCount(0);
  const summary = page.locator('#digest-summary');
  await expect(summary.locator('dt')).toHaveText(['Allowance', 'Tokens', 'Conversations']);
  await expect(summary.locator('.tmt-ui-status-tile-value')).toHaveText(
    Array(3).fill('Unavailable'),
  );
  await expect(summary.getByRole('meter')).toHaveCount(0);
  await expect(page.locator('body')).not.toContainText('Sample data');
  expect(errors).toEqual([]);
});

for (const width of [390, 1440])
  for (const theme of ['light', 'dark'] as const)
    test(`one recovery command for unavailable usage at ${width} ${theme}`, async ({ page }) => {
      await page.emulateMedia({ colorScheme: theme });
      const errors = await open(page, '?product', { width, height: 900 }, true);
      for (const range of ['7d', '30d', '24h']) {
        const tab = page.getByRole('tab', { name: range, exact: true });
        await tab.click();
        await expect(tab).toHaveAttribute('aria-selected', 'true');
        const note = page.locator('#usage-note');
        await expect(note).toHaveText(
          'Your machine could not read usage. Run tmt digest usage report in a terminal to see it.',
        );
        await expect(page.locator('#digest-summary dd')).toHaveText(Array(3).fill('Unavailable'));
        expect(
          (await page.locator('body').innerText()).split('tmt digest usage report'),
        ).toHaveLength(2);
        if (process.env.DIGEST_CAPTURE_DIR)
          await page.screenshot({
            path: path.join(
              process.env.DIGEST_CAPTURE_DIR,
              `digest-unavailable-${width}-${theme}-${range}.png`,
            ),
          });
      }
      expect(errors).toEqual([]);
    });

test('the report refreshes once a minute and repaints only when it changed', async ({ page }) => {
  await page.clock.install();
  const errors = await open(page, '?refresh&seats=24', { width: 390, height: 900 });
  const reads = () => page.evaluate(() => window.digestReads);
  await expect(
    page.locator(
      '#digest-provider-codex > .digest-provider .digest-provider-label > strong:last-child',
    ),
  ).toHaveText('55% left');
  const matrix = page.locator('#digest-exchange').getByRole('region', { name: /^Messages, last / });
  await matrix.evaluate((node) => {
    node.scrollLeft = 100;
  });
  const matrixPosition = await matrix.evaluate((node) => node.scrollLeft);
  expect(matrixPosition).toBeGreaterThan(0);
  expect(await reads()).toBe(1);
  // A reader's place: the Share choice and a marker on the token card must survive a refresh
  // that found nothing new.
  await page.getByRole('tab', { name: 'Share' }).click();
  await page.locator('#digest-tokens').evaluate((node) => node.setAttribute('data-kept', 'yes'));
  await page.clock.fastForward(60_000);
  await expect.poll(reads).toBe(2);
  await expect(page.locator('#digest-tokens')).toHaveAttribute('data-kept', 'yes');
  await expect(
    page.locator('#digest-provider-codex > .digest-provider .digest-window-observation'),
  ).toHaveText('Observed 12m ago');
  expect(await matrix.evaluate((node) => node.scrollLeft)).toBe(matrixPosition);
  // The third read has less allowance left: the cards repaint, and Share is still the choice.
  await page.clock.fastForward(60_000);
  await expect.poll(reads).toBe(3);
  await expect(
    page.locator(
      '#digest-provider-codex > .digest-provider .digest-provider-label > strong:last-child',
    ),
  ).toHaveText('10% left');
  await expect(page.getByRole('tab', { name: 'Share' })).toHaveAttribute('aria-selected', 'true');
  await expect(page.locator('#digest-tokens .tmt-ui-chart-title')).toHaveText(
    'Share of tokens by seat',
  );
  // A read that fails after a good one keeps the last good report and says why in a small note;
  // the panel is not emptied.
  await page.clock.fastForward(60_000);
  await expect.poll(reads).toBe(4);
  await expect(
    page.locator(
      '#digest-provider-codex > .digest-provider .digest-provider-label > strong:last-child',
    ),
  ).toHaveText('10% left');
  await expect(page.locator('#digest-tokens')).toBeVisible();
  await expect(page.locator('#usage-note')).toContainText('Your machine did not answer');
  await expect(page.locator('#usage-note')).toContainText('Showing the last report, read at');
  await page
    .getByRole('tablist', { name: 'Seat order' })
    .getByRole('tab', { name: 'Name', exact: true })
    .click();
  await expect(page.locator('#usage-note')).toContainText('Showing the last report, read at');
  // The next good read clears it: the sample's own preview line is back.
  await page.clock.fastForward(120_000);
  await expect.poll(reads).toBe(5);
  await expect(page.locator('#usage-note')).toContainText('Usage preview');
  await expect(page.locator('#usage-note')).not.toContainText('Showing the last report');
  await expect(
    page.locator(
      '#digest-provider-codex > .digest-provider .digest-provider-label > strong:last-child',
    ),
  ).toHaveText('10% left');
  // Leaving the route stops the reads.
  await page.evaluate(() => window.digestRoute.abort());
  await page.clock.fastForward(300_000);
  expect(await reads()).toBe(5);
  expect(errors).toEqual([]);
});

for (const scheme of ['light', 'dark'] as const)
  for (const width of [1440, 390])
    test(`the 24-seat matrix reaches the last column and keeps sender labels at ${width}px ${scheme}`, async ({
      page,
    }) => {
      await page.emulateMedia({ colorScheme: scheme });
      const errors = await openShell(page, { width, height: 900 }, '?seats=24');
      const card = page.locator('#digest-exchange');
      const region = card.getByRole('region', { name: /^Messages, last / });
      await expect(region).toHaveAttribute('tabindex', '0');
      await expect(card.locator('thead th:not(:first-child)')).toHaveCount(24);
      await expect(card.locator('tbody tr')).toHaveCount(24);
      await card.scrollIntoViewIfNeeded();
      const sender = card.locator('tbody th').first();
      const viewport = (await region.boundingBox())!;
      expect(await region.evaluate((node) => node.scrollWidth > node.clientWidth)).toBe(true);
      await expect(card.locator('.digest-messages-edge')).toBeVisible();
      const dir = process.env.DIGEST_CAPTURE_DIR;
      if (dir)
        await card.screenshot({ path: path.join(dir, `matrix-${scheme}-${width}-initial.png`) });
      await region.evaluate((node) => node.focus({ preventScroll: true }));
      await page.keyboard.press('ArrowRight');
      await expect.poll(() => region.evaluate((node) => node.scrollLeft)).toBeGreaterThan(0);
      expect(await region.evaluate((node) => getComputedStyle(node).outlineStyle)).not.toBe('none');
      await region.evaluate((node) => {
        node.scrollLeft = node.scrollWidth;
      });
      const last = (await card.locator('tbody tr').first().locator('td').last().boundingBox())!;
      const pinned = (await sender.boundingBox())!;
      expect(Math.abs(pinned.x - viewport.x)).toBeLessThanOrEqual(3);
      expect(
        await sender.evaluate((node) => getComputedStyle(node.closest('table')!).borderCollapse),
      ).toBe('separate');
      expect(
        await sender.evaluate((node) => Number.parseFloat(getComputedStyle(node).borderRightWidth)),
      ).toBe(0);
      const firstVisibleCell = await sender.evaluate((node) => {
        const edge = node.getBoundingClientRect().right;
        const cell = Array.from(node.parentElement!.querySelectorAll('td')).find(
          (candidate) => candidate.getBoundingClientRect().left >= edge,
        );
        return cell?.getBoundingClientRect().left ?? null;
      });
      expect(firstVisibleCell).not.toBeNull();
      expect(pinned.x + pinned.width).toBeLessThanOrEqual(firstVisibleCell!);
      expect(last.x + last.width).toBeLessThanOrEqual(viewport.x + viewport.width + 1);
      expect(last.x).toBeGreaterThanOrEqual(viewport.x);
      await expect(card.locator('.digest-messages-edge')).toBeHidden();
      expect(
        await page.evaluate(
          () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
        ),
      ).toBeLessThanOrEqual(0);
      if (dir)
        await card.screenshot({ path: path.join(dir, `matrix-${scheme}-${width}-last.png`) });
      expect(errors).toEqual([]);
    });

test('a fitting matrix has no edge cue and resize updates the overflow cue', async ({ page }) => {
  await open(page, '', { width: 1440, height: 900 });
  const card = page.locator('#digest-exchange');
  const region = card.getByRole('region', { name: /^Messages, last / });
  const edge = card.locator('.digest-messages-edge');
  expect(await region.evaluate((node) => node.scrollWidth <= node.clientWidth)).toBe(true);
  await expect(edge).toBeHidden();
  await page.setViewportSize({ width: 390, height: 900 });
  expect(await region.evaluate((node) => node.scrollWidth <= node.clientWidth)).toBe(true);
  await region.evaluate((node) => {
    node.style.maxWidth = '160px';
  });
  await expect
    .poll(() => region.evaluate((node) => node.scrollWidth > node.clientWidth))
    .toBe(true);
  await expect(edge).toBeVisible();
  await region.evaluate((node) => {
    node.style.maxWidth = '';
  });
  await page.setViewportSize({ width: 1440, height: 900 });
  await expect(edge).toBeHidden();
});

test('refresh and range changes retain provider and method disclosures, legend expansion and summary focus', async ({
  page,
}) => {
  await page.clock.install();
  await open(page, '?refresh&seats=24', { width: 1440, height: 900 });
  const provider = page.locator('#digest-provider-codex > .digest-other-windows');
  const method = page.locator('#digest-method');
  await provider.locator(':scope > summary').click();
  await method.locator('summary').click();
  await page.getByRole('button', { name: 'Show all 24 seats' }).click();
  await page.getByRole('tab', { name: 'Share' }).click();
  await provider.locator(':scope > summary').focus();
  await page.clock.fastForward(60_000);
  await expect.poll(() => page.evaluate(() => window.digestReads)).toBe(2);
  await page.clock.fastForward(60_000);
  await expect.poll(() => page.evaluate(() => window.digestReads)).toBe(3);
  await expect(
    page.locator('#digest-provider-codex > .digest-provider .digest-provider-label'),
  ).toContainText('10% left');
  await expect(provider).toHaveAttribute('open', '');
  await expect(method).toHaveAttribute('open', '');
  await expect(provider.locator(':scope > summary')).toBeFocused();
  await expect(page.locator('#digest-ranking tbody tr')).toHaveCount(24);
  await expect(page.getByRole('tab', { name: 'Share' })).toHaveAttribute('aria-selected', 'true');
  // A new range that cannot read must not show the old range's observations.
  await page.getByRole('tab', { name: '7d' }).click();
  await expect(page.locator('#digest-sections .digest-card')).toHaveCount(0);
  await expect(page.locator('#usage-note')).toContainText('Your machine did not answer');
  await page.getByRole('tab', { name: '30d' }).click();
  await expect(provider).toHaveAttribute('open', '');
  await expect(method).toHaveAttribute('open', '');
  await expect(page.locator('#digest-ranking tbody tr')).toHaveCount(24);
  await expect(page.locator('#digest-tokens .digest-total-label')).toContainText('30d');
  await expect(page.getByRole('tabpanel', { name: 'Share', exact: true })).toHaveAttribute(
    'id',
    'digest-tokens-chart',
  );
});

test('stale allowance is named and draws no runway (#6751 B)', async ({ page }) => {
  await open(page, '?stale-allowance');
  await page.locator('.digest-other-windows > summary').click();
  for (const provider of await page.locator('.digest-provider').all()) {
    await expect(provider.locator('.digest-provider-label')).toContainText('(stale)');
    await expect(provider.locator('.digest-runway')).toHaveText(
      'No runway: the latest reading of this window is stale.',
    );
    await expect(provider.locator('.tmt-ui-status-tile-value').nth(1)).toHaveText('—');
    await expect(provider.locator('.tmt-ui-status-tile-value').nth(2)).toHaveText('stale');
  }
});

test('unavailable seats make the reported total a lower bound and missing allowance stays explicit', async ({
  page,
}) => {
  await open(page, '?missing-evidence');
  // The coverage count and cause follow the summaries and precede every analysis card.
  const covered = page.locator('#digest-summary + section');
  await expect(covered).toHaveId('digest-coverage');
  await expect(covered.getByRole('heading')).toHaveText(
    '1 seat has no usage in this range. Totals are lower bounds.',
  );
  await expect(covered.locator('[data-cause="not_sampled"]')).toHaveText(
    /1 running, but no sample accepted yet\s*missing-seat/,
  );
  // An idle seat is listed apart and is not counted as a gap in the heading.
  await expect(covered.locator('[data-cause="idle"]')).toHaveText(
    /1 idle, with no recent turn \(not a gap\)\s*idle-seat/,
  );
  await expect(page.locator('.digest-total-label')).toContainText('lower bound');
  await expect(page.locator('#digest-tokens')).toContainText('Unavailable seats are not included');
  await expect(page.locator('#digest-allowance')).toContainText(
    'No weekly allowance observations have been reported.',
  );
  await expect(page.locator('.digest-provider')).toHaveCount(0);
  await expect(page.locator('.digest-provider-group')).toHaveCount(0);
  await expect(page.locator('#digest-allowance')).not.toContainText('No weekly window');
});

test('what Digest saved follows the range and shows the figures the report gave (#6751 D)', async ({
  page,
}) => {
  const errors = await open(page);
  const card = page.locator('#digest-savings');
  await expect(card.locator('.tmt-ui-status-tile-label')).toHaveText([
    'Wake-ups saved (measured)',
    'Upper bound',
    'Messages delivered',
    'Avoided cost (list price estimate)',
  ]);
  const delivered = card.locator('.tmt-ui-status-tile-value').nth(2);
  // The sample's five members over a day: 78 messages in 31 deliveries.
  await expect(delivered).toHaveText('78 in 31');
  await expect(card.locator('tbody tr')).toHaveCount(5);
  await expect(card.locator('tbody th').first()).toContainText('core-1');
  await expect(card.locator('.tmt-ui-status-tile-value, td', { hasText: 'Unknown' })).toHaveCount(
    0,
  );
  await expect(card).toContainText('price table 2026-11-27 (built-in)');
  await open(page, '?savings=floor');
  await expect(card.locator('.tmt-ui-status-tile-value').last()).toHaveText('at least $0.559');
  // The page's range switch is the card's: a week reads the week's report.
  await page.locator('#usage-ranges [data-range="7d"]').click();
  await expect(delivered).toHaveText('546 in 206');
  expect(errors).toEqual([]);
});

test('what Digest saved states partial coverage and shows an unknown figure as Unknown, never 0', async ({
  page,
}) => {
  await open(page, '?savings=partial');
  const card = page.locator('#digest-savings');
  await expect(card.locator('.digest-savings-coverage')).toHaveText(
    '1 member covers only part of this range; 1 member has no coverage record. Figures are lower bounds.',
  );
  const values = card.locator('.tmt-ui-status-tile-value');
  await expect(values.first()).toHaveText('Unknown');
  const unmeasured = card.locator('tbody tr', { hasText: 'feat-1' }).locator('td');
  await expect(unmeasured.nth(2)).toHaveText('Unknown');
  await expect(unmeasured.nth(4)).toHaveText('Unknown');
  await expect(card.locator('tbody tr', { hasText: 'ux-1' }).locator('td').last()).toHaveText(
    'Partial',
  );
  await expect(card.locator('tbody tr', { hasText: 'remote-1' }).locator('td').last()).toHaveText(
    'No record',
  );
});

test('the avoided cost covers only priced members and says which models had no price', async ({
  page,
}) => {
  await open(page, '?savings=mixed');
  const cost = page.locator('#digest-savings .tmt-ui-status-tile').last();
  // tmt-lead's and remote-1's own estimates, never the report's total over all five members.
  await expect(cost.locator('.tmt-ui-status-tile-value')).toHaveText('$0.1505');
  await expect(cost.locator('.digest-cost-note')).toHaveText(
    'Covers 2 of 5 members; no price for claude-fable-5-2, gpt-6.2-astra, gpt-6.2-sol.',
  );
  await open(page, '?savings=unpriced');
  await expect(cost.locator('.tmt-ui-status-tile-value')).toHaveText('Unknown');
  await expect(cost.locator('.digest-cost-note')).toHaveText(
    'Cost unknown: no price for claude-fable-5-2, gpt-6-luna, gpt-6.2-astra, gpt-6.2-sol.',
  );
  // An older Digest's total stretched a median over unpriced members: never shown.
  await open(page, '?savings=older');
  await expect(cost.locator('.tmt-ui-status-tile-value')).toHaveText('Unknown');
  await expect(cost.locator('.digest-cost-note')).toHaveText(
    'Cost unknown: Digest on your machine does not say which members it covers. Upgrade TMT to see it.',
  );
});

test('an unreadable savings read says why in its own card and leaves the usage report', async ({
  page,
}) => {
  await open(page, '?savings=unavailable');
  const card = page.locator('#digest-savings');
  await expect(card.locator('.usage-note')).toHaveText(
    'Your machine could not read what Digest saved. Run tmt digest decisions --report in a terminal to see it.',
  );
  await expect(card.locator('.usage-note code')).toHaveText('tmt digest decisions --report');
  await expect(card.locator('table, .tmt-ui-status-tile')).toHaveCount(0);
  await expect(page.locator('#digest-tokens')).toBeVisible();
  await expect(page.locator('#usage-note')).not.toContainText('Digest saved');
});

test('at 390 the selected member sits inside its frame and the labels keep one line (#7347)', async ({
  page,
}) => {
  const errors = await open(page, '', { width: 390, height: 900 });
  const card = page.locator('#digest-wakes');
  const selected = card.locator('.digest-wakes-scroll tbody tr[data-selected]');
  const [row, name] = await Promise.all([
    selected.boundingBox(),
    selected.locator('th button').boundingBox(),
  ]);
  expect(name!.x - row!.x).toBeGreaterThanOrEqual(6);
  const lines = (cell: Locator) =>
    cell.evaluate((node) => {
      const range = document.createRange();
      range.selectNodeContents(node);
      return new Set([...range.getClientRects()].map((rect) => Math.round(rect.top))).size;
    });
  expect(await lines(card.locator('.digest-wakes-scroll thead th').nth(1))).toBe(1);
  // The simulated policy stacks its interval under its name, with no line starting "·"; the
  // comparison fits the card, and a figure is one value on one line.
  const policy = card.locator('#digest-compare tbody tr').nth(1).locator('th');
  await expect(policy).toHaveText('Simulated · 5m');
  await expect(policy.locator('.digest-compare-sep')).toBeHidden();
  expect(await lines(policy.locator('.digest-compare-interval'))).toBe(1);
  const scroller = card.locator('#digest-compare-table').locator('..');
  expect(await scroller.evaluate((node) => node.scrollWidth <= node.clientWidth + 1)).toBe(true);
  for (const cell of await card.locator('#digest-compare tbody td').all())
    expect(await lines(cell)).toBe(1);
  expect(errors).toEqual([]);
});

test('at 390 a long member name ends in an ellipsis and the ranking fits the card (#7347)', async ({
  page,
}) => {
  const errors = await open(page, '?savings=long', { width: 390, height: 900 });
  const ranking = page.locator('#digest-wakes .digest-wakes-scroll');
  await expect(ranking.locator('tbody tr')).not.toHaveCount(0);
  expect(await ranking.evaluate((node) => node.scrollWidth <= node.clientWidth + 1)).toBe(true);
  const name = ranking.locator('tbody th .digest-seat').first();
  expect(await name.evaluate((node) => node.scrollWidth > node.clientWidth)).toBe(true);
  await expect(ranking.locator('tbody th button').first()).toHaveAttribute(
    'title',
    /^[a-z0-9-]+-reviewer-for-the-weekly-release-train-[0-9]+$/,
  );
  // Both commands name the selected member by its whole name, and the comparison still fits.
  const member = await ranking.locator('tbody tr[data-selected] th button').getAttribute('title');
  const commands = page.locator('#digest-compare .digest-compare-command');
  await expect(commands).toHaveCount(2);
  for (const command of await commands.all())
    await expect(command).toContainText(`tmt digest ${member} `);
  expect(errors).toEqual([]);
});

test('ranks members by wake-ups and compares one at a fixed interval, with both commands to copy (#7347)', async ({
  page,
  context,
}) => {
  await context.grantPermissions(['clipboard-read', 'clipboard-write'], { origin });
  const errors = await open(page);
  const card = page.locator('#digest-wakes');
  const ranking = card.locator('.digest-wakes-scroll tbody tr');
  await expect(ranking.locator('th button')).toHaveText([
    'feat-1',
    'remote-1',
    'core-1',
    'ux-1',
    'tmt-lead',
    'night-1',
  ]);
  // A member with no complete sample says so, and its cost is blank with the reason beside it.
  const feat = ranking.first().locator('td');
  await expect(feat.nth(1)).toHaveText('No complete sample · 1 partial');
  await expect(feat.last().locator('[title]')).toHaveAttribute('title', 'No complete sample.');
  await expect(feat.last().locator('[title]')).not.toContainText('$');
  await expect(ranking.nth(1).locator('td').nth(2)).toHaveText('78%');
  // Words read as text beside the figures: the --tmt-ui-font-body family, from the start, header
  // included; the figures keep the numeric face.
  const look = (cell: Locator) =>
    cell.evaluate((node) => {
      const probe = document.createElement('span');
      probe.style.fontFamily = 'var(--tmt-ui-font-body)';
      node.append(probe);
      const body = getComputedStyle(probe).fontFamily;
      probe.remove();
      const style = getComputedStyle(node);
      return { font: style.fontFamily, body, align: style.textAlign };
    });
  const figure = await look(feat.first());
  expect(figure.font).not.toBe(figure.body);
  expect(figure.align).toBe('right');
  for (const words of [
    feat.nth(1),
    card.locator('thead th').nth(2),
    page.locator('#digest-savings tbody tr').first().locator('td').last(),
    page.locator('#digest-savings thead th').last(),
  ]) {
    const { font, body, align } = await look(words);
    expect(font).toBe(body);
    expect(align).toBe('left');
  }
  await expect(ranking.nth(1).locator('td').nth(3)).toHaveText('1 · 1');
  // The busiest member is compared first.
  const compare = card.locator('#digest-compare');
  await expect(compare.locator('h3')).toHaveText('Compare intervals · feat-1');
  await ranking.nth(4).getByRole('button', { name: 'tmt-lead' }).click();
  await expect(ranking.nth(4)).toHaveAttribute('data-selected', '');
  await expect(ranking.nth(4).locator('td').last()).toHaveText('≥ $0.26');
  await expect(compare.locator('h3')).toHaveText('Compare intervals · tmt-lead');
  await expect(compare).toContainText('Current setting: Auto, its own.');
  const simulated = compare.locator('tbody tr').nth(1).locator('th, td');
  await expect(simulated).toHaveText(['Simulated · 5m', '4', '≥ 3m', '≥ 5m']);
  await expect(compare).toContainText('up to 1m 30s or 3 messages');
  const commands = compare.locator('.tmt-ui-command-text');
  await expect(commands).toHaveText([
    'tmt digest tmt-lead 5m',
    'tmt digest tmt-lead auto --max-wait 90s --max-count 3',
  ]);
  for (const text of await commands.allTextContents()) {
    await compare.getByRole('button', { name: `Copy ${text}` }).click();
    expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(text);
  }
  // Another interval reads again; the member and the focus stay.
  await compare.getByRole('tab', { name: '10m' }).click();
  await expect(simulated).toHaveText(['Simulated · 10m', '3', '≥ 6m', '≥ 10m']);
  await expect(compare.locator('h3')).toHaveText('Compare intervals · tmt-lead');
  await expect(commands.first()).toHaveText('tmt digest tmt-lead 10m');
  await expect(compare.getByRole('tab', { name: '10m' })).toBeFocused();
  await expect(card).not.toHaveAttribute('aria-busy');
  // Woken only by hand-overs: ranked, and nothing to simulate.
  await ranking.last().getByRole('button', { name: 'night-1' }).click();
  await expect(compare).toContainText(
    'Digest held no message for night-1 in this range, so there is nothing to simulate.',
  );
  await expect(compare.locator('table, .tmt-ui-command')).toHaveCount(0);
  // Below zero, what Digest saved says it added wake-ups.
  await open(page, '?savings=added');
  const saved = page.locator('#digest-savings');
  await expect(saved.locator('.tmt-ui-status-tile-value').first()).toHaveText('−497');
  await expect(saved.locator('.digest-savings-added')).toHaveText(
    'Below zero, Digest added wake-ups: it delivered more digests than there were idle arrivals to merge.',
  );
  expect(errors).toEqual([]);
});

test('an interval the machine cannot read keeps a way back, and the tabs show the interval the table does (#7347)', async ({
  page,
}) => {
  const errors = await open(page, '?interval-fails=10m');
  const card = page.locator('#digest-wakes');
  await card.locator('#digest-compare').getByRole('tab', { name: '10m', exact: true }).click();
  // The ranking and the member's heading and setting stay; the reason sits under the tabs, and no
  // figures for another interval show beside the failed one.
  await expect(card.locator('#digest-compare-why')).toHaveText(
    '10m could not be read. Your machine could not read what Digest saved. Run tmt digest decisions --report in a terminal to see it.',
  );
  await expect(card.locator('.digest-wakes-scroll tbody tr')).toHaveCount(6);
  await expect(card.locator('.digest-compare-title')).toHaveText('Compare intervals · feat-1');
  await expect(card.locator('#digest-compare')).toContainText('Current setting:');
  await expect(card.locator('#digest-compare table')).toHaveCount(0);
  const tabsBox = (await card.locator('#digest-compare [role="tablist"]').boundingBox())!;
  const whyBox = (await card.locator('#digest-compare-why').boundingBox())!;
  expect(whyBox.y).toBeGreaterThanOrEqual(tabsBox.y + tabsBox.height - 1);
  // The failed interval stays chosen beside its reason, and another one reads again.
  await expect(card.getByRole('tab', { name: '10m', exact: true })).toHaveAttribute(
    'aria-selected',
    'true',
  );
  await card.getByRole('tab', { name: '5m', exact: true }).click();
  const simulated = card.locator('#digest-compare tbody tr').nth(1).locator('th');
  await expect(simulated).toHaveText('Simulated · 5m');
  await expect(card.getByRole('tab', { name: '5m', exact: true })).toHaveAttribute(
    'aria-selected',
    'true',
  );
  // A whole report the machine could not answer keeps the last one, read at 5m: so do the tabs.
  errors.push(...(await open(page, '?report-fails=10m')));
  const compare = page.locator('#digest-compare');
  await compare.getByRole('tab', { name: '10m', exact: true }).click();
  await expect(page.locator('#usage-note')).toContainText('Showing the last report, read at');
  // The card says why too, under the tabs, and keeps the report it shows.
  await expect(compare.locator('#digest-compare-why')).toHaveText(
    '10m could not be read. Your machine did not answer. This page tries again shortly. Showing 5m.',
  );
  await expect(compare.locator('table')).toHaveCount(1);
  await expect(compare.getByRole('tab', { name: '5m', exact: true })).toHaveAttribute(
    'aria-selected',
    'true',
  );
  await expect(compare.getByRole('tab', { name: '10m', exact: true })).toHaveAttribute(
    'aria-selected',
    'false',
  );
  await expect(compare.locator('tbody tr').nth(1).locator('th')).toHaveText('Simulated · 5m');
  await expect(page.locator('#digest-wakes')).not.toHaveAttribute('aria-busy');
  expect(errors).toEqual([]);
});

test('range keyboard focus follows the selection immediately and late reports cannot move it back', async ({
  page,
}) => {
  await open(page, '?delayed-range');
  await expect(page.locator('#digest-tokens')).toBeVisible();
  await page.getByRole('tab', { name: '24h' }).focus();
  await page.keyboard.press('ArrowRight');
  await expect(page.getByRole('tab', { name: '7d' })).toBeFocused();
  await expect.poll(() => page.evaluate(() => window.digestPending)).toContain('7d');
  await page.keyboard.press('ArrowRight');
  await expect(page.getByRole('tab', { name: '30d' })).toBeFocused();
  await expect.poll(() => page.evaluate(() => window.digestPending)).toContain('30d');
  await page.evaluate(() => window.digestRelease('30d'));
  await expect(page.locator('.digest-total-label')).toContainText('30d');
  await page.evaluate(() => window.digestRelease('7d'));
  await expect(page.locator('.digest-total-label')).toContainText('30d');
  await expect(page.getByRole('tab', { name: '30d' })).toBeFocused();
});

for (const theme of ['light', 'dark'] as const) {
  test(`Digest panels fit desktop and preserve phone scrolling (${theme})`, async ({ page }) => {
    await page.emulateMedia({ colorScheme: theme });
    await openShell(page, { width: 1440, height: 992 });
    const scroll = page.locator('#digest-exchange .digest-messages-scroll');
    expect(await scroll.evaluate((node) => node.scrollWidth <= node.clientWidth)).toBe(true);
    const cell = page.locator('#digest-exchange td').first();
    expect(await cell.evaluate((node) => getComputedStyle(node).borderWidth)).toBe('0px');
    expect(await cell.evaluate((node) => getComputedStyle(node).fontFamily)).not.toMatch(/mono/i);
    const areas = page.locator('#digest-token-plot .tmt-ui-chart-area');
    expect(await areas.first().getAttribute('d')).toContain('C');
    expect(Number(await areas.first().evaluate((node) => getComputedStyle(node).fillOpacity))).toBe(
      0.75,
    );
    await expect(page.locator('#digest-token-plot .tmt-ui-chart-cursor')).toHaveAttribute(
      'visibility',
      'hidden',
    );
    await page.setViewportSize({ width: 390, height: 992 });
    await expect(page.locator('html')).toHaveJSProperty('scrollWidth', 390);
    expect(await scroll.evaluate((node) => node.scrollWidth <= node.clientWidth)).toBe(true);
  });
}

for (const scheme of ['light', 'dark'] as const)
  for (const width of [1440, 390, 320])
    test(`allowance supports N providers and folded windows at ${width}px ${scheme}`, async ({
      page,
    }) => {
      await page.emulateMedia({ colorScheme: scheme });
      const errors = await openShell(page, { width, height: 900 }, '?providers=4');
      const groups = page.locator('.digest-provider-group');
      await expect(groups).toHaveCount(4);
      const boxes = await groups.evaluateAll((nodes) =>
        nodes.map((node) => ({
          width: node.getBoundingClientRect().width,
          x: node.getBoundingClientRect().x,
          y: node.getBoundingClientRect().y,
        })),
      );
      expect(
        Math.max(...boxes.map((box) => box.width)) - Math.min(...boxes.map((box) => box.width)),
      ).toBeLessThan(1);
      await page.locator('.digest-other-windows > summary').click();
      await expect(page.locator('html')).toHaveJSProperty('scrollWidth', width);
      if (process.env.DIGEST_CAPTURE_DIR)
        await page.screenshot({
          fullPage: true,
          path: path.join(process.env.DIGEST_CAPTURE_DIR, `allowance-four-${scheme}-${width}.png`),
        });
      expect(errors).toEqual([]);
    });

test('an allowance-only failure does not substitute selected-range limits and recovers next refresh', async ({
  page,
}) => {
  await page.clock.install();
  await open(page, '?refresh&allowance-failure');
  await expect(page.locator('#digest-provider-codex > .digest-provider')).toBeVisible();
  await page.clock.fastForward(60_000);
  await expect.poll(() => page.evaluate(() => window.digestReads)).toBe(2);
  await expect(page.locator('#digest-tokens')).toBeVisible();
  await expect(page.locator('#digest-allowance')).toContainText('Allowance could not be read');
  await expect(page.locator('#digest-allowance .tmt-ui-meter')).toHaveCount(0);
  await expect(page.locator('#digest-provider-claude')).toHaveCount(0);
  await page.clock.fastForward(60_000);
  await expect.poll(() => page.evaluate(() => window.digestReads)).toBe(3);
  await expect(page.locator('#digest-provider-codex > .digest-provider')).toContainText('10% left');
  await expect(page.locator('#digest-allowance')).not.toContainText('Allowance could not be read');
});

test('a window disappears when the owner clock reaches its reset even if its observation is unchanged', async ({
  page,
}) => {
  await page.clock.install();
  await open(page, '?refresh&expiring-window');
  await expect(page.locator('#digest-provider-codex > .digest-provider')).toContainText('55% left');
  await page.clock.fastForward(60_000);
  await expect.poll(() => page.evaluate(() => window.digestReads)).toBe(2);
  // The meter and percent go; the card stays with its usage and says the window has reset.
  const codex = page.locator('#digest-provider-codex');
  await expect(codex).toContainText('The weekly window has reset; no new one is reported yet.');
  await expect(codex).toContainText('4K tokens in the last 7 days');
  await expect(codex.locator('.tmt-ui-meter')).toHaveCount(0);
  await expect(codex).not.toContainText('% left');
});

test('4781 merges Activity into selected Stacked/Lines and shares seat order with the Messages heatmap', async ({
  page,
}) => {
  const errors = await open(page);
  await expect(page.locator('#digest-activity')).toHaveCount(0);
  const style = page.getByRole('tablist', { name: 'Chart style', exact: true });
  await expect(style.getByRole('tab', { name: 'Stacked', exact: true })).toHaveAttribute(
    'aria-selected',
    'true',
  );
  await style.getByRole('tab', { name: 'Lines', exact: true }).click();
  await expect(style.getByRole('tab', { name: 'Lines', exact: true })).toHaveAttribute(
    'aria-selected',
    'true',
  );
  await expect(page.locator('#digest-tokens .tmt-ui-chart-line')).toHaveCount(6);
  await expect(page.locator('#digest-tokens .tmt-ui-chart-area')).toHaveCount(0);
  const sort = page.getByRole('tablist', { name: 'Seat order', exact: true });
  await sort.getByRole('tab', { name: 'Name', exact: true }).click();
  const legend = (
    await page.locator('#digest-ranking tbody th .digest-seat').allTextContents()
  ).map((name) => name.replace(/\*$/, ''));
  expect(legend).toEqual([...legend].sort((a, b) => a.localeCompare(b)));
  await expect(page.locator('#digest-exchange tbody th')).toHaveText(legend);
  await expect(page.locator('#digest-exchange thead th').filter({ hasNotText: 'From' })).toHaveText(
    legend,
  );
  const positive = await page.locator('#digest-exchange td[data-level]').evaluateAll((cells) =>
    cells.map((cell) => ({
      count: Number(cell.textContent),
      fill: getComputedStyle(cell).backgroundColor,
    })),
  );
  expect(positive.length).toBeGreaterThan(0);
  expect(new Set(positive.map((cell) => cell.fill)).size).toBeGreaterThan(1);
  await expect(page.locator('#digest-exchange td[data-self]')).toHaveCount(6);
  await page.reload();
  await expect(
    page
      .getByRole('tablist', { name: 'Seat order' })
      .getByRole('tab', { name: 'Name', exact: true }),
  ).toHaveAttribute('aria-selected', 'true');
  expect(errors).toEqual([]);
});

for (const failure of ['invalid', 'read', 'write'] as const)
  test(`seat order remains usable when local preference is ${failure}`, async ({ page }) => {
    await page.addInitScript((mode) => {
      if (mode === 'invalid') {
        if (localStorage.getItem('tmt-digest-seat-order') === null)
          localStorage.setItem('tmt-digest-seat-order', 'random');
      } else
        Object.defineProperty(Storage.prototype, mode === 'read' ? 'getItem' : 'setItem', {
          value() {
            throw new Error('blocked storage');
          },
        });
    }, failure);
    const errors = await open(page);
    const sort = page.getByRole('tablist', { name: 'Seat order', exact: true });
    await expect(sort.getByRole('tab', { name: 'Usage', exact: true })).toHaveAttribute(
      'aria-selected',
      'true',
    );
    await sort.getByRole('tab', { name: 'Name', exact: true }).click();
    await expect(sort.getByRole('tab', { name: 'Name', exact: true })).toHaveAttribute(
      'aria-selected',
      'true',
    );
    const names = (await page.locator('#digest-ranking tbody .digest-seat').allTextContents()).map(
      (name) => name.replace(/\*$/, ''),
    );
    expect(names).toEqual([...names].sort((a, b) => a.localeCompare(b)));
    await expect(page.locator('#digest-exchange tbody th')).toHaveText(names);
    await expect(
      page.locator('#digest-exchange thead th').filter({ hasNotText: 'From' }),
    ).toHaveText(names);
    await page.getByRole('tab', { name: '7d', exact: true }).click();
    await expect(sort.getByRole('tab', { name: 'Name', exact: true })).toHaveAttribute(
      'aria-selected',
      'true',
    );
    await page.reload();
    await expect(
      sort.getByRole('tab', { name: failure === 'invalid' ? 'Name' : 'Usage', exact: true }),
    ).toHaveAttribute('aria-selected', 'true');
    expect(errors).toEqual([]);
  });

test('at 1440 every provider card is whole in view: three across, the fourth wraps, no arrows', async ({
  page,
}) => {
  const errors = await open(page, '?providers=4', { width: 1440, height: 900 });
  const region = page.getByRole('region', { name: 'Provider allowances' });
  const cards = region.locator('.digest-provider-group');
  await expect(cards).toHaveCount(4);
  const frame = (await region.boundingBox())!;
  const boxes = await cards.evaluateAll((nodes) =>
    nodes.map((node) => node.getBoundingClientRect().toJSON()),
  );
  // Hiding a provider is what Ben reported (#6751): nothing is clipped or scrolled away.
  for (const box of boxes) {
    expect(box.x).toBeGreaterThanOrEqual(frame.x - 1);
    expect(box.right).toBeLessThanOrEqual(frame.x + frame.width + 1);
  }
  expect(new Set(boxes.slice(0, 3).map((box) => Math.round(box.y))).size).toBe(1);
  expect(boxes[3]!.y).toBeGreaterThan(boxes[0]!.y);
  expect(await region.evaluate((node) => node.scrollWidth - node.clientWidth)).toBeLessThanOrEqual(
    1,
  );
  await expect(page.getByRole('button', { name: 'Next provider' })).toBeHidden();
  expect(errors).toEqual([]);
});

test('at 390 the provider carousel has equal heights, a next-card cue, a count and working navigation', async ({
  page,
}) => {
  const width = 390;
  const errors = await open(page, '?providers=4', { width, height: 900 });
  const region = page.getByRole('region', { name: 'Provider allowances' });
  const cards = region.locator('.digest-provider-group');
  await expect(cards).toHaveCount(4);
  const boxes = await cards.evaluateAll((nodes) =>
    nodes.map((node) => node.getBoundingClientRect().toJSON()),
  );
  expect(
    Math.max(...boxes.map((box) => box.height)) - Math.min(...boxes.map((box) => box.height)),
  ).toBeLessThan(1);
  const frame = (await region.boundingBox())!;
  const peeking = boxes[1]!;
  expect(peeking.x).toBeLessThan(frame.x + frame.width);
  expect(peeking.right).toBeGreaterThan(frame.x + frame.width);
  const count = page.locator('.digest-carousel-count');
  await expect(count).toHaveText('1 of 4');
  await expect(page.getByRole('button', { name: 'Previous provider' })).toBeDisabled();
  await page.getByRole('button', { name: 'Next provider' }).click();
  await expect.poll(() => region.evaluate((node) => node.scrollLeft)).toBeGreaterThan(0);
  await expect(count).toHaveText('2 of 4');
  await expect(page.getByRole('button', { name: 'Previous provider' })).toBeEnabled();
  expect(await region.evaluate((node) => getComputedStyle(node).scrollSnapType)).toContain(
    'mandatory',
  );
  expect(errors).toEqual([]);
});

test('changing seat order during a pending range never restores the preceding range', async ({
  page,
}) => {
  const errors = await open(page, '?delayed-range');
  await expect(page.locator('.digest-total-label')).toContainText('24h');
  await page.getByRole('tab', { name: '7d', exact: true }).click();
  await expect.poll(() => page.evaluate(() => window.digestPending)).toContain('7d');
  await expect(page.locator('#digest-tokens')).toHaveCount(0);
  await page
    .getByRole('tablist', { name: 'Seat order' })
    .getByRole('tab', { name: 'Name', exact: true })
    .click();
  await expect(page.locator('#digest-tokens')).toHaveCount(0);
  await page.evaluate(() => window.digestRelease('7d'));
  await expect(page.locator('.digest-total-label')).toContainText('7d');
  await expect(
    page
      .getByRole('tablist', { name: 'Seat order' })
      .getByRole('tab', { name: 'Name', exact: true }),
  ).toHaveAttribute('aria-selected', 'true');
  const names = (await page.locator('#digest-ranking tbody .digest-seat').allTextContents()).map(
    (name) => name.replace(/\*$/, ''),
  );
  expect(names).toEqual([...names].sort((a, b) => a.localeCompare(b)));
  expect(errors).toEqual([]);
});
