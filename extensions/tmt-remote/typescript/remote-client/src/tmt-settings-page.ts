/** TMT Settings follows the shell's section menu. General owns browser appearance and Core's
 * settings; Identities has a read-only table and local detail; Modules and Drivers & hooks list
 * read-only records. SettingsSource owns the records; only the shared browser theme choice is
 * persisted. */
import { coreSettings, type CoreSettings } from './core-settings.js';
import { coreSettingsView } from './tmt-settings-core.js';
import { driversView } from './tmt-settings-drivers.js';
import { identitiesView } from './tmt-settings-identities.js';
import { modulesView } from './tmt-settings-modules.js';
import { element, settingsCard } from './tmt-settings-parts.js';
import { pageLoading } from './page-loading.js';
import { notAvailable } from './not-available.js';
import { createIcon } from '@tmt/browser-ui/glyph';
import { browserUiClasses } from '@tmt/browser-ui/static';
import type { ShellAnswer } from '@tmt/browser-ui/shell';
import { THEMES, setStoredTheme, storedTheme, type ThemeChoice } from '@tmt/browser-ui/theme';
import type { RemoteShell } from './remote-shell.js';
import {
  settingsSource,
  unavailableSettings,
  type SettingsSource,
  type TmtSettings,
} from './settings-source.js';

export const SECTIONS = [
  { id: 'general', label: 'General' },
  { id: 'identities', label: 'Identities' },
  { id: 'modules', label: 'Modules' },
  { id: 'drivers', label: 'Drivers & hooks' },
] as const;
export type Section = (typeof SECTIONS)[number]['id'];

const THEME_LABELS: Record<ThemeChoice, string> = {
  system: 'System',
  light: 'Light',
  dark: 'Dark',
};

/** A module's own settings page, from the composed shell's description of it. */
export interface ModuleLink {
  label: string;
  href?: string;
}

/** Each described module's rail label and first settings page, by extension name. */
export function moduleLinks(answer: ShellAnswer | undefined): Map<string, ModuleLink> {
  const links = new Map<string, ModuleLink>();
  for (const module of answer?.modules ?? [])
    links.set(module.extension, { label: module.rail.label, href: module.settings[0]?.path });
  return links;
}

/** The theme choice: one tab per theme; picking one stores it for this browser and applies it. */
function appearanceCard(signal: AbortSignal): HTMLElement {
  const appearance = settingsCard('Appearance', 'tmt-settings-appearance-title');
  const help = element('p', 'tmt-settings-help');
  help.setAttribute('role', 'status');
  const group = document.createElement('div');
  group.className = 'tmt-settings-themes';
  group.setAttribute('role', 'tablist');
  group.setAttribute('aria-label', 'Theme');
  const active = (): ThemeChoice => {
    const theme = document.documentElement.getAttribute('data-theme');
    return theme === 'dark' || theme === 'light' ? theme : 'system';
  };
  const buttons = THEMES.map((theme) => {
    const button = document.createElement('button');
    button.type = 'button';
    button.className = 'tmt-settings-theme';
    button.setAttribute('role', 'tab');
    button.dataset.choice = theme;
    const label = element('span', 'tmt-settings-theme-label');
    const radio = element('span', 'tmt-settings-theme-radio');
    radio.setAttribute('aria-hidden', 'true');
    label.append(radio, element('span', undefined, THEME_LABELS[theme]));
    button.append(themePreview(theme), label);
    return button;
  });
  const show = () => {
    const theme = active();
    const message =
      storedTheme() === theme
        ? 'Saved in this browser only. System follows this device.'
        : 'Theme applied to this page. This browser could not save the choice.';
    if (message !== help.textContent) help.textContent = message;
    for (const button of buttons) {
      const selected = button.dataset.choice === theme;
      button.setAttribute('aria-selected', String(selected));
      button.tabIndex = selected ? 0 : -1;
    }
  };
  const choose = (theme: ThemeChoice) => {
    setStoredTheme(theme);
    show();
  };
  for (const button of buttons) {
    button.addEventListener('click', () => choose(button.dataset.choice as ThemeChoice));
    button.addEventListener('keydown', (event) => {
      if (event.isComposing || event.altKey || event.ctrlKey || event.metaKey || event.shiftKey)
        return;
      const step = event.key === 'ArrowRight' ? 1 : event.key === 'ArrowLeft' ? -1 : 0;
      if (!step && event.key !== 'Home' && event.key !== 'End') return;
      event.preventDefault();
      const index =
        event.key === 'Home'
          ? 0
          : event.key === 'End'
            ? THEMES.length - 1
            : (THEMES.indexOf(active()) + step + THEMES.length) % THEMES.length;
      choose(THEMES[index]!);
      buttons[index]!.focus();
    });
  }
  show();
  // The shell menu can change the same preference while General is open.
  const observer = new MutationObserver(show);
  observer.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] });
  signal.addEventListener('abort', () => observer.disconnect(), { once: true });
  group.append(...buttons);
  appearance.append(group, help);
  return appearance;
}

function themePreview(theme: ThemeChoice): HTMLElement {
  const preview = element('span', 'tmt-settings-theme-preview');
  preview.setAttribute('aria-hidden', 'true');
  for (const choice of theme === 'system' ? ['dark', 'light'] : [theme]) {
    const half = element('span', 'tmt-settings-theme-preview-half');
    half.setAttribute('data-theme', choice);
    const side = element('span', 'tmt-settings-theme-preview-side');
    const main = element('span', 'tmt-settings-theme-preview-main');
    for (let index = 0; index < 4; index += 1) {
      side.append(element('i'));
      main.append(element('i'));
    }
    half.append(side, main);
    preview.append(half);
  }
  return preview;
}

