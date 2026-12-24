/**
 * Core's settings in General: a search, then one card per group of Core's settings catalog, in the
 * catalog's order and words, as on the Ops board. Each setting is one row: its control or its value
 * at the end, its detail below. Nothing here knows a setting by name, and which ones this browser may
 * change is Remote's answer (`core-settings.ts`).
 */
import { browserUiClasses } from '@tmt/browser-ui/static';
import { createIcon } from '@tmt/browser-ui/glyph';
import { commandCopy } from './command-copy.js';
import type { CoreSettingOutcome, CoreSettings } from './core-settings.js';
import { notAvailable } from './not-available.js';
import { settingControl, type SettingControl } from './tmt-settings-control.js';
import { element, settingsCard, settingsNotice } from './tmt-settings-parts.js';
import type { CoreSetting, CoreSettingGroup, CoreValue, Part } from './settings-source.js';

const SAVED_MS = 4000;
const lowerFirst = (text: string) => text.charAt(0).toLowerCase() + text.slice(1);

const REFUSED: Record<(CoreSettingOutcome & { state: 'refused' })['reason'], string> = {
  invalid_value: 'TMT does not accept this value.',
  core_refused: 'TMT did not change it. Try the command in a terminal to see the reason.',
  core_unavailable: 'TMT did not answer on your machine. Try again.',
  not_chosen: 'This browser is no longer the one that you chose as owner browser.',
  not_sent: 'Your machine did not answer, so nothing was sent. Try again.',
};
const STALE = 'It was changed somewhere else. This is the value now.';
const UNKNOWN = 'No answer arrived. Reload the page to see the value that holds now.';

/** The present value of a setting that is only shown: a mark and a word for a switch. */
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

/** What a row needs from the page to change its setting. */
interface Editor {
  save(setting: CoreSetting, value: CoreValue | null): Promise<string | undefined>;
  announce(text: string): void;
}

/**
 * One setting: its name opens the detail, its control or its value is at the end, and its detail takes
 * the whole width below. They are siblings, so a narrow row can place each where it has room.
 */
class SettingRow {
  readonly node = element('div', 'tmt-settings-value');
  private readonly head = element('button', 'tmt-settings-value-head');
  private readonly summary = element('p', 'tmt-settings-help tmt-settings-value-summary');
  private readonly body = element('div', 'tmt-settings-value-body');
  // The field for another value stays in place between them, so a repaint never takes its focus.
  private readonly facts = element('div', 'tmt-settings-value-facts');
  private readonly back = element('div', 'tmt-settings-value-facts');
  private readonly side = element('div', 'tmt-settings-value-side');
  private readonly status = element('span', 'tmt-settings-value-status');
  private readonly problem = element('p', 'tmt-settings-value-problem');
  private readonly title: HTMLElement;
  private control: SettingControl | undefined;
  private editor: Editor | undefined;
  private saving = false;
  private timer: ReturnType<typeof setTimeout> | undefined;

  constructor(
    private group: CoreSettingGroup,
    private setting: CoreSetting,
  ) {
    this.node.dataset.key = setting.key;
    this.node.dataset.kind = setting.kind;
    const id = `tmt-setting-${setting.key.replaceAll('.', '-')}`;
    this.title = element('strong', undefined, setting.title);
    this.title.id = id;
    this.summary.id = `${id}-summary`;
    this.summary.textContent = setting.summary;
    this.body.id = `${id}-detail`;
    this.head.type = 'button';
    this.head.setAttribute('aria-describedby', this.summary.id);
    this.head.setAttribute('aria-controls', this.body.id);
    this.head.append(chevron(), this.title);
    this.body.append(this.facts, this.back);
    this.problem.setAttribute('role', 'alert');
    this.problem.hidden = true;
    this.node.append(this.head, this.summary, this.side, this.problem, this.body);
    const turn = () => this.open(this.body.hidden);
    this.head.addEventListener('click', turn);
    this.summary.addEventListener('click', turn);
    // The value of a row that is only shown opens it too, as the row's text does.
    this.side.addEventListener('click', () => {
      if (!this.control) turn();
    });
    this.open(false);
    this.paint();
  }

  matches(words: readonly string[]): boolean {
    const { title, summary, key, valueLabel } = this.setting;
    const text = [this.group.title, title, summary, key, valueLabel].join(' ').toLowerCase();
    return words.every((word) => text.includes(word));
  }

