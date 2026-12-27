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

    await manager.getByRole('button',{name:'New project',exact:true}).click();
    await create.getByRole('textbox',{name:'Project name'}).fill('combined');
    await create.getByRole('button',{name:'Create project',exact:true}).click();
    await expect(create).toHaveCount(0);
    expect(projects().sort()).toEqual(['combined: 0','field work: 1']);
    await homeList(page).getByRole('button',{name:'Filter',exact:true}).click();
    await page.getByRole('menuitem',{name:'Manage projects…',exact:true}).click();
    await manager.getByRole('button',{name:'Rename field work',exact:true}).click();
    await rename.getByRole('textbox').fill('combined');
    await page.screenshot({path:process.env.COLAB_CAPTURE_DIR+'/merge.png'});
    await rename.getByRole('button',{name:'Merge',exact:true}).click();
    await expect(rename).toHaveCount(0);
    expect(projects()).toEqual(['combined: 1']);
    await manager.getByRole('button', { name: 'Delete combined', exact: true }).click();
    const remove = dialog(page, 'Delete project combined?');
    await remove.getByRole('button', { name: 'Delete', exact: true }).click();
    await expect(manager.getByText('No projects yet.')).toBeVisible();
    expect(projects()).toEqual([]);
    expect(cli('ls').pages.map((row: { pageId: string }) => row.pageId)).toEqual([pageId]);
  });
});