function generalView(appearance: HTMLElement, core: readonly HTMLElement[]): HTMLElement[] {
  const primary = element('div', 'tmt-settings-stack');
  primary.append(appearance, ...core);
  const modules = settingsCard('Module settings', 'tmt-settings-modules-title');
  const tile = element('span', browserUiClasses.glyphTile);
  tile.append(createIcon('box'));
  modules.prepend(tile);
  const link = element('a', 'tmt-settings-link', 'Browse modules →');
  link.href = `${location.pathname}#modules`;
  modules.append(
    element(
      'p',
      'tmt-settings-help',
      'Open module settings or find the terminal command to list installed modules.',
    ),
    link,
  );
  const grid = element('div', 'tmt-settings-grid');
  grid.append(primary, modules);
  return [grid];
}

/** The page in its route; everything it starts ends on the route's `shell.signal`. */
export function tmtSettingsPage(
  shell: RemoteShell,
  source: SettingsSource = settingsSource,
  remote: CoreSettings | undefined = shell.session &&
    coreSettings(shell.session, shell.forgetSession),
): void {
  const main = document.getElementById('tmt-settings-section');
  const note = document.getElementById('tmt-settings-note');
  if (!main || !note || shell.signal.aborted) return;
  const href = (id: Section) => `${location.pathname}#${id}`;
  const current = (): Section =>
    SECTIONS.find((section) => `#${section.id}` === location.hash)?.id ?? 'general';
  let settings: TmtSettings | undefined;
  let links: Map<string, ModuleLink> = new Map();
  const live = () => !shell.signal.aborted;
  // Keep the section strip in the shell's pill row (#7305). Replacing a focused link on a
  // hash change or a late read would drop focus and reset a narrow strip's scroll position.
  const sections = element('nav', 'tmt-ui-tab-list tmt-settings-sections');
  sections.setAttribute('aria-label', 'TMT settings');
  const tabs = SECTIONS.map(({ id, label }) => {
    const link = element('a', 'tmt-ui-tab', label);
    link.href = href(id);
    sections.append(link);
    return { id, link };
  });
  const head = element('div', 'tmt-settings-head');
  head.setAttribute('data-shell-head-row', '');
  head.append(sections);
  main.replaceChildren(head);
  let appearance: HTMLElement | undefined;
  // Kept while the page is open, so a section change keeps the search and the open rows.
  let core: HTMLElement[] | undefined;
  let modules: ReturnType<typeof modulesView> | undefined;
  function sectionContent(section: Section): HTMLElement[] {
    if (!settings) return [pageLoading()];
    if (section === 'general') {
      appearance ??= appearanceCard(shell.signal);
      core ??= coreSettingsView(settings.general, remote, shell.signal);
      return generalView(appearance, core);
    }
    if (section === 'identities') return identitiesView(settings);
    if (section === 'modules') {
      modules = modulesView(settings);
      modules.update(links);
      return modules.nodes;
    }
    return driversView(settings);
  }
  let content: HTMLElement[] = [];
  const paint = () => {
    if (!live()) return;
    const section = current();
    const heading = SECTIONS.find((item) => item.id === section)!.label;
    shell.setTitle('', [], 'TMT settings', [], heading);
    if (settings) {
      note.replaceChildren();
      // Only General keeps the page-level sample note; the other sections label their own records.
      note.hidden = !settings.sample || section !== 'general';
      if (!note.hidden)
        notAvailable(
          note,
          'Sample data: `tmt config ls`, `tmt ls`, `tmt extension ls` and `tmt driver ls` show the real values.',
        );
    }
    const page = document.getElementById('tmt-settings-page');
    if (page) {
      page.dataset.section = section;
      page.className = 'tmt-page tmt-settings tmt-ui-page';
    }
    shell.setMenu({
      title: 'TMT settings',
      groups: [
        {
          items: SECTIONS.map((item) => ({
            id: item.id,
            label: item.label,
            href: href(item.id),
            current: item.id === section,
          })),
        },
      ],
    });
    for (const { id, link } of tabs) {
      if (id === section) link.setAttribute('aria-current', 'page');
      else link.removeAttribute('aria-current');
    }
    modules = undefined;
    for (const node of content) main.removeChild(node);
    content = sectionContent(section);
    main.append(...content);
    // Reveal the active link in the strip without scrolling the page or moving focus.
    if (sections.scrollWidth > sections.clientWidth) {
      const active = tabs.find(({ id }) => id === section)!.link;
      // The border clips the first pixel on reverse navigation. Measure the
      // scrollport inside it and round fractional movement toward the hidden edge.
      const left = sections.getBoundingClientRect().left + sections.clientLeft;
      const right = left + sections.clientWidth;
      const box = active.getBoundingClientRect();
      if (box.left < left) sections.scrollLeft -= Math.ceil(left - box.left);
      else if (box.right > right) sections.scrollLeft += Math.ceil(box.right - right);
    }
  };
  window.addEventListener('hashchange', paint, { signal: shell.signal });
  shell.described((answer) => {
    if (!live()) return;
    links = moduleLinks(answer);
    if (!settings || current() !== 'modules') return;
    if (modules) modules.update(links);
    else paint();
  });
  paint();
  void source
    .read(shell.signal)
    .catch(() => unavailableSettings('Settings could not be read.'))
    .then((next) => {
      if (!live()) return;
      settings = next;
      paint();
    });
}