  get key(): string {
    return this.setting.key;
  }

  private open(open: boolean): void {
    this.body.hidden = !open;
    this.head.setAttribute('aria-expanded', String(open));
  }

  /** The setting as it is now, and who changes it here. Controls stay, so focus does too. */
  update(setting: CoreSetting, editor: Editor | undefined): void {
    this.setting = setting;
    this.editor = editor;
    if (!this.saving) this.paint();
  }

  private paint(): void {
    const { setting } = this;
    this.node.dataset.editable = String(Boolean(this.editor));
    if (this.editor) {
      if (!this.control) {
        this.control = settingControl(setting, {
          labelledBy: this.title.id,
          save: (value) => void this.save(value),
          reveal: () => this.open(true),
        });
        this.side.replaceChildren(this.control.node, this.status);
        if (this.control.extra) this.facts.after(this.control.extra);
      }
      this.control.update(setting);
    } else {
      this.control?.extra?.remove();
      this.control = undefined;
      this.side.replaceChildren(valueText(setting), this.status);
    }
    if (!this.timer) this.rest();
    this.describe();
  }

  /** The quiet state of the line under the control. It is always there, so no row moves. */
  private rest(): void {
    this.timer = undefined;
    delete this.status.dataset.state;
    const { changed, invalid, defaultLabel } = this.setting;
    if (invalid) this.status.textContent = `Default used: ${defaultLabel}`;
    else this.status.textContent = changed ? `Default: ${defaultLabel}` : '';
  }

  private describe(): void {
    const { setting } = this;
    this.back.replaceChildren();
    const lines: HTMLElement[] = [];
    const line = (text: string, tone?: 'waiting' | 'blocked') => {
      const node = element('p', 'tmt-settings-help', text);
      if (tone) node.dataset.tone = tone;
      lines.push(node);
    };
    if (setting.invalid)
      line(
        'The settings file holds a value that TMT does not accept, so the default is used.',
        'blocked',
      );
    if (setting.inactive) line(setting.inactive, 'waiting');
    line(`Default: ${setting.defaultLabel} · Takes effect: ${lowerFirst(setting.applies)}`);
    if (setting.caution) line(setting.caution);
    if (this.control) {
      if (setting.changed || setting.invalid) {
        const back = element(
          'button',
          `${browserUiClasses.action} tmt-settings-default`,
          `Back to default (${setting.defaultLabel})`,
        );
        back.type = 'button';
        back.addEventListener('click', () => {
          // The button goes away with the change it makes.
          this.control?.focus();
          void this.save(null);
        });
        this.back.append(back);
      }
      this.facts.replaceChildren(...lines);
      return;
    }
    if (setting.reason) line(setting.reason);
    else if (this.node.dataset.elsewhere === 'true')
      line('Change it on the Ops board or in a terminal.');
    if (setting.command) lines.push(commandCopy(setting.command));
    else if (setting.filePath) {
      const place = element('p', 'tmt-settings-help');
      notAvailable(
        place,
        `Change \`${setting.filePath}\` in the file that \`tmt config show\` names.`,
      );
      lines.push(place);
    }
    this.facts.replaceChildren(...lines);
  }

  private async save(value: CoreValue | null): Promise<void> {
    if (!this.editor || this.saving) return;
    this.saving = true;
    clearTimeout(this.timer);
    this.problem.hidden = true;
    this.node.setAttribute('aria-busy', 'true');
    this.status.dataset.state = 'saving';
    this.status.textContent = 'Saving…';
    const { editor, setting } = this;
    const problem = await editor.save(setting, value);
    this.saving = false;
    this.node.removeAttribute('aria-busy');
    if (problem) {
      this.timer = undefined;
      this.status.dataset.state = 'failed';
      this.status.textContent = 'Not saved';
      this.problem.textContent = problem;
      this.problem.hidden = false;
      this.control?.update(this.setting);
      this.describe();
      return;
    }
    this.status.dataset.state = 'saved';
    this.status.textContent = 'Saved';
    this.timer = setTimeout(() => this.rest(), SAVED_MS);
    this.control?.settle();
    this.paint();
    editor.announce(`${this.setting.title}: ${this.setting.valueLabel}. Saved.`);
  }
}

