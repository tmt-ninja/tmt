/**
 * The control that fits one of Core's settings: a switch, or a list of Core's offered values, with a
 * field for any other number. Limits, labels and units are all the catalog's.
 */
import { browserUiClasses } from '@tmt/browser-ui/static';
import { element } from './tmt-settings-parts.js';
import type { CoreSetting, CoreValue } from './settings-source.js';

export interface SettingControl {
  node: HTMLElement;
  /** Belongs to the opened detail: the field for a value that is not in the list. */
  extra?: HTMLElement;
  update(setting: CoreSetting): void;
  /** The change was saved: a field that was open for it closes. */
  settle(): void;
  focus(): void;
}
interface Host {
  labelledBy: string;
  save(value: CoreValue): void;
  reveal(): void;
}

function switchControl(first: CoreSetting, host: Host): SettingControl {
  const node = element('button', 'tmt-settings-switch');
  node.type = 'button';
  node.setAttribute('role', 'switch');
  node.setAttribute('aria-labelledby', host.labelledBy);
  const word = element('span', 'tmt-settings-switch-word');
  const track = element('span', 'tmt-settings-switch-track');
  track.setAttribute('aria-hidden', 'true');
  node.append(word, track);
  let setting = first;
  const isOn = () => setting.value === setting.choices?.[0]?.value;
  const draw = (on: boolean) => {
    node.setAttribute('aria-checked', String(on));
    word.textContent = setting.choices?.[on ? 0 : 1]?.label ?? (on ? 'On' : 'Off');
  };
  node.addEventListener('click', () => {
    const next = setting.choices?.[node.getAttribute('aria-checked') === 'true' ? 1 : 0];
    if (!next || node.closest('[aria-busy="true"]')) return;
    // The switch turns at once; the row says when it is saved, and turns it back if it is not.
    draw(next.value === setting.choices?.[0]?.value);
    host.save(next.value);
  });
  return {
    node,
    update(next) {
      setting = next;
      draw(isOn());
    },
    settle() {},
    focus: () => node.focus(),
  };
}

const OTHER = 'other';
const amount = (value: number) => String(Number(value.toFixed(3)));

function limits({ unit, minimum, maximum }: CoreSetting): string {
  const per = unit?.per ?? 1;
  const name = unit ? ` ${unit.plural}` : '';
  if (minimum !== undefined && maximum !== undefined)
    return `From ${amount(minimum / per)} to ${amount(maximum / per)}${name}`;
  return minimum === undefined ? `A number${name}` : `${amount(minimum / per)} or more${name}`;
}

/** What a person typed as the stored number, or why it is not one. */
export function typedNumber(text: string, setting: CoreSetting): number | string {
  const typed = text.trim().replace(',', '.');
  if (!/^\d+(\.\d+)?$/.test(typed)) return `Type a number. ${limits(setting)}.`;
  const value = Math.round(Number(typed) * (setting.unit?.per ?? 1));
  const { minimum = 0, maximum = Number.MAX_SAFE_INTEGER } = setting;
  const exact = Math.abs(value - Number(typed) * (setting.unit?.per ?? 1)) < 1e-6;
  if (!exact) return `Type a whole number. ${limits(setting)}.`;
  return value < minimum || value > maximum
    ? `This is outside the limits. ${limits(setting)}.`
    : value;
}

function listControl(first: CoreSetting, host: Host): SettingControl {
  let setting = first;
  let values: CoreValue[] = [];
  const node = element('select', `${browserUiClasses.fieldControl} tmt-settings-select`);
  node.setAttribute('aria-labelledby', host.labelledBy);
  const present = () => {
    node.value = setting.invalid ? '' : String(values.indexOf(setting.value));
  };

  const field = element('form', `${browserUiClasses.field} tmt-settings-other`);
  field.hidden = true;
  const label = element('label', browserUiClasses.fieldLabel, 'Other value');
  const input = element('input', browserUiClasses.fieldControl);
  input.type = 'text';
  input.inputMode = 'decimal';
  input.autocomplete = 'off';
  input.id = `${host.labelledBy}-other`;
  label.htmlFor = input.id;
  const line = element('div', 'tmt-settings-other-line');
  const unit = element('span', 'tmt-settings-help');
  const save = element('button', browserUiClasses.action, 'Save');
  save.type = 'submit';
  save.dataset.variant = 'primary';
  const cancel = element('button', browserUiClasses.action, 'Cancel');
  cancel.type = 'button';
  line.append(input, unit, save, cancel);
  const hint = element('p', browserUiClasses.fieldDescription);
  hint.id = `${input.id}-hint`;
  input.setAttribute('aria-describedby', hint.id);
  field.append(label, line, hint);
  const say = (text: string, wrong = false) => {
    hint.className = wrong ? browserUiClasses.fieldError : browserUiClasses.fieldDescription;
    hint.textContent = text;
    if (wrong) input.setAttribute('aria-invalid', 'true');
    else input.removeAttribute('aria-invalid');
  };
  const close = () => {
    field.hidden = true;
    present();
  };
  cancel.addEventListener('click', () => {
    close();
    node.focus();
  });
  field.addEventListener('keydown', (event) => {
    if (event.key !== 'Escape') return;
    event.preventDefault();
    close();
    node.focus();
  });
  input.addEventListener('input', () => say(`${limits(setting)}.`));
  field.addEventListener('submit', (event) => {
    event.preventDefault();
    const value = typedNumber(input.value, setting);
    if (typeof value === 'string') {
      say(value, true);
      input.focus();
    } else host.save(value);
  });

  node.addEventListener('change', () => {
    if (node.value !== OTHER) {
      const value = values[Number(node.value)];
      field.hidden = true;
      if (value !== undefined) host.save(value);
      return;
    }
    present();
    field.hidden = false;
    input.value = setting.invalid ? '' : amount(Number(setting.value) / (setting.unit?.per ?? 1));
    say(`${limits(setting)}.`);
    host.reveal();
    input.focus();
    input.select();
  });

  return {
    node,
    extra: field,
    update(next) {
      setting = next;
      const offers = [...(setting.choices ?? [])];
      if (!setting.invalid && !offers.some(({ value }) => value === setting.value)) {
        offers.push({ value: setting.value, label: setting.valueLabel });
        if (setting.kind === 'number') offers.sort((a, b) => Number(a.value) - Number(b.value));
      }
      values = offers.map(({ value }) => value);
      const options = offers.map(({ label: text }, index) => {
        const option = element('option', undefined, text);
        option.value = String(index);
        return option;
      });
      if (setting.invalid) {
        const option = element('option', undefined, 'Invalid value');
        option.value = '';
        option.disabled = true;
        options.unshift(option);
      }
      if (setting.kind === 'number') {
        const option = element('option', undefined, 'Other…');
        option.value = OTHER;
        options.push(option);
      }
      node.replaceChildren(...options);
      node.dataset.state = setting.invalid ? 'invalid' : '';
      unit.textContent = setting.unit?.plural ?? '';
      present();
    },
    settle() {
      if (field.hidden) return;
      const inside = field.contains(document.activeElement);
      field.hidden = true;
      if (inside) node.focus();
    },
    focus: () => node.focus(),
  };
}

export function settingControl(setting: CoreSetting, host: Host): SettingControl {
  return setting.kind === 'switch' ? switchControl(setting, host) : listControl(setting, host);
}
