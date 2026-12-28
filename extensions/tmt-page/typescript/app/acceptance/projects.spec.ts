import { expect, test, type Page } from '@playwright/test';
import { homeList, openMountedList } from '../test/home-list.js';
import { freePort, run } from './harness/ask.js';
import { pairBrowser, startDoor } from './harness/browser.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

// #9686: the projects of the browser's list are the ones of `tmt page project`.
test.afterEach(disposeActiveWorlds);

const dialog = (page: Page, name: string) => page.getByRole('dialog', { name, exact: true });

test('a project is created, renamed and deleted in the browser, and its page stays', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const { page } = await pairBrowser(world, 'projects');
    const cli = (...args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const projects = () =>
      (cli('project', 'ls').projects as { name: string; pages: number }[]).map(
        ({ name, pages }) => `${name}: ${pages}`,
      );
    const { pageId } = cli('create', '--title', 'Plan', '--structured', '--no-open') as {
      pageId: string;
    };
    await openMountedList(page, `${door.address}/x/colab/`, '/page/work/list');
    await homeList(page).getByRole('button', { name: 'Filter', exact: true }).click();
    await page.getByRole('menuitem', { name: 'Manage projects…', exact: true }).click();
    const manager = dialog(page, 'Manage projects');

    await manager.getByRole('button', { name: 'New project', exact: true }).click();
    const create = dialog(page, 'New project');
    await create.getByRole('textbox', { name: 'Project name' }).fill('research');
    await create.getByRole('button', { name: 'Create project', exact: true }).click();
    await expect(create).toHaveCount(0);
    expect(projects()).toEqual(['research: 0']);

    // The page joins from the command line: a rename takes it along, and a delete leaves it.
    cli('project', 'add', pageId, 'research');
    await homeList(page).getByRole('button', { name: 'Filter', exact: true }).click();
    await page.getByRole('menuitem', { name: 'Manage projects…', exact: true }).click();
    await manager.getByRole('button', { name: 'Rename research', exact: true }).click();
    const rename = dialog(page, 'Rename project');
    await rename.getByRole('textbox').fill('field work');
    await rename.getByRole('button', { name: 'Rename', exact: true }).click();
    await expect(manager.getByRole('status')).toHaveText('Project updated.');
    expect(projects()).toEqual(['field work: 1']);

    await manager.getByRole('button', { name: 'Delete field work', exact: true }).click();
    const remove = dialog(page, 'Delete project field work?');
    await remove.getByRole('button', { name: 'Delete', exact: true }).click();
    await expect(manager.getByText('No projects yet.')).toBeVisible();
    expect(projects()).toEqual([]);
    expect(cli('ls').pages.map((row: { pageId: string }) => row.pageId)).toEqual([pageId]);
  });
});