function unavailableCard(reason: string): HTMLElement {
  const card = settingsCard('TMT settings', 'tmt-settings-core-title');
  const warning = settingsNotice('The settings of this machine are not shown.', reason);
  // The box holds the command that the sentence names; "reload the page" has none.
  const command = reason.split('`')[1];
  if (command) warning.append(commandCopy(command));
  card.append(warning);
  return card;
}

/** `remote` asks Remote what this browser may change; without it the settings are only shown. */
export function coreSettingsView(
  part: Part<CoreSettingGroup>,
  remote?: CoreSettings,
  signal?: AbortSignal,
): HTMLElement[] {
  if (part.unavailable || !part.rows.length)
    return [unavailableCard(part.unavailable ?? 'There are no settings to show.')];

  const top = element('div', 'tmt-settings-find');
  const search = element('div', `${browserUiClasses.searchField} tmt-settings-search`);
  const input = element('input', browserUiClasses.fieldControl);
  input.type = 'search';
  input.placeholder = 'Find a setting';
  input.setAttribute('aria-label', 'Find a setting');
  search.append(createIcon('search'), input);
  const access = element('p', 'tmt-settings-help tmt-settings-access');
  top.append(search, access);
  const none = element('p', 'tmt-settings-help tmt-settings-none', 'No setting matches.');
  none.setAttribute('role', 'status');
  none.hidden = true;
  const live = element('span', browserUiClasses.visuallyHidden);
  live.setAttribute('role', 'status');

  const groups = part.rows.map((group) => {
    const id = `tmt-settings-group-${group.id}`;
    const rows = group.settings.map((setting) => new SettingRow(group, setting));
    if (rows[0]) rows[0].node.dataset.first = 'true';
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
      chevron(),
      element('span', undefined, group.title),
      element('span', 'tmt-settings-fact', `${rows.length} settings that few people change`),
    );
    fold.append(title, ...rows.map(({ node }) => node));
    return { card: fold as HTMLElement, rows, fold };
  });

  let writable: readonly string[] = [];
  const show = (rows: readonly CoreSettingGroup[]) => {
    const now = new Map(rows.flatMap(({ settings }) => settings).map((each) => [each.key, each]));
    for (const row of groups.flatMap(({ rows }) => rows)) {
      const setting = now.get(row.key);
      if (!setting) continue;
      row.node.dataset.elsewhere = String(writable.length > 0);
      row.update(setting, writable.includes(row.key) ? editor : undefined);
    }
  };
  const editor: Editor = {
    announce: (text) => {
      live.textContent = text;
    },
    async save(setting, value) {
      const result = await remote!.set({ key: setting.key, seen: setting.value, value });
      if (signal?.aborted) return undefined;
      if (result.state === 'saved') return void show(result.groups);
      if (result.state === 'stale') {
        show(result.groups);
        return STALE;
      }
      if (result.state === 'refused') return REFUSED[result.reason];
      // The change may have happened. Read what holds; never send it again.
      try {
        const view = await remote!.show();
        ({ writable } = view);
        show(view.groups);
        const held = view.groups
          .flatMap(({ settings }) => settings)
          .find(({ key }) => key === setting.key);
        const wanted = value ?? setting.default;
        return held?.value === wanted ? undefined : 'No answer arrived. This is the value now.';
      } catch {
        return UNKNOWN;
      }
    },
  };
  void remote
    ?.show()
    .then((view) => {
      if (signal?.aborted) return;
      ({ writable } = view);
      show(view.groups);
      if (view.readOnlyReason === null) {
        access.textContent = 'A change is saved at once.';
        return;
      }
      const how = element('a', 'tmt-settings-link', 'Choose this browser');
      how.href = '/remote/settings';
      access.replaceChildren(
        'Only the browser that you chose as owner browser can change these. ',
        how,
      );
    })
    .catch(() => {
      if (!signal?.aborted)
        access.textContent = 'These are only shown: this browser could not ask to change them.';
    });

  let unfolded = false;
  let searching = false;
  input.addEventListener('input', () => {
    const query = input.value.trim().toLowerCase().split(/\s+/).filter(Boolean);
    let found = 0;
    for (const { card, rows, fold } of groups) {
      let shown = 0;
      for (const row of rows) {
        row.node.hidden = !row.matches(query);
        row.node.dataset.first = String(!row.node.hidden && shown === 0);
        if (!row.node.hidden) shown += 1;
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
  return [top, none, ...groups.map(({ card }) => card), live];
}
