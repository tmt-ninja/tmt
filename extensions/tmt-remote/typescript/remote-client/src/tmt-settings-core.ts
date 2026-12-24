/**
 * Core's settings in General: a search, then one card per group of Core's settings catalog, in the
 * catalog's order and words, as on the Ops board. Each setting is one row that opens on its detail.
 * Nothing here knows a setting by name.
 */
import { browserUiClasses } from '@tmt/browser-ui/static';
import { createIcon } from '@tmt/browser-ui/glyph';
import { commandCopy } from './command-copy.js';
import { notAvailable } from './not-available.js';
import { element, settingsCard, settingsNotice } from './tmt-settings-parts.js';
import type { CoreSetting, CoreSettingGroup, Part } from './settings-source.js';

const lowerFirst = (text: string) => text.charAt(0).toLowerCase() + text.slice(1);

/** The present value: a mark and a word for a switch, words for everything else. */
function valueText(setting: CoreSetting): HTMLElement {
  const value = element('span', 'tmt-settings-value-now');
  if (setting.invalid) {
    value.dataset.state = 'invalid';
    value.append(createIcon('triangle-alert'), element('span', undefined, 'Invalid value'));
    return value;
  }
  if (setting.kind === 'switch') {
    const on = setting.value === setting.choices?.[0]?.value;
    value.dataset.state = on ? 'on' : 'off';
    const mark = element('span', browserUiClasses.stateMark);
    mark.dataset.shape = on ? 'dot' : 'ring';
    mark.setAttribute('aria-hidden', 'true');
    value.append(mark);
  }
  value.append(element('span', undefined, setting.valueLabel));
  return value;
}

function chevron(): HTMLElement {
  const mark = element('span', 'tmt-settings-value-chevron');
  mark.setAttribute('aria-hidden', 'true');
  mark.append(createIcon('chevron-down'));
  return mark;
}

function settingRow(setting: CoreSetting): HTMLElement {
  const row = element('details', 'tmt-settings-value');
  row.dataset.key = setting.key;
  const head = element('summary', 'tmt-settings-value-head');
  const name = element('span', 'tmt-settings-value-name');
  name.append(
    element('strong', undefined, setting.title),
    element('span', 'tmt-settings-help', setting.summary),
  );
  const now = element('span', 'tmt-settings-value-side');
  now.append(valueText(setting));
  if (setting.changed && !setting.invalid)
    now.append(element('span', 'tmt-settings-fact', `Default: ${setting.defaultLabel}`));
  head.append(name, now, chevron());

  const body = element('div', 'tmt-settings-value-body');
  const line = (text: string, tone?: 'waiting' | 'blocked') => {
    const node = element('p', 'tmt-settings-help', text);
    if (tone) node.dataset.tone = tone;
    body.append(node);
  };
  if (setting.invalid)
    line(
      'The settings file holds a value that TMT does not accept, so the default is used.',
      'blocked',
    );
  if (setting.inactive) line(setting.inactive, 'waiting');
  line(`Default: ${setting.defaultLabel} · Takes effect: ${lowerFirst(setting.applies)}`);
  if (setting.caution) line(setting.caution);
  if (setting.reason) line(setting.reason);
  if (setting.command) body.append(commandCopy(setting.command));
  else if (setting.filePath) {
    const place = element('p', 'tmt-settings-help');
    notAvailable(
      place,
      `Change \`${setting.filePath}\` in the file that \`tmt config show\` names.`,
    );
    body.append(place);
  }
  row.append(head, body);
  return row;
}

const words = (group: CoreSettingGroup, setting: CoreSetting) =>
  [group.title, setting.title, setting.summary, setting.key, setting.valueLabel]
    .join(' ')
    .toLowerCase();

function unavailableCard(reason: string): HTMLElement {
  const card = settingsCard('TMT settings', 'tmt-settings-core-title');
  const warning = settingsNotice('The settings of this machine are not shown.', reason);
  // The box holds the command that the sentence names; "reload the page" has none.
  const command = reason.split('`')[1];
  if (command) warning.append(commandCopy(command));
  card.append(warning);
  return card;
}

export function coreSettingsView(part: Part<CoreSettingGroup>): HTMLElement[] {
  if (part.unavailable || !part.rows.length)
    return [unavailableCard(part.unavailable ?? 'There are no settings to show.')];

  const search = element('div', `${browserUiClasses.searchField} tmt-settings-search`);
  const input = element('input', browserUiClasses.fieldControl);
  input.type = 'search';
  input.placeholder = 'Find a setting';
  input.setAttribute('aria-label', 'Find a setting');
  search.append(createIcon('search'), input);
  const none = element('p', 'tmt-settings-help tmt-settings-none', 'No setting matches.');
  none.setAttribute('role', 'status');
  none.hidden = true;

  const groups = part.rows.map((group) => {
    const id = `tmt-settings-group-${group.id}`;
    const rows = group.settings.map((setting) => ({
      node: settingRow(setting),
      text: words(group, setting),
    }));
    if (!group.advanced) {
      const card = settingsCard(group.title, id);
      card.append(...rows.map(({ node }) => node));
      return { card, rows, fold: undefined };
    }
    const fold = element(
      'details',
      `${browserUiClasses.card} tmt-settings-card tmt-settings-advanced`,
    );
    const title = element('summary', browserUiClasses.cardTitle);
    title.append(
      element('span', undefined, group.title),
      element('span', 'tmt-settings-fact', `${rows.length} settings that few people change`),
      chevron(),
    );
    fold.append(title, ...rows.map(({ node }) => node));
    return { card: fold as HTMLElement, rows, fold };
  });

  let unfolded = false;
  let searching = false;
  input.addEventListener('input', () => {
    const query = input.value.trim().toLowerCase().split(/\s+/).filter(Boolean);
    let found = 0;
    for (const { card, rows, fold } of groups) {
      let shown = 0;
      for (const { node, text } of rows) {
        node.hidden = !query.every((word) => text.includes(word));
        if (!node.hidden) shown += 1;
      }
      card.hidden = shown === 0;
      found += shown;
      if (fold && query.length > 0 !== searching) {
        // A search looks into the folded group and leaves it as it was.
        if (searching) fold.open = unfolded;
        else {
          unfolded = fold.open;
          fold.open = true;
        }
      }
    }
    searching = query.length > 0;
    none.hidden = found > 0;
  });
  return [search, none, ...groups.map(({ card }) => card)];
}
