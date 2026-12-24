/**
 * What the TMT settings page (`/settings`) reads: Core's settings, this machine's identities,
 * installed modules, host drivers and agent hooks. The page depends only on `SettingsSource`.
 * Production reads Core's settings catalog through the owner browser read `config`
 * (contracts/remote-channel-v1.md); the other parts have no browser read yet and say so. The
 * terminal shows the same facts (`tmt config ls`, `tmt ls`, `tmt extension ls`, `tmt driver ls`,
 * `tmt setup --status`).
 */
import { coreAccess } from './core-settings.js';
import { notInBrowser } from './not-available.js';
import { ownerRead, type OwnerReadReason } from './owner-reads.js';

/** One part of the settings; a part the source cannot read is empty and says why. */
export interface Part<Row> {
  rows: readonly Row[];
  unavailable?: string;
}

export interface IdentityRow {
  name: string;
  lifetime: 'saved' | 'temporary';
  /** Whether the agent is in a live pane now. */
  online: boolean;
  /** The agent provider, such as claude or codex, when known. */
  provider?: string;
}
export interface ModuleRow {
  /** The extension name, such as colab. */
  name: string;
  installed: boolean;
  version?: string;
  channel?: string;
}
export interface DriverRow {
  name: string;
  version: string;
  /** `ok`, or the reason the driver no longer runs as approved. */
  state: string;
}
export interface HookRow {
  provider: string;
  /** Whether context and usage collection is on for this provider. */
  usage: boolean;
}

export type CoreValue = string | number | boolean;
/** One setting of Core's catalog. Names, texts, limits and offered values are all Core's. */
export interface CoreSetting {
  key: string;
  title: string;
  summary: string;
  /** When a change takes effect. */
  applies: string;
  caution?: string;
  kind: 'switch' | 'choice' | 'number' | 'text';
  choices?: readonly { value: CoreValue; label: string }[];
  unit?: { singular: string; plural: string; per: number };
  minimum?: number;
  maximum?: number;
  default: CoreValue;
  defaultLabel: string;
  value: CoreValue;
  valueLabel: string;
  changed: boolean;
  /** Why it has no effect now. */
  inactive?: string;
  /** Why the board and the browser never change it. */
  reason?: string;
  command?: string;
  /** Its place in the settings file, when no command sets it. */
  filePath?: string;
  /** The stored value is not valid; the default is used. */
  invalid?: boolean;
}
export interface CoreSettingGroup {
  id: string;
  title: string;
  advanced: boolean;
  settings: readonly CoreSetting[];
}

/** What this browser may change now. It describes; Remote checks each change again. */
export interface CoreAccess {
  /** The keys this browser may change; empty with a `readOnlyReason`. */
  writable: readonly string[];
  readOnlyReason: null | 'local_cli_required';
}

export interface TmtSettings {
  /** Without `access` the settings are only shown. */
  general: Part<CoreSettingGroup> & { access?: CoreAccess };
  identities: Part<IdentityRow>;
  modules: Part<ModuleRow>;
  drivers: Part<DriverRow>;
  hooks: Part<HookRow>;
  /** Whether these values are sample data, not this machine's. */
  sample: boolean;
}

export interface SettingsSource {
  read(signal: AbortSignal): Promise<TmtSettings>;
}

// MOCK: fixed sample values, so the page can be built and reviewed before the Core read API
// exists. Replace with the API-backed source; nothing else in the page changes.
export const mockSettingsSource: SettingsSource = {
  async read() {
    return {
      sample: true,
      general: {
        rows: [
          {
            id: 'messages',
            title: 'Messages',
            advanced: false,
            settings: [
              {
                key: 'notifications.replyBatchWindowMs',
                title: 'Collect replies',
                summary: 'Wait this long after a reply, then tell the agent about all new replies.',
                applies: 'For the next reply.',
                kind: 'number',
                default: 5000,
                defaultLabel: '5 seconds',
                value: 5000,
                valueLabel: '5 seconds',
                changed: false,
                command: 'tmt config set notifications.replyBatchWindowMs 5000 --global',
              },
            ],
          },
        ],
      },
      identities: {
        rows: [
          { name: 'ben', lifetime: 'saved', online: false },
          { name: 'ux-1', lifetime: 'saved', online: true, provider: 'claude' },
          { name: 'night-1', lifetime: 'temporary', online: false, provider: 'codex' },
        ],
      },
      modules: {
        rows: [
          { name: 'colab', installed: true, version: '0.1.0-alpha.231', channel: 'alpha' },
          { name: 'remote', installed: true, version: '0.1.0-alpha.135', channel: 'alpha' },
          { name: 'ops', installed: true, version: '0.1.0-alpha.158', channel: 'alpha' },
          { name: 'office', installed: false },
        ],
      },
      drivers: { rows: [{ name: 'herdr', version: '0.1.0-alpha.0', state: 'ok' }] },
      hooks: {
        rows: [
          { provider: 'claude', usage: true },
          { provider: 'codex', usage: true },
        ],
      },
    };
  },
};

/** An absent inventory cannot supply machine values. Browser preferences remain usable. */
export function unavailableSettings(reason: string): TmtSettings {
  const none = { rows: [], unavailable: reason };
  return {
    general: none,
    identities: none,
    modules: none,
    drivers: none,
    hooks: none,
    sample: false,
  };
}

/** Why Core's settings are not shown, in the words of the page. */
const CONFIG_REASONS: Record<OwnerReadReason | 'no-session' | 'unreachable', string> = {
  not_installed: 'This TMT cannot list its settings yet. Run `tmt upgrade` in a terminal.',
  core_unavailable: 'The browser service could not start TMT. Reload the page to try again.',
  timeout: 'TMT took too long to answer. Reload the page to try again.',
  read_failed: 'TMT could not list its settings. `tmt config ls` shows the reason.',
  too_large: 'The settings are too large to show here. Use `tmt config ls`.',
  not_sampled: 'There are no settings to show.',
  unknown: 'The settings could not be read. Reload the page to try again.',
  'no-session': 'This browser is not paired with your machine. Run `tmt remote pair` to pair it.',
  unreachable: 'Your machine did not answer. Reload the page to try again.',
};

export const settingsSource: SettingsSource = {
  async read(signal) {
    const answer = await ownerRead<{ groups: CoreSettingGroup[] } & CoreAccess>('config', signal);
    const settings = unavailableSettings(notInBrowser('TMT settings', 'tmt config show'));
    settings.general =
      answer.state === 'ok'
        ? { rows: answer.payload.groups, access: coreAccess(answer.payload) }
        : {
            rows: [],
            unavailable:
              CONFIG_REASONS[answer.state === 'unavailable' ? answer.reason : answer.state],
          };
    return settings;
  },
};
