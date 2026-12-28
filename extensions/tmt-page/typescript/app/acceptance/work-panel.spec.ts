import { pageAction, drawerAtRest } from '../test/page-actions.js';
import { mkdirSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { expect, test, type Page, type Locator, type Route } from '@playwright/test';
import { pairBrowser, startDoor, openReaderLink } from './harness/browser.js';
import { createPage, openPage, run } from './harness/ask.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

/** Match the settled shared token, not an in-between light/dark transition frame. */
async function panelTheme(page: Page, chip: Locator, theme: string, surface: 'owner' | 'reader') {
  await page.mouse.move(0, 0);
  await page.evaluate((value) => {
    document.documentElement.dataset.theme = value;
  }, theme);
  const colors = await page.evaluate(() => {
    const probe = document.createElement('span');
    probe.style.backgroundColor = 'var(--tmt-ui-surface-hover)';
    probe.style.color = 'var(--tmt-ui-color-secondary)';
    document.body.append(probe);
    const { color, backgroundColor } = getComputedStyle(probe);
    probe.remove();
    return { color, backgroundColor };
  });
  // The owner has a transparent action on the title meta line. Readers see the bar pill.
  const meta = surface === 'owner';
  await expect(chip).toBeVisible();
  await expect(chip).toHaveCSS('color', colors.color);
  await expect(chip).toHaveCSS(
    'background-color',
    meta ? 'rgba(0, 0, 0, 0)' : colors.backgroundColor,
  );
  await expect(chip).toHaveCSS('height', meta ? '24px' : '28px');
}

/** The page's details open from the bar's status chip (#6652): a popover, or a sheet on a phone. */
async function openDetails(page: Page) {
  const trigger = page.locator(
    '.tmt-ui-topbar:visible button.page-bar-status, .page-mobile-title:visible button.page-meta-state',
  );
  await trigger.click();
  await expect(trigger).toHaveAttribute('aria-expanded', 'true');
  const details = page.locator('.page-status-details:visible');
  await expect(details).toBeVisible();
  return details;
}
const field = (details: Locator, name: string) =>
  details
    .locator('.page-status-fields dt')
    .filter({ hasText: new RegExp(`^${name}$`) })
    .locator('xpath=following-sibling::dd[1]');
/** The work band (parent and sub-pages) inside the opened details. */
const bandIn = (details: Locator) => details.getByRole('region', { name: 'Work on this page' });

test.afterEach(disposeActiveWorlds);

test('checkbox confirmation names only a unique preceding heading shown in the outline', async () => {
  await withWorld(async (world) => {
    const source = `
      <style>.private-heading { display: none }</style>
      <h2>Prepare</h2><label><input type="checkbox"> Visible task</label>
      <h2 class="private-heading">Internal draft</h2>
      <label><input type="checkbox"> Hidden-heading task</label>
      <h2>Publish</h2><p>Publish notes.</p>
      <h2>Publish</h2><label><input type="checkbox"> Duplicate-heading task</label>
      <h2>Notes</h2><p>Final notes.</p>`;
    const created = createPage(world, 'Checkbox outline match', source);
    const door = await startDoor(world);
    const browser = await pairBrowser(world, 'checkbox-outline-owner');
    const page = await openPage(door, browser, created);
    await page.setViewportSize({ width: 1920, height: 900 });
    await page.emulateMedia({ reducedMotion: 'reduce' });

    const outline = page.getByRole('navigation', { name: 'Page outline' });
    await outline.locator('.page-outline-strip').click();
    await expect(outline.getByRole('button', { name: /^Prepare/ })).toBeVisible();
    await expect(outline.getByRole('button', { name: /^Internal draft/ })).toHaveCount(0);
    await expect(outline.getByRole('button', { name: /^Publish/ })).toHaveCount(2);
    await page.keyboard.press('Escape');

    const frame = page.frameLocator('iframe');
    const dialog = page.getByRole('dialog', { name: 'Check saved checkbox?' });
    for (const [label, preview] of [
      ['Visible task', 'Visible task · Prepare'],
      ['Hidden-heading task', 'Hidden-heading task'],
      ['Duplicate-heading task', 'Duplicate-heading task'],
    ]) {
      const checkbox = frame.getByRole('checkbox', { name: label, exact: true });
      await checkbox.click();
      await expect(dialog.locator('.task-checkbox-label')).toHaveText(preview);
      await expect(dialog.getByRole('button', { name: 'Check and save' })).toBeEnabled();
      await dialog.getByRole('button', { name: 'Close checkbox confirmation' }).click();
      await expect(checkbox).not.toBeChecked();
    }
    const saved = JSON.parse(run(world, world.binaries.colab, ['read', created.pageId, '--json']));
    expect(saved.source).toBe(source);
  });
});

test('HTML checklists supply saved section progress to Work and the outline', async () => {
  await withWorld(async (world) => {
    const unchecked = '<input type="checkbox" id="review">';
    const initial = `<h2>Prepare</h2>
        <label><input type="checkbox" checked> Draft notes</label>
        <label>${unchecked} Review notes</label>
        <h2>Publish</h2><label><input type="checkbox" checked> Publish notes</label>
        <h2>Notes</h2><p>[x] Example markup</p>
        <script>window.addEventListener('message', ({ data }) => {
          if (data?.type === 'test.nominate') parent.postMessage(data.nomination, '*');
        });</script>`;
    const created = createPage(world, 'Release checklist', initial);
    const door = await startDoor(world);
    const browser = await pairBrowser(world, 'html-checklist-owner');
    await browser.context.addInitScript(() => {
      if (window !== window.parent) return;
      window.addEventListener('message', (event) => {
        if (event.data?.type === 'colab.render.height')
          document.documentElement.dataset.testRenderId = event.data.renderId;
      });
    });
    const cli = (...args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const read = () => cli('read', created.pageId).source as string;
    const sent: { type: string; operationId: string }[] = [];
    let race = false;
    let dropReply = false;
    await browser.context.routeWebSocket(/\/sync/, (ws) => {
      const server = ws.connectToServer();
      ws.onMessage((message) => {
        const frame = JSON.parse(String(message));
        if (frame.type === 'metadata' && frame.action === 'html.checkbox') {
          sent.push({ type: frame.type, operationId: frame.operationId });
          if (race) {
            race = false;
            cli('patch', created.pageId, '--find', 'Example markup', '--replace', 'Latest markup');
          }
        } else if (frame.type === 'savestatus') {
          sent.push({ type: frame.type, operationId: frame.operationId });
        }
        server.send(message);
      });
      server.onMessage((message) => {
        const frame = JSON.parse(String(message));
        if (frame.type === 'metadataresult') {
          if (dropReply) {
            dropReply = false;
            ws.close();
            return;
          }
        }
        ws.send(message);
      });
    });
    const page = await openPage(door, browser, created);
    const compactViewport = { width: 1200, height: page.viewportSize()!.height };
    await page.setViewportSize(compactViewport);
    await page.emulateMedia({ reducedMotion: 'reduce' });
    const assertWorkCounts = (done: number, inProgress: number) => {
      const counts = { done, inProgress, todo: 0, unknown: 0, total: 2 };
      expect(cli('show', created.pageId).page.sectionProgress).toEqual(counts);
      const listed = cli('ls', '--work').pages.find(
        (entry: { pageId: string }) => entry.pageId === created.pageId,
      );
      expect(listed.summary.sectionProgress).toEqual(counts);
    };
    const checkbox = page.frameLocator('iframe').getByRole('checkbox', { name: 'Review notes' });
    await expect(checkbox).not.toBeChecked();
    const outline = page.getByRole('navigation', { name: 'Page outline' });
    const assertCompactProgress = async (count: string) => {
      await expect(page.locator('.html-outline[data-compact]')).toBeVisible();
      const toggle = outline.getByRole('button', { name: 'Outline', exact: true });
      await toggle.click();
      await expect(
        outline.getByRole('button', { name: /^Prepare/ }).locator('.page-outline-section-count'),
      ).toContainText(count);
      // Total count and meter bar are removed (#7108); per-section progress stays.
      await expect(outline.locator('.page-outline-meter')).toHaveCount(0);
      await expect(outline.locator('.page-outline-progress')).toHaveCount(0);
      await toggle.click();
    };
    await assertCompactProgress('1/2');

    // Both wide viewports give the strip room beside the authored frame.
    const progress = outline.locator('.page-outline-strip');
    const prepareBar = progress.locator('.page-outline-bar').first();
    for (const width of [1440, 1920]) {
      await page.setViewportSize({ width, height: 900 });
      await expect(progress).toBeVisible();
      await expect(progress.locator('.page-outline-strip-total')).toHaveCount(0);
      await expect(prepareBar).toHaveCSS('--page-outline-share', '50%');
      await expect(progress).toHaveAccessibleName('Outline');
    }
    assertWorkCounts(1, 1);

    // The authored frame can send a valid nomination for a different task. The trusted
    // preview uses the saved label and cannot be activated by a synthetic button click.
    await expect(page.locator('html')).toHaveAttribute('data-test-render-id', /:/);
    await page.evaluate(() => {
      const frame = document.querySelector('iframe')!;
      frame.contentWindow!.postMessage(
        {
          type: 'test.nominate',
          nomination: {
            type: 'colab.render.task-checkbox',
            renderId: document.documentElement.dataset.testRenderId,
            sourceDigest: frame.dataset.sourceDigest,
            input: 0,
            rect: { x: 10, y: 10, width: 14, height: 14 },
          },
        },
        '*',
      );
    });
    const forged = page.getByRole('dialog', { name: 'Uncheck saved checkbox?' });
    await expect(forged.getByText(/Draft notes/)).toBeVisible();
    const forgedConfirm = forged.getByRole('button', { name: 'Uncheck and save' });
    await expect(forgedConfirm).toBeEnabled();
    await expect(forged).toBeFocused();
    await page.keyboard.press('Enter');
    await forgedConfirm.dispatchEvent('click');
    await page.keyboard.press('Escape');
    await expect(forged).toBeHidden();
    expect(sent).toEqual([]);
    expect(read()).toBe(initial);

    // A CLI publication races after browser confirmation and before the owner receives it.
    const dialog = page.getByRole('dialog', { name: 'Check saved checkbox?' });
    const confirm = dialog.getByRole('button', { name: 'Check and save' });
    await checkbox.click();
    await expect(dialog.getByText(/Review notes/)).toBeVisible();
    await expect(checkbox).not.toBeChecked();
    race = true;
    await confirm.click();
    await expect(dialog.getByRole('alert')).toContainText('This checkbox was not saved');
    await dialog.getByRole('button', { name: 'Close checkbox confirmation' }).click();
    const latest = initial.replace('Example markup', 'Latest markup');
    expect(read()).toBe(latest);
    expect(sent.map(({ type }) => type)).toEqual(['metadata']);

    await expect(page.frameLocator('iframe').getByText('[x] Latest markup')).toBeVisible();
    await expect(checkbox).not.toBeChecked();
    await expect(progress).toHaveAccessibleName('Outline');
    await checkbox.click();
    dropReply = true;
    await confirm.click();
    await expect(dialog).toBeHidden();
    await expect(checkbox).toBeChecked();
    await expect(progress).toHaveAccessibleName('Outline');
    await expect(progress.locator('.page-outline-strip-total')).toHaveCount(0);
    await expect(prepareBar).toHaveCSS('--page-outline-share', '100%');
    expect(sent.map(({ type }) => type)).toEqual(['metadata', 'metadata', 'savestatus']);
    expect(sent[2]?.operationId).toBe(sent[1]?.operationId);
    const checked = '<input checked type="checkbox" id="review">';
    expect(read()).toBe(latest.replace(unchecked, checked));
    await page.reload();
    await expect(checkbox).toBeChecked();
    await expect(progress).toHaveAccessibleName('Outline');
    assertWorkCounts(2, 0);
    await page.setViewportSize(compactViewport);
    await assertCompactProgress('Done');
    await page.goto(new URL('/page/?view=pages', door.origin).href);
    await expect(page).toHaveURL(/\/page\/\?view=pages$/);
    // With every checkbox checked the page is done: Work counts it and has it in no open row.
    const row = page.locator('.work-home-row').filter({ hasText: 'Release checklist' });
    await expect(
      page.locator('.work-home-recent > li').filter({ hasText: 'Release checklist' }),
    ).toBeVisible();
    await expect(page.locator('.work-home-overview > li').last()).toHaveText(
      '1Pages done in 7 days',
    );
    await expect(row).toHaveCount(0);

    await page.goBack();
    await expect(checkbox).toBeChecked();
    await checkbox.focus();
    await page.keyboard.press('Space');
    const uncheck = page.getByRole('dialog', { name: 'Uncheck saved checkbox?' });
    await expect(uncheck).toBeFocused();
    await page.keyboard.press('Tab');
    await expect(uncheck.getByRole('button', { name: 'Uncheck and save' })).toBeFocused();
    await page.keyboard.press('Enter');
    await expect(uncheck).toBeHidden();
    await expect(checkbox).not.toBeChecked();
    expect(read()).toBe(latest);
    // The page is open again, and its row has the progress of its sections.
    await page.goto(new URL('/page/?view=pages', door.origin).href);
    await expect(row.locator('.work-home-sections')).toContainText('1/2');
    await expect(page.locator('.work-home-overview > li').last()).toHaveText(
      '0Pages done in 7 days',
    );
  });
});

test('an open linked PR supplies the owner page status', async () => {
  await withWorld(async (world) => {
    const result = JSON.stringify({
      data: {
        repository: {
          pullRequest: {
            state: 'OPEN',
            mergeCommit: null,
            commits: { nodes: [{ commit: { statusCheckRollup: { state: 'PENDING' } } }] },
          },
        },
      },
    });
    writeFileSync(join(world.root, 'wrap', 'gh'), `#!/bin/sh\nprintf '%s\\n' '${result}'\n`, {
      mode: 0o700,
    });
    const created = createPage(
      world,
      'Linked work',
      '<p><a href="https://github.com/example/project/pull/42">Review</a></p>',
    );
    const door = await startDoor(world);
    const browser = await pairBrowser(world, 'work-facts-owner');
    const page = await openPage(door, browser, created);
    const status = page.getByRole('button', { name: 'Waiting for CI, show status details' });
    await expect(status).toBeVisible();
    await status.click();
    await expect(page.getByText(/PR #42.*CI pending/)).toBeVisible();
    const shown = JSON.parse(run(world, world.binaries.colab, ['show', created.pageId, '--json']));
    expect(shown.page.computedStatus.state).toBe('waiting-ci');
    const listed = JSON.parse(run(world, world.binaries.colab, ['ls', '--json']));
    expect(
      listed.pages.find((entry: { pageId: string }) => entry.pageId === created.pageId)
        .computedStatus.state,
    ).toBe('waiting-ci');
  });
});

test('an owner can ignore and restore a title-bound PR', async () => {
  await withWorld(async (world) => {
    world.linkExtensions();
    const cli = (args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const created = cli(['create', '--title', 'Release review', '--project', 'Atlas', '--no-open']);
    cli(['project', 'set', 'Atlas', '--repo', 'example/project']);
    const rows = JSON.stringify([
      { number: 42, title: 'Ship [atlas-1]' },
      { number: 43, title: 'ATLAS-10 is separate' },
    ]);
    const facts = JSON.stringify({
      data: {
        repository: { pullRequest: { state: 'OPEN', mergeCommit: null, commits: { nodes: [] } } },
      },
    });
    writeFileSync(
      join(world.root, 'wrap', 'gh'),
      `#!/bin/sh
case "$1" in
 pr) printf '%s\n' '${rows}' ;;
 api) printf '%s\n' '${facts}' ;;
 *) exit 1 ;;
esac
`,
      { mode: 0o700 },
    );
    const door = await startDoor(world);
    const browser = await pairBrowser(world, 'title-match-owner');
    const page = await openPage(door, browser, created);
    await page.getByRole('button', { name: 'Waiting for CI, show status details' }).click();
    await expect(page.locator('.work-pull-details').filter({ hasText: 'PR #42' })).toContainText(
      'Matched by title: ATLAS-1',
    );
    await expect(page.getByText(/PR #43/)).toHaveCount(0);
    await page.getByRole('button', { name: 'Ignore', exact: true }).click();
    await expect(page.locator('.work-pull-details').filter({ hasText: 'PR #42' })).toContainText(
      'Ignored',
    );
    // The bar's chip follows at once, with the details still open (#6652).
    await expect(
      page.getByRole('button', { name: 'Discussing, show status details' }),
    ).toContainText('Discussing');
    await page.getByRole('button', { name: 'Restore', exact: true }).click();
    await expect(
      page.getByRole('button', { name: 'Waiting for CI, show status details' }),
    ).toContainText('Waiting for CI');
    await expect(page.locator('.work-pull-details').filter({ hasText: 'PR #42' })).toContainText(
      'Matched by title: ATLAS-1',
    );
    await expect(page.getByRole('button', { name: 'Ignore', exact: true })).toBeVisible();
  });
});

test('a released HTML page with no to-dos is done', async () => {
  await withWorld(async (world) => {
    const merged = JSON.stringify({
      data: {
        repository: {
          pullRequest: {
            state: 'MERGED',
            mergeCommit: { oid: 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa' },
            commits: { nodes: [{ commit: { statusCheckRollup: { state: 'SUCCESS' } } }] },
          },
        },
      },
    });
    writeFileSync(
      join(world.root, 'wrap', 'gh'),
      `#!/bin/sh
case "$4" in
  graphql) printf '%s\n' '${merged}' ;;
  *releases*) printf '%s\n' '["v1.0.0"]' ;;
  *compare*) printf '%s\n' '{"status":"behind"}' ;;
  *) exit 1 ;;
esac
`,
      { mode: 0o700 },
    );
    const created = createPage(
      world,
      'Released HTML',
      '<p><a href="https://github.com/example/project/pull/42">Review</a></p>',
    );
    const door = await startDoor(world);
    const browser = await pairBrowser(world, 'released-html-owner');
    const page = await openPage(door, browser, created);
    await expect(page.getByRole('button', { name: 'Done, show status details' })).toBeVisible();
    await expect(field(await openDetails(page), 'Last activity')).toBeVisible();
    const shown = JSON.parse(run(world, world.binaries.colab, ['show', created.pageId, '--json']));
    expect(shown.page.computedStatus.state).toBe('done');
  });
});

test('new empty parent and sub-page show discussing with page activity', async () => {
  await withWorld(async (world) => {
    world.linkExtensions();
    const colab = (args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const parent = colab(['create', '--structured', '--title', 'Empty parent', '--no-open']);
    colab(['subpage', 'create', parent.pageId, '--title', 'Empty child']);
    const door = await startDoor(world);
    const browser = await pairBrowser(world, 'empty-work-owner');
    const page = await openPage(door, browser, parent);
    await expect(
      page.getByRole('button', { name: 'Discussing, show status details' }),
    ).toBeVisible();
    const details = await openDetails(page);
    await expect(field(details, 'Last activity')).toBeVisible();
    await details.getByRole('button', { name: '1 sub-page' }).click();
    await details.getByRole('link', { name: 'Empty child', exact: true }).click();
    await expect(page.getByRole('heading', { name: /Empty child/ })).toBeVisible();
    await expect(
      page.getByRole('button', { name: 'Discussing, show status details' }),
    ).toBeVisible();
  });
});

test('the owner can confirm, move, and clear a team Work page', async () => {
  await withWorld(async (world) => {
    world.linkExtensions();
    const cli = (args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const create = (title: string) => cli(['create', '--title', title, '--no-open']);
    const child = create('Team page draft');
    const parent = create('Parent Work page');
    const descendant = create('Cycle candidate');
    cli(['set', parent.pageId, '--team', 'parent-team']);
    cli(['set', descendant.pageId, '--team', 'descendant-team']);
    cli(['subpage', 'attach', child.pageId, descendant.pageId]);
    const door = await startDoor(world);
    const owner = await pairBrowser(world, 'team-settings-owner');
    const page = await openPage(door, owner, child);
    const openSettings = async () => {
      await (await pageAction(page, 'Set as team Work page…')).click();
      const dialog = page.getByRole('dialog', { name: 'Team Work page', exact: true });
      await expect(dialog).toBeVisible();
      return dialog;
    };
    let settings = await openSettings();
    const team = settings.getByRole('textbox', { name: 'Team name', exact: true });
    const submit = settings.getByRole('button', { name: 'Save team', exact: true });
    await team.fill('Not valid');
    await expect(submit).toBeDisabled();
    await team.fill('parent-team');
    await expect(submit).toBeDisabled();
    await expect(settings.getByRole('alert')).toHaveText('This team already has a Work page.');
    await expect(
      settings.getByRole('button', { name: 'Open Parent Work page', exact: true }),
    ).toBeVisible();
    await team.fill('child-team');
    await settings.getByRole('combobox', { name: 'Parent Work page' }).click();
    const option = page.getByRole('option', {
      name: 'parent-team · Parent Work page',
      exact: true,
    });
    await expect(option).toBeVisible();
    await expect(page.getByRole('option', { name: /Cycle candidate/ })).toHaveCount(0);
    await option.click();
    await submit.click();
    await expect(settings).toBeHidden();
    await page.reload();
    settings = await openSettings();
    await expect(settings.getByRole('textbox', { name: 'Team name' })).toHaveValue('child-team');
    await expect(settings.getByRole('combobox', { name: 'Parent Work page' })).toHaveText(
      'parent-team · Parent Work page',
    );
    await settings.getByRole('button', { name: 'Clear team', exact: true }).click();
    await expect(settings).toBeHidden();
    settings = await openSettings();
    await expect(settings.getByRole('textbox', { name: 'Team name' })).toHaveValue('');
    await expect(settings.getByRole('button', { name: 'Clear team', exact: true })).toHaveCount(0);
  });
});

test('CLI work fields and to-do numbers appear on the owner page', async () => {
  await withWorld(async (world) => {
    world.linkExtensions();
    await world.startAgent('release-coordination-agent');
    const colab = (args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const created = colab([
      'create',
      '--title',
      'Release readiness and cross-team delivery plan',
      '--project',
      'Colab',
      '--no-open',
    ]);
    colab([
      'set',
      created.pageId,
      '--owner',
      'release-coordination-agent',
      '--priority',
      'high',
      '--next',
      'Review the result',
    ]);
    colab(['block', 'insert', created.pageId, '--type', 'todo', '--text', 'Ship the fix']);
    colab(['block', 'insert', created.pageId, '--type', 'todo', '--text', 'Review the change']);
    colab(['block', 'insert', created.pageId, '--type', 'todo', '--text', 'Publish the release']);
    const parent = colab(['create', '--title', 'Release coordination', '--no-open']);
    colab(['subpage', 'attach', parent.pageId, created.pageId]);
    for (const title of ['Investigate', 'Implement', 'Verify'])
      colab(['subpage', 'create', created.pageId, '--title', title]);
    const door = await startDoor(world);
    const browser = await pairBrowser(world, 'work-fields-owner');
    const page = await openPage(door, browser, created);
    // The page's heading carries the number (#6611). At rest a wide bar leaves the title and its
    // number to the heading (#6997, Ben's D3); the page's tab names it and, once the heading scrolls
    // under the bar, its state stands at the bar's other end (#8814).
    await expect(page.getByRole('heading').locator('.colab-work-number')).toHaveText('COLAB-1');
    await expect(page.getByRole('banner').locator('.page-state-chip')).toHaveCount(0);
    // Scrolled under the bar, the heading hands the bar the page's state; it keeps its number. This page
    // is short, so a wide window 200px tall makes it scroll.
    // The blocks and the related pages arrive after the heading. Until both are there, the end of
    // the page is too near the top for the heading to leave the window (#8189).
    await expect(
      page.locator('[data-block-id]').filter({ hasText: 'Publish the release' }),
    ).toBeVisible();
    await expect(page.locator('.related-pages')).toBeVisible();
    const size = page.viewportSize()!;
    await page.setViewportSize({ width: size.width, height: 200 });
    await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
    await expect(page.getByRole('banner').locator('.page-state-chip'))
      .toBeVisible()
      .catch(async (error: Error) => {
        // Says whether the page was too short, moved back, or missed the scroll (#8189).
        const state = await page.evaluate(() => ({
          scrollY: window.scrollY,
          pageHeight: document.documentElement.scrollHeight,
          windowHeight: window.innerHeight,
          headingBottom: document.querySelector('.page-mobile-title h1')?.getBoundingClientRect()
            .bottom,
        }));
        throw new Error(`${error.message}\nThe page was: ${JSON.stringify(state)}`);
      });
    await expect(page.getByRole('heading').locator('.colab-work-number')).toHaveText('COLAB-1');
    await page.evaluate(() => window.scrollTo(0, 0));
    await page.setViewportSize(size);
    await expect(page.getByRole('banner').locator('.page-state-chip')).toHaveCount(0);
    // The page metadata names the project; More still opens the editable picker.
    await expect(page.locator('.page-mobile-title:visible .page-meta-label')).toHaveText('#Colab');
    await page.getByRole('button', { name: 'More', exact: true }).click();
    await page.getByRole('menuitem', { name: 'Projects…' }).click();
    await expect(page.getByRole('menuitemcheckbox', { name: 'Colab' })).toHaveAttribute(
      'aria-checked',
      'true',
    );
    await page.keyboard.press('Escape');
    const fields = await openDetails(page);
    await expect(field(fields, 'Priority')).toHaveText('↑ High');
    await expect(field(fields, 'Owner')).toHaveText(/release-coordination-agent$/);
    await expect(field(fields, 'Next')).toHaveText('Review the result');
    await expect(fields.getByRole('button', { name: '3 sub-pages' })).toBeVisible();
    await page.keyboard.press('Escape');
    await expect(fields).toHaveCount(0);
    await expect(page.getByText('COLAB-2', { exact: true })).toBeVisible();
    await expect(page.locator('[data-block-id]').filter({ hasText: 'Ship the fix' })).toBeVisible();
    const prior = new Set<string>(
      colab(['block', 'ls', created.pageId]).blocks.map((block: { id: string }) => block.id),
    );
    let earlyCliLookup = false;
    await page.route('**/api/work-numbers', async (route) => {
      const response = await route.fetch();
      const body = (await response.json()) as { pageId: string; numbers: Record<string, string> };
      const requested = route.request().postDataJSON() as { blocks: string[] };
      if (!earlyCliLookup && requested.blocks.some((id) => !prior.has(id))) {
        earlyCliLookup = true;
        body.numbers = Object.fromEntries(
          Object.entries(body.numbers).filter(([id]) => prior.has(id)),
        );
      }
      await route.fulfill({ response, json: body });
    });
    colab(['block', 'insert', created.pageId, '--type', 'todo', '--text', 'Verify live numbering']);
    await expect(page.getByRole('checkbox', { name: 'Verify live numbering' })).toBeVisible();
    await expect(page.getByText('COLAB-5', { exact: true })).toBeVisible();
    expect(earlyCliLookup).toBe(true);
    await page.unroute('**/api/work-numbers');
    // Model the owner's first lookup arriving before its new to-do number is allocated.
    const known = new Set<string>(
      colab(['block', 'ls', created.pageId]).blocks.map((block: { id: string }) => block.id),
    );
    let earlyLookup = false;
    await page.route('**/api/work-numbers', async (route) => {
      const response = await route.fetch();
      const body = (await response.json()) as { pageId: string; numbers: Record<string, string> };
      const requested = route.request().postDataJSON() as { blocks: string[] };
      if (!earlyLookup && requested.blocks.some((id) => !known.has(id))) {
        earlyLookup = true;
        body.numbers = Object.fromEntries(
          Object.entries(body.numbers).filter(([id]) => known.has(id)),
        );
      }
      await route.fulfill({ response, json: body });
    });
    await page.locator('[data-block-id]').filter({ hasText: 'Publish the release' }).hover();
    await page.getByRole('button', { name: 'Insert block' }).click();
    await page
      .getByRole('listbox', { name: 'Insert a block' })
      .getByRole('option', { name: /To-do/ })
      .click();
    await expect(page.getByText('COLAB-6', { exact: true })).toBeVisible();
    expect(earlyLookup).toBe(true);
    const todo = page.getByRole('checkbox', { name: 'Ship the fix' });
    await todo.check();
    await expect(todo).toBeChecked();
    const persisted = (name: string) => {
      const listing = colab(['block', 'ls', created.pageId]);
      return listing.blocks.find((block: { text?: { s?: string } }) => block.text?.s === name)
        ?.props?.checked;
    };
    await expect.poll(() => persisted('Ship the fix')).toBe(true);
    await page.getByRole('checkbox', { name: 'Review the change' }).check();
    await expect.poll(() => persisted('Review the change')).toBe(true);
    await expect(page.getByText('COLAB-2', { exact: true })).toBeVisible();
    const captures = process.env.COLAB_WORK_FIELDS_CAPTURE_DIR;
    if (captures) {
      mkdirSync(captures, { recursive: true });
      for (const width of [1440, 1100, 800, 390])
        for (const theme of ['light', 'dark']) {
          await page.setViewportSize({ width, height: 900 });
          await page.reload();
          await expect(page.getByRole('checkbox', { name: 'Ship the fix' })).toBeChecked();
          await expect(page.getByRole('checkbox', { name: 'Review the change' })).toBeChecked();
          if (width <= 900) await expect(page.locator('.page-mobile-title')).toBeVisible();
          await expect(
            (await openDetails(page)).getByRole('button', {
              name: 'Parent · Release coordination',
            }),
          ).toBeVisible();
          await page.evaluate((value) => {
            document.documentElement.dataset.theme = value;
          }, theme);
          await page.screenshot({
            path: `${captures}/filled-high-${width}-${theme}.png`,
            animations: 'disabled',
          });
        }
      await page.setViewportSize(size);
    }
    colab(['set', created.pageId, '--clear-owner', '--priority', 'low']);
    await test.step('the status line is in its column from its first frame', async () => {
      // A page of blocks lays out its title's column before its blocks are read, so the status
      // button never slides into place as the page opens (#7519, #7408).
      await page.addInitScript(() => {
        const scope = globalThis as unknown as { firstStatusX?: number };
        const look = () => {
          const button = [
            ...document.querySelectorAll<HTMLElement>(
              '.page-mobile-title .page-meta-line button.page-meta-state',
            ),
          ].find((node) => node.offsetParent !== null);
          if (button) scope.firstStatusX = button.getBoundingClientRect().x;
          else requestAnimationFrame(look);
        };
        requestAnimationFrame(look);
      });
      const trigger = page.locator(
        '.page-mobile-title:visible .page-meta-line button.page-meta-state',
      );
      const rest = page.viewportSize()!;
      // Cover a page with no headings first, then the expanded column and collapsed ticks.
      for (const width of [undefined, 1440, 1100]) {
        if (width !== undefined) {
          if (width === 1440) {
            colab([
              'block',
              'insert',
              created.pageId,
              '--type',
              'heading',
              '--text',
              'Release notes',
            ]);
            await page.evaluate(() => localStorage.setItem('tmt:colab:outline-pin', 'pinned'));
          } else await page.evaluate(() => localStorage.removeItem('tmt:colab:outline-pin'));
          await page.setViewportSize({ width, height: rest.height });
        }
        await page.reload();
        await expect(
          page.locator('[data-block-id]').filter({ hasText: 'Ship the fix' }),
        ).toBeVisible();
        if (width === 1440)
          await expect(
            page.locator('.tmt-side-rail .page-outline[data-inline-pinned]'),
          ).toBeVisible();
        if (width === 1100)
          await expect(page.locator('.tmt-side-rail .page-outline-strip')).toBeVisible();
        await trigger.evaluate(() => document.fonts.ready.then(() => undefined));
        await trigger.click({ trial: true });
        const first = await page.evaluate(
          () => (globalThis as unknown as { firstStatusX?: number }).firstStatusX,
        );
        const mounted = (await trigger.boundingBox())!.x;
        if (captures && width !== undefined) {
          for (const theme of ['light', 'dark']) {
            await page.evaluate((value) => {
              document.documentElement.dataset.theme = value;
            }, theme);
            await page.screenshot({
              path: join(captures, `pinned-${width}-${theme}.png`),
              animations: 'disabled',
            });
          }
        }
        expect(first, `status at ${width ?? rest.width}px`).toBeCloseTo(mounted, 0);
      }
      await page.evaluate(() => localStorage.removeItem('tmt:colab:outline-pin'));
      await page.setViewportSize(rest);
    });
    for (const action of ['aim', 'press', 'open']) {
      await test.step(`${action} across projects and Work facts`, async () => {
        const factsPath = /\/api\/work-facts$/;
        const pagesPath = /\/api\/pages$/;
        let releaseFacts!: () => void;
        const factsHeld = new Promise<void>((resolve) => {
          releaseFacts = resolve;
        });
        const holdFacts = async (route: Route) => {
          if (route.request().postDataJSON()?.pageId === created.pageId) await factsHeld;
          await route.continue();
        };
        let releaseProjects!: () => void;
        const projectsHeld = new Promise<void>((resolve) => {
          releaseProjects = resolve;
        });
        let catalogReads = 0;
        const holdProjects = async (route: Route) => {
          // Admit the page before letting the header's separate catalog lookup finish.
          if (++catalogReads > 2) await projectsHeld;
          await route.continue();
        };
        await page.route(pagesPath, holdProjects);
        await page.route(factsPath, holdFacts);
        try {
          await page.reload();
          const meta = page.locator('.page-mobile-title:visible .page-meta-line');
          const trigger = meta.locator('button.page-meta-state');
          await expect(trigger).toHaveAttribute('data-state', 'checking');
          await expect(meta.locator('button.page-meta-add:disabled')).toHaveCount(1);
          const showProjects = async () => {
            releaseProjects();
            await expect(meta.locator('.page-meta-label')).toHaveText('#Colab');
          };
          const showFacts = async () => {
            releaseFacts();
            await expect(trigger).toHaveAttribute('data-state', 'discussing');
            await expect(meta.getByText(/^Updated /)).toBeVisible();
          };
          if (action === 'open') {
            // #7208: finish the click before either response. Check expansion, the body
            // layer and the refreshed headline separately for the hosted failure report.
            await openDetails(page);
            const layer = page.locator('body > [data-tmt-ui-layers] .page-status-details');
            const headline = layer.locator('.page-status-headline strong');
            await expect(layer).toBeVisible();
            await expect(headline).toHaveText('Checking…');
            await showProjects();
            await expect(layer).toBeVisible();
            await showFacts();
            await expect(headline).toHaveText('Discussing');
          } else {
            const press = action === 'press';
            await trigger.evaluate(() => document.fonts.ready.then(() => undefined));
            await trigger.click({ trial: true });
            const box = (await trigger.boundingBox())!;
            const x = box.x + box.width / 2;
            const y = box.y + box.height / 2;
            await page.mouse.move(x, y);
            if (press) await page.mouse.down();
            try {
              await showProjects();
              expect(await trigger.boundingBox()).toEqual(box);
              await showFacts();
              const settled = (await trigger.boundingBox())!;
              // New status text can change the width. The leading edge and row stay fixed.
              expect({ x: settled.x, y: settled.y, height: settled.height }).toEqual({
                x: box.x,
                y: box.y,
                height: box.height,
              });
              expect(
                await trigger.evaluate(
                  (button, point) => button.contains(document.elementFromPoint(point.x, point.y)),
                  { x, y },
                ),
              ).toBe(true);
            } finally {
              if (press) await page.mouse.up();
            }
            if (!press) await page.mouse.click(x, y);
          }
          const cleared = page.locator('.page-status-details:visible');
          await expect(cleared).toBeVisible();
          await expect(field(cleared, 'Priority')).toHaveText('Low');
          await expect(field(cleared, 'Owner')).toHaveCount(0);
          await page.keyboard.press('Escape');
          await expect(cleared).toBeHidden();
        } finally {
          releaseProjects();
          releaseFacts();
          await page.unroute(pagesPath, holdProjects);
          await page.unroute(factsPath, holdFacts);
        }
      });
    }
    await test.step('a failed first read says that the status is unknown', async () => {
      const factsPath = /\/api\/work-facts$/;
      const fail = (route: Route) => route.abort();
      await page.route(factsPath, fail);
      await page.reload();
      const trigger = page.locator('.page-mobile-title:visible button.page-meta-state');
      await expect(trigger).toHaveText('Status unknown');
      await expect(trigger).toHaveAttribute('data-state', 'unknown');
      await page.unroute(factsPath, fail);
      await page.reload();
      await expect(trigger).toHaveText('Discussing');
    });
    if (captures) {
      for (const width of [1440, 1100, 800, 390])
        for (const theme of ['light', 'dark']) {
          await page.setViewportSize({ width, height: 900 });
          await page.reload();
          await expect(page.getByRole('checkbox', { name: 'Ship the fix' })).toBeChecked();
          await expect(page.getByRole('checkbox', { name: 'Review the change' })).toBeChecked();
          if (width <= 900) await expect(page.locator('.page-mobile-title')).toBeVisible();
          await expect(
            (await openDetails(page)).getByRole('button', {
              name: 'Parent · Release coordination',
            }),
          ).toBeVisible();
          await page.evaluate((value) => {
            document.documentElement.dataset.theme = value;
          }, theme);
          await page.screenshot({
            path: `${captures}/filled-low-${width}-${theme}.png`,
            animations: 'disabled',
          });
        }
    }
    colab(['set', created.pageId, '--owner', 'release-coordination-agent', '--priority', 'high']);
    colab(['share', 'mode', created.pageId, 'link', '--yes']);
    const link = colab(['share', 'link', 'add', created.pageId, '--yes']);
    const reader = await openReaderLink(world, door, link.readerPath, 'work-fields-reader');
    // A reader's bar mark opens the owner's own fields (#6679).
    await reader.page.getByRole('banner').locator('.page-bar-status').click();
    const details = reader.page.locator('.page-status-details:visible');
    await expect(details.locator('.page-status-fields')).toContainText('↑ High');
    await expect(details.locator('.page-status-fields')).toContainText(
      'release-coordination-agent',
    );
    await expect(reader.page.locator('.colab-work-number:visible')).toHaveCount(0);
  });
});

test('manual state persists, an empty page offers Add to the owner only, and share readers have no owner controls', async () => {
  await withWorld(async (world) => {
    const created = createPage(world, 'Status panel', '<h1>Status panel source</h1>');
    const colab = (args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const before = colab(['show', created.pageId]);
    expect(before.page.state).toBe('todo');
    expect(before.page.progress).toEqual({ done: 0, inProgress: 0, todo: 0, unknown: 0, total: 0 });
    const door = await startDoor(world);
    const browser = await pairBrowser(world, 'status-owner');
    const page = await openPage(door, browser, created);
    // An empty page keeps its state on the title's meta line (#7305) and offers Add in the page
    // menu (#6652).
    const status = page.locator('.page-mobile-title:visible .page-meta-state');
    await expect(status).toBeVisible();
    const details = await openDetails(page);
    await expect(details.locator('.work-toggle')).toHaveCount(0);
    await page.keyboard.press('Escape');
    await expect(details).toHaveCount(0);
    await expect(status).toBeFocused();
    await page.getByRole('button', { name: 'More', exact: true }).click();
    await expect(page.getByRole('menuitem', { name: 'Add a sub-page' })).toBeVisible();
    await page.getByRole('menuitem', { name: 'Manual page state…' }).click();
    const stateDrawer = page.getByRole('dialog', { name: 'Page state' });
    await drawerAtRest(page);
    await stateDrawer.getByRole('button', { name: /^Page state:/ }).click();
    await page.getByRole('menuitemradio', { name: 'Done', exact: true }).click();
    await expect.poll(() => colab(['show', created.pageId]).page.state).toBe('done');
    await stateDrawer.getByRole('button', { name: 'Close Page state' }).click();
    const after = colab(['show', created.pageId]);
    expect(after.page.state).toBe('done');
    expect(after.page.progress).toEqual(before.page.progress);
    await page.reload();
    await expect(status).toBeVisible();
    await expect((await openDetails(page)).locator('.work-toggle')).toHaveCount(0);
    await page.keyboard.press('Escape');
    const captures = process.env.COLAB_STATUS_CAPTURE_DIR;
    if (captures) {
      mkdirSync(captures, { recursive: true });
      for (const width of [390, 1440])
        for (const theme of ['light', 'dark']) {
          await page.setViewportSize({ width, height: 900 });
          await panelTheme(page, status, theme, 'owner');
          await page.screenshot({
            path: `${captures}/status-owner-empty-${width}-${theme}.png`,
          });
        }
    }
    colab(['share', 'mode', created.pageId, 'link', '--yes']);
    const link = colab(['share', 'link', 'add', created.pageId, '--yes']);
    const reader = await openReaderLink(world, door, link.readerPath, 'status-reader');
    // The reader names the manual state as the page state (#6679); it offers no control over it.
    const mark = reader.page.getByRole('banner').locator('.page-bar-status');
    await expect(mark).toHaveAccessibleName('Page state: Done, show details');
    await mark.click();
    const shared = reader.page.locator('.page-status-details:visible');
    await expect(shared.locator('.page-status-headline')).toHaveText(/^Page state\s*Done$/);
    await expect(shared.locator('.work-toggle')).toHaveCount(0);
    await expect(shared.getByRole('button', { name: /Page state/ })).toHaveCount(0);
    await expect(shared.getByRole('button', { name: 'Add', exact: true })).toHaveCount(0);
    expect(
      reader.requests.filter((request) => /summary-details|api\/space/.test(request.url)),
    ).toEqual([]);
    if (captures)
      for (const width of [390, 1440])
        for (const theme of ['light', 'dark']) {
          await reader.page.setViewportSize({ width, height: 900 });
          // The phone sheet hides the banner from the accessibility tree while open.
          // Check the rendered pill without closing the details being captured.
          await expect(shared).toBeVisible();
          await panelTheme(reader.page, reader.page.locator('.page-bar-status'), theme, 'reader');
          await reader.page.screenshot({
            path: `${captures}/status-reader-null-${width}-${theme}.png`,
          });
        }
  });
});

test('opening a page with sub-pages reads details once and lists the child', async () => {
  await withWorld(async (world) => {
    const parent = createPage(world, 'Status parent', '<h1>Status parent source</h1>');
    const child = createPage(world, 'Status child', '<h1>Status child source</h1>');
    const colab = (args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    colab(['subpage', 'attach', parent.pageId, child.pageId]);
    const door = await startDoor(world);
    const browser = await pairBrowser(world, 'progress-open');
    let reads = 0;
    browser.context.on('request', (request) => {
      if (new URL(request.url()).pathname.endsWith(`/api/pages/${parent.pageId}/summary-details`))
        reads++;
    });
    const page = await openPage(door, browser, parent);
    const band = bandIn(await openDetails(page));
    await expect(band.locator('.work-toggle')).toHaveAccessibleName('1 sub-page');
    await band.locator('.work-toggle').click();
    await expect(band.getByRole('link', { name: 'Status child', exact: true })).toBeVisible();
    expect(reads).toBe(1);
  });
});

test('sub-pages attach, get created and detach at any depth through the owner admission', async () => {
  await withWorld(async (world) => {
    const top = createPage(world, 'Attach top', '<h1>Top</h1>');
    const middle = createPage(world, 'Attach middle', '<h1>Middle</h1>');
    const grand = createPage(world, 'Grand page', '<h1>Grand</h1>');
    const colab = (args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    colab(['subpage', 'attach', top.pageId, middle.pageId]);
    const door = await startDoor(world);
    const browser = await pairBrowser(world, 'attach-owner');
    // The middle page already has a parent and still takes a child of its own (#5820).
    const page = await openPage(door, browser, middle);
    await page.getByRole('button', { name: 'More', exact: true }).click();
    await page.getByRole('menuitem', { name: 'Add a sub-page' }).click();
    const dialog = page.getByRole('dialog', { name: 'Add a sub-page to “Attach middle”' });
    await dialog.getByRole('combobox').fill('Attach');
    await expect(dialog.getByRole('option', { name: /Attach top/ })).toHaveCount(0);
    await expect(dialog.getByText('No page matches.')).toBeVisible();
    await dialog.getByRole('combobox').fill('Grand');
    await dialog.getByRole('option', { name: /Grand page/ }).click();
    await expect(dialog).toHaveCount(0);
    const listed = () => colab(['subpage', 'ls', middle.pageId]).children as string[];
    expect(listed()).toEqual([grand.pageId]);
    let band = bandIn(await openDetails(page));
    await band.locator('.work-toggle').click();
    await expect(band.getByRole('link', { name: 'Grand page', exact: true })).toBeVisible();
    // Create makes the page with the typed name and attaches it.
    await band.locator('.work-add-row').getByRole('button', { name: 'Add', exact: true }).click();
    await dialog.getByRole('combobox').fill('Made here');
    await page.keyboard.press('Enter');
    await expect(dialog).toHaveCount(0);
    const [, made] = listed();
    expect(made).toBeDefined();
    expect(colab(['show', made]).page.title).toBe('Made here');
    // Add replaced the details; open them again for the list.
    band = bandIn(await openDetails(page));
    await band.locator('.work-toggle').click();
    // Detach removes the link only: the page stays.
    await band.getByRole('link', { name: 'Grand page', exact: true }).hover();
    await band.getByRole('button', { name: 'More for Grand page' }).click();
    await page.getByRole('menuitem', { name: 'Detach' }).click();
    await expect(band.getByRole('link', { name: 'Grand page', exact: true })).toHaveCount(0);
    expect(listed()).toEqual([made]);
    expect(colab(['show', grand.pageId]).page.title).toBe('Grand page');
  });
});
