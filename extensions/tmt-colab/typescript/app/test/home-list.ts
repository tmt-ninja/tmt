import { expect, type Locator, type Page } from '@playwright/test';

/** The home list, once the app has loaded the space. */
export const homeList = (page: Page) => page.locator('section.home');

/** The Work landing, which a bare address opens. */
export const workLanding = (page: Page) =>
  page.locator('[data-work-home] :is(.work-landing, .work-landing-empty)');

/** The page list's own address in the preview (#7113): a bare address opens Work. */
export const listUrl = (base: string) => `${base}#/work/list`;
/** The list's public address on a mount (#7113), which a mounted owner's address becomes. */
export const LIST_ADDRESS = /\/colab\/\?work=list$/;
/** A mounted owner enters through Work and uses the admitted catalog on the shell’s List route. */
export async function openMountedList(page: Page, mount: string, listPath = '/colab/?work=list') {
  await page.goto(mount);
  const admittedMount = new URL(mount, page.url());
  await expect(workLanding(page)).toBeVisible();
  const [catalog] = await Promise.all([
    page.waitForResponse(
      (response) =>
        response.request().method() === 'GET' &&
        new URL(response.url()).pathname.endsWith('/api/pages'),
    ),
    backToPageList(page),
  ]);
  expect(catalog.url()).toBe(new URL('api/pages', admittedMount).href);
  expect(catalog.ok()).toBe(true);
  await expect(homeList(page)).toBeVisible();
  await expect(page).toHaveURL(new URL(listPath, admittedMount).href);
}

/**
 * The list opens on All, but a remembered or linked tab may be another, so a spec that looks for a
 * page's row asks for All first.
 */
export async function showAllPages(page: Page) {
  const all = page.getByRole('tab', { name: /^All, \d+\+?$/ });
  await all.click();
  await expect(all).toHaveAttribute('aria-selected', 'true');
}

/** Open the shell's one child tree: the phone drawer, or the whole menu a wide screen floats from
 * the pill's head (#6997). A pick, a press outside or a dialog closes it, so a case opens it again
 * before it acts on the menu once more. */
export async function openModuleNavigation(page: Page, scope: Locator = page.locator('body')) {
  // Both accessible names belong to the same shell menu button, including after the page joins it.
  const open = scope.locator('button.tmt-ui-shell-open[aria-controls]:visible');
  await expect(open).toHaveCount(1);
  await expect(open).toBeVisible();
  if ((await open.getAttribute('aria-expanded')) !== 'true') await open.click();
  await expect(open).toHaveAttribute('aria-expanded', 'true');
  const menu = scope.locator('nav.tmt-ui-rail:visible');
  await expect(menu).toBeVisible();
  return menu;
}

/** Back through the same All pages row in the menu. */
export async function backToPageList(page: Page) {
  const menu = await openModuleNavigation(page);
  await menu.locator('a[data-id="all"]').click();
}

/** Switch among Work's secondary views through the same menu as a reader. */
export async function showWorkView(page: Page, view: 'team' | 'todos' | 'pages') {
  const menu = await openModuleNavigation(page);
  const reveal = menu.getByRole('button', { name: 'Show Work', exact: true });
  if (await reveal.isVisible()) await reveal.click();
  await menu.locator(`a[data-id="work:${view}"]`).click();
}
