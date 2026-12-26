import { expect, test, type Page } from '@playwright/test';
import { capturePath } from '../e2e/captures.js';
import { expectOutsideLinkPlacement, longOutsidePath } from '../e2e/outside-link.js';
import { text } from '../src/strings.js';
import { moreAction, toolAction } from '../test/page-actions.js';
import { chatRegion, commentsClose, commentsRegion } from '../test/comments-region.js';
import {
  annotationInput,
  createPage,
  freePort,
  openChat,
  run,
  selectInRenderer,
} from './harness/ask.js';
import { pairBrowser, startDoor } from './harness/browser.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

test.afterEach(disposeActiveWorlds);

const issue = `https://github.com/example/project/issues/12/${longOutsidePath}`;
const guide = 'https://example.org/review-guide';

const discussionThread = (page: Page) =>
  commentsRegion(page)
    .locator('[data-testid="comments-panel"][data-view="discussion"]:not([hidden])')
    .getByTestId('comment-thread');

const resourceItem = (page: Page) => toolAction(page, /^Resources\b/);
const resourcePanel = (page: Page) =>
  page.getByRole('complementary', { name: text.resources.tab, exact: true });

async function openResources(page: Page) {
  await expect(page.getByRole('tab', { name: text.resources.tab, exact: true })).toHaveCount(0);
  if ((await chatRegion(page).isVisible()) && (page.viewportSize()?.width ?? 0) <= 760)
    await commentsClose(page, 'empty').click();
  await (await resourceItem(page)).click();
  const panel = resourcePanel(page);
  await expect(panel).toBeVisible();
  await expect(
    panel.getByRole('button', { name: text.resources.close, exact: true }),
  ).toBeVisible();
  await expect(moreAction(page)).toHaveAttribute('aria-expanded', 'false');
  await expect(panel.getByRole('tab')).toHaveCount(0);
  return panel.getByRole('region', { name: text.resources.tab, exact: true });
}

async function expectResourceCount(resources: ReturnType<Page['locator']>, count: number) {
  await expect(resources.locator('[data-resource-key]')).toHaveCount(count);
  const page = resources.page();
  const item = await resourceItem(page);
  await expect(item).toHaveAccessibleName(`${text.resources.tab} ${count}`);
  await expect(item.locator('.tmt-ui-menu-meta')).toHaveText(String(count));
  await page.keyboard.press('Escape');
  await expect(item).toBeHidden();
  await expect(resources).toBeVisible();
}

async function postChat(page: Page, body: string) {
  await openChat(page);
  const chat = page.getByTestId('chat-panel');
  const input = await annotationInput(chat);
  await input.fill(body);
  await input.press('Enter');
  await expect(chat.getByTestId('comment-entry').getByText(body, { exact: true })).toBeVisible();
}

async function resourceAction(page: Page, title: string, action: string) {
  await page.getByRole('button', { name: text.resources.actions(title), exact: true }).click();
  await page.getByRole('menuitem', { name: action, exact: true }).click();
}