test("a project's prefix, order of work and repository reach the browser", async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const { page } = await pairBrowser(world, 'project-work');
    const mount = `${door.address}/x/colab/`;
    const cli = (...args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const manager = dialog(page, 'Manage projects');
    const prefix = manager.getByRole('textbox', { name: 'Work number prefix' });
    const savePrefix = manager.getByRole('button', { name: 'Save prefix for research' });
    const manageProjects = async () => {
      await openMountedList(page, mount, '/page/work/list');
      await homeList(page).getByRole('button', { name: 'Filter', exact: true }).click();
      await page.getByRole('menuitem', { name: 'Manage projects…', exact: true }).click();
    };

    // The prefix can be chosen until the first work number has it.
    cli('project', 'create', 'research');
    await manageProjects();
    await prefix.fill('LAB');
    await savePrefix.click();
    await expect(manager.getByRole('status')).toHaveText('Project updated.');
    const create = (title: string) =>
      cli('create', '--title', title, '--project', 'research', '--structured', '--no-open')
        .pageId as string;
    const plan = create('Plan');
    const report = create('Report');
    const { pages } = cli('ls') as { pages: { pageId: string; workNumber: string }[] };
    expect(pages.find((row) => row.pageId === plan)?.workNumber).toBe('LAB-1');
    await manageProjects();
    await expect(prefix).toHaveValue('LAB');
    await expect(prefix).toHaveAttribute('readonly', '');
    await expect(
      manager.getByText('This prefix is fixed because a work number has been issued.'),
    ).toBeVisible();
    await expect(savePrefix).toHaveCount(0);

    // An item moved in the order of work is still there after a reload.
    for (const [revision, item] of [plan, report].entries())
      cli('work', 'order', 'move', 'research', item, '--last', '--revision', `${revision}`);
    await page.goto(new URL('/page/?view=pages&project=research', door.origin).href);
    await page.getByRole('button', { name: 'Project order', exact: true }).click();
    const next = page.getByRole('region', { name: 'Next', exact: true });
    const order = () =>
      next
        .locator('[data-order-key]')
        .evaluateAll((rows) => rows.map((row) => row.getAttribute('data-order-key')));
    await expect.poll(order).toEqual([plan, report]);
    const second = next.locator('[data-order-key]').nth(1);
    await second.hover();
    await second.getByRole('button', { name: 'Move up', exact: true }).click();
    await expect(
      page.getByRole('status').filter({ hasText: 'Report moved to position 1.' }),
    ).toBeVisible();
    await page.reload();
    await expect.poll(order).toEqual([report, plan]);
    expect(cli('work', 'order', 'show', 'research').items).toEqual([report, plan]);

    // On a phone the blocks look as the cards of All pages, and a row without an owner has one
    // separator between its number and its time.
    const size = page.viewportSize()!;
    await page.setViewportSize({ width: 390, height: 844 });
    for(const width of [1440,390]) for(const colorScheme of ['light','dark'] as const){
      await page.setViewportSize({width,height:844});
      await page.emulateMedia({colorScheme});
      await expect.poll(order).toEqual([report,plan]);
      await page.screenshot({path:process.env.COLAB_CAPTURE_DIR+'/order-'+width+'-'+colorScheme+'.png',animations:'disabled'});
    }
    const look = await next.evaluate((card) => {
      const at = (node: Element) => node.getBoundingClientRect();
      const pills = at(document.querySelector('.work-home-projects')!);
      const above = pills.top - at(document.querySelector('.work-frame-tabs')!).bottom;
      const below = at(document.querySelector('.work-order-view')!).top - pills.bottom;
      const row = card.querySelector('[data-order-key]')!;
      const number = at(row.querySelector('.tmt-ui-work-number')!);
      const time = at(row.querySelector('.tmt-ui-work-time')!);
      const owner = getComputedStyle(row.querySelector('.tmt-ui-work-owner')!);
      return {
        spaces: [above, below].map(Math.round),
        edge: getComputedStyle(card).padding,
        radius: getComputedStyle(card).borderRadius !== '0px',
        owner: owner.display,
        together: time.left - number.right <= 8 && Math.abs(time.top - number.top) <= 2,
      };
    });
    expect(look).toEqual({
      spaces: [16, 16],
      edge: '12px',
      radius: true,
      owner: 'none',
      together: true,
    });
    await page.setViewportSize(size);

    // After a cold start the owner may not have read a page yet: its row comes by itself.
    let cold = 2;
    await page.route('**/api/pages', async (route) => {
      const response = await route.fetch();
      const list = await response.json();
      if (cold-- > 0) {
        const row = list.pages.find((entry: { pageId: string }) => entry.pageId === plan);
        delete row.summary;
        Object.assign(row, { state: null, stateError: 'page-unavailable' });
        list.projectOrders.research.items = [report];
      }
      await route.fulfill({ response, json: list });
    });
    await page.reload();
    await expect.poll(order).toEqual([report]);
    await expect.poll(order, { timeout: 15_000 }).toEqual([report, plan]);
    await page.unroute('**/api/pages');

    // A ticket number in a page of the project is a link to the project's repository.
    cli('project', 'set', 'research', '--repo', 'example/field-notes');
    cli('block', 'insert', plan, '--type', 'paragraph', '--text', 'The cause is in #123.');
    await page.goto(`${door.origin}/page/${plan}`);
    await expect(page.getByRole('link', { name: '#123', exact: true })).toHaveAttribute(
      'href',
      'https://github.com/example/field-notes/issues/123',
    );
  });
});