test('Resources indexes admitted messages and retains owner removals across devices and epoch change', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const agent = await world.startAgent('resource-agent');
    const desktop = (await pairBrowser(world, 'resources-desktop')).page;
    const phone = (await pairBrowser(world, 'resources-phone')).page;
    const created = createPage(
      world,
      'Resource review',
      '<h1>Resource review</h1><p id="quote">Review the recorded issue.</p><a href="https://body.example/">Page body only</a>',
      agent.pane,
    );
    const url = new URL(created.path, door.origin).href;
    const list = () =>
      JSON.parse(
        run(world, world.binaries.colab, ['resource', 'ls', created.pageId, '--json']),
      ) as {
        pageId: string;
        revision: string;
        resources: Array<{
          key: string;
          title: string;
          group: string;
          first: { chat: boolean; recordKey: string };
          latest: { chat: boolean; recordKey: string };
        }>;
      };
    await desktop.setViewportSize({ width: 1440, height: 900 });
    await phone.setViewportSize({ width: 390, height: 900 });
    for (const page of [desktop, phone]) await page.goto(url);

    await postChat(desktop, issue);
    await postChat(desktop, guide);
    await desktop.getByRole('button', { name: text.discussionClose, exact: true }).click();
    await selectInRenderer(desktop, '#quote');
    await desktop.getByTestId('selection-ask').click();
    const annotation = desktop.getByRole('dialog', { name: 'Annotate selection' });
    const comment = await annotationInput(annotation);
    const labelled = `[Acceptance issue](${issue})`;
    await comment.fill(labelled);
    await comment.press('Enter');
    const marker = desktop.frameLocator('iframe').locator('[data-colab-thread]');
    await expect(marker).toHaveCount(1);
    const markerKey = await marker.getAttribute('data-colab-thread');
    expect(markerKey).toMatch(/^[^:]+:[^:]+$/u);
    const discussionId = markerKey!.split(':')[1]!;

    const panel = await openResources(desktop);
    const peer = await openResources(phone);
    const row = (resources: typeof panel, title: string) =>
      resources
        .getByRole('listitem')
        .filter({ has: resources.page().getByRole('button', { name: title, exact: true }) });
    for (const resources of [panel, peer]) {
      await expectResourceCount(resources, 2);
      await expect(
        resources.getByRole('searchbox', { name: 'Search resources', exact: true }),
      ).toHaveAttribute('placeholder', 'Search resources');
    }
    const resource = row(panel, 'Acceptance issue');
    await expect(resource).toContainText('Comments');
    const key = await resource.getAttribute('data-resource-key');
    expect(key).toMatch(/^url:[0-9a-f]{64}$/);
    await expect(row(peer, 'Acceptance issue')).toHaveAttribute('data-resource-key', key!);
    await expect(panel.getByText(/body\.example/u)).toHaveCount(0);
    const initial = list();
    expect(initial.pageId).toBe(created.pageId);
    expect(initial.revision).toMatch(/^v1:[0-9a-f]{64}$/u);
    expect(initial.resources.map(({ title }) => title)).toEqual(['Acceptance issue', guide]);
    expect(initial.resources.find((item) => item.key === key)).toMatchObject({
      title: 'Acceptance issue',
      group: 'github',
      first: { chat: true, recordKey: expect.stringMatching(/^comment:/u) },
      latest: { chat: false, recordKey: expect.stringMatching(/^comment:/u) },
    });

    const agentTitle =
      'Release issue: verify the deployment checklist, reviewer handoff, and fallback instructions';
    const change = JSON.parse(
      run(
        world,
        world.binaries.colab,
        [
          'resource',
          'update',
          created.pageId,
          key!,
          '--title',
          agentTitle,
          '--status',
          'ci-running',
          '--expected-revision',
          initial.revision,
          '--json',
        ],
        undefined,
        agent.pane,
      ),
    );
    expect(change.changed).toBe(true);
    const attribution = { id: agent.id, name: agent.name };
    expect(list().resources.find((item) => item.key === key)).toMatchObject({
      title: agentTitle,
      metadata: {
        agentTitle: { value: agentTitle, agent: attribution },
        status: { value: 'ci-running', agent: attribution },
      },
    });
    for (const resources of [panel, peer]) {
      const edited = row(resources, agentTitle);
      await expect(edited).toHaveAttribute('data-resource-key', key!);
      await expect(edited.locator('.tmt-ui-chip')).toHaveText('CI running');
      await expect(
        edited.getByText(text.resources.titleAndStatusBy(agent.name), { exact: true }),
      ).toBeVisible();
      await expect(
        resources.page().getByRole('button', { name: text.resources.askAgent, exact: true }),
      ).toBeVisible();
    }

    for (const [page, width] of [
      [desktop, 1440],
      [phone, 390],
    ] as const) {
      for (const theme of ['light', 'dark'] as const) {
        await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
        await page.screenshot({ path: capturePath(`resources-open-${width}-${theme}.png`) });
        const resources = page === desktop ? panel : peer;
        await row(resources, agentTitle)
          .getByRole('button', { name: agentTitle, exact: true })
          .click();
        const confirm = page.getByRole('dialog', { name: text.pageLink.external });
        await expect(confirm.locator('.page-link-url')).toHaveText(issue);
        await expectOutsideLinkPlacement(
          confirm,
          page.locator('.tmt-side-panel:not([hidden]) .tmt-side-panel-body:visible'),
        );
        await page.screenshot({
          path: capturePath(`outside-link-resources-${width}-${theme}.png`),
        });
        await confirm.press('Escape');
        await expect(confirm).toHaveCount(0);
        await page.getByRole('button', { name: text.resources.close, exact: true }).click();
        await expect(resourcePanel(page)).toBeHidden();
        await expect(moreAction(page)).toBeFocused();
        await page.screenshot({ path: capturePath(`resources-rail-${width}-${theme}.png`) });
        await openResources(page);
      }
    }
    await peer.getByRole('searchbox', { name: text.resources.search }).fill('review-guide');
    await expect(peer.locator('[data-resource-key]')).toHaveCount(1);
    await expect(row(peer, guide)).toBeVisible();
    await peer.getByRole('searchbox', { name: text.resources.search }).clear();

    await resourceAction(desktop, agentTitle, text.resources.original);
    await expect(discussionThread(desktop)).toHaveAttribute('data-thread-id', discussionId);
    const original = discussionThread(desktop).getByTestId('comment-entry');
    await expect(original).toHaveCount(1);
    await expect(original).toBeInViewport();
    await openResources(desktop);
    await resourceAction(desktop, agentTitle, text.resources.rename);
    const rename = desktop.getByRole('dialog', { name: text.resources.rename });
    await rename.getByRole('textbox', { name: text.resources.title }).fill('Stale device title');
    await resourceAction(phone, agentTitle, text.resources.rename);
    const peerRename = phone.getByRole('dialog', { name: text.resources.rename });
    await peerRename.getByRole('textbox', { name: text.resources.title }).fill('Peer title');
    await peerRename.getByRole('button', { name: text.resources.save, exact: true }).click();
    await expect(peerRename).toHaveCount(0);
    await expect(panel.locator(`[data-resource-key="${key}"]`)).toContainText('Peer title');
    await rename.getByRole('button', { name: text.resources.save, exact: true }).click();
    await expect(rename).toHaveCount(0);
    await expect(panel.getByRole('alert')).toHaveText(text.resources.stale);
    await expect(row(peer, 'Peer title')).toBeVisible();
    await resourceAction(desktop, 'Peer title', text.resources.rename);
    await rename.getByRole('textbox', { name: text.resources.title }).fill('Delivery issue');
    await rename.getByRole('button', { name: text.resources.save, exact: true }).click();
    await expect(rename).toHaveCount(0);
    await expect(row(peer, 'Delivery issue')).toHaveAttribute('data-resource-key', key!);
    await resourceAction(phone, 'Delivery issue', text.resources.pin);
    await expect(panel.getByRole('list', { name: text.resources.groups.pinned })).toContainText(
      'Delivery issue',
    );

    await resourceAction(desktop, 'Delivery issue', text.resources.remove);
    await expect(peer.locator(`[data-resource-key="${key}"]`)).toHaveCount(0);
    await expectResourceCount(panel, 1);
    await expectResourceCount(peer, 1);
    const removedRevision = list().revision;
    expect(() =>
      run(
        world,
        world.binaries.colab,
        [
          'resource',
          'update',
          created.pageId,
          key!,
          '--status',
          'closed',
          '--expected-revision',
          removedRevision,
          '--json',
        ],
        undefined,
        agent.pane,
      ),
    ).toThrow('Resource key is not in the current index');
    expect(list().revision).toBe(removedRevision);
    await phone.getByRole('button', { name: text.resources.close, exact: true }).click();
    await postChat(phone, `Reposted ${issue}`);
    await openResources(phone);
    await expect(peer.getByRole('checkbox', { name: text.resources.showRemoved })).toBeVisible();
    await expect(peer.locator(`[data-resource-key="${key}"]`)).toHaveCount(0);
    expect(list().resources.map(({ title }) => title)).toEqual([guide]);

    const epoch = () =>
      BigInt(
        JSON.parse(run(world, world.binaries.colab, ['show', created.pageId, '--json'])).page
          .epoch as string,
      );
    const beforeRotation = epoch();
    run(world, world.binaries.colab, ['page', 'compact', created.pageId, '--json']);
    for (const mode of ['link', 'private'])
      run(world, world.binaries.colab, ['share', 'mode', created.pageId, mode, '--yes', '--json']);
    expect(epoch()).toBe(beforeRotation + 1n);
    await phone.reload();
    // Only Chat follows the window across reload. Reopen Resources in the new epoch.
    await expect(moreAction(phone)).toBeVisible();
    await expect(resourcePanel(phone)).toBeHidden();
    const reopened = await openResources(phone);
    await expect(reopened.getByText(text.resources.empty, { exact: true })).toBeVisible();
    await expectResourceCount(reopened, 0);
    expect(list().resources).toEqual([]);
    await phone.getByRole('button', { name: text.resources.close, exact: true }).click();
    // Discussion records are scoped to their epoch. Repost into the new epoch to witness
    // whether the persisted removal still suppresses an admitted occurrence.
    await postChat(phone, `Reposted after rotation: ${issue}`);
    await openResources(phone);
    const showRemoved = reopened.getByRole('checkbox', { name: text.resources.showRemoved });
    await expect(showRemoved).toBeVisible();
    expect(list().resources).toEqual([]);
    await expect(reopened.locator(`[data-resource-key="${key}"]`)).toHaveCount(0);
    await showRemoved.check();
    const removed = reopened.getByRole('list', { name: text.resources.groups.removed });
    await expect(removed.locator(`[data-resource-key="${key}"]`)).toContainText('Delivery issue');
    await resourceAction(phone, 'Delivery issue', text.resources.restore);
    const pinned = reopened.getByRole('list', { name: text.resources.groups.pinned });
    await expect(pinned.locator(`[data-resource-key="${key}"]`)).toContainText('Delivery issue');
    await expect(pinned.getByText('CI running', { exact: true })).toHaveCount(0);
    await expect(
      pinned.getByText(text.resources.statusBy(agent.name), { exact: true }),
    ).toHaveCount(0);
    await expectResourceCount(reopened, 1);
    expect(list().resources).toHaveLength(1);
    expect(list().resources[0]).toHaveProperty('metadata', {
      pinned: true,
      title: 'Delivery issue',
    });
    expect(list().resources).toMatchObject([
      {
        key,
        group: 'pinned',
        title: 'Delivery issue',
        metadata: { pinned: true, title: 'Delivery issue' },
      },
    ]);
  });
});
