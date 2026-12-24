/** Core's settings catalog as the owner read `config` serves it, with a made-up name. */
import type { CoreSettings } from '../src/core-settings.js';
import type { CoreAccess, CoreSettingGroup, CoreValue } from '../src/settings-source.js';

export const catalogGroups: readonly CoreSettingGroup[] = [
  {
    id: 'names',
    title: 'Names and colors',
    advanced: false,
    settings: [
      {
        key: 'user.name',
        title: 'Your name',
        summary: 'Agents see your messages under this name.',
        applies: 'From your next message.',
        caution: 'A new name starts a new identity. Your old one keeps its history.',
        kind: 'text',
        default: 'ann',
        defaultLabel: 'ann',
        value: 'ann',
        valueLabel: 'ann',
        changed: false,
        command: 'tmt config set user.name ann --global',
      },
      {
        key: 'ui.paneBadge',
        title: 'Agent names on panes',
        summary: "Show each agent's name and state on its pane border.",
        applies: 'On each pane when its agent next starts, ends or reports.',
        kind: 'switch',
        choices: [
          {
            value: 'on',
            label: 'On',
          },
          {
            value: 'off',
            label: 'Off',
          },
        ],
        default: 'on',
        defaultLabel: 'On',
        value: 'on',
        valueLabel: 'On',
        changed: false,
        command: 'tmt config set ui.paneBadge on --global',
      },
      {
        key: 'theme.base',
        title: 'Command colors',
        summary: 'Colors of tmt commands in the terminal, and of a board without its own theme.',
        applies: 'From the next command.',
        kind: 'choice',
        choices: [
          {
            value: 'terminal',
            label: "Your terminal's colors",
          },
          {
            value: 'tmt',
            label: 'TMT dark',
          },
          {
            value: 'tmt-light',
            label: 'TMT light',
          },
          {
            value: 'mono',
            label: 'No colors',
          },
        ],
        default: 'terminal',
        defaultLabel: "Your terminal's colors",
        value: 'terminal',
        valueLabel: "Your terminal's colors",
        changed: false,
        command: 'tmt config set theme.base terminal --global',
      },
    ],
  },
  {
    id: 'messages',
    title: 'Messages',
    advanced: false,
    settings: [
      {
        key: 'notifications.replyBatchWindowMs',
        title: 'Collect replies',
        summary: 'Wait this long after a reply, then tell the agent about all new replies at once.',
        applies: 'For the next reply.',
        kind: 'number',
        choices: [
          {
            value: 0,
            label: 'Off',
          },
          {
            value: 2000,
            label: '2 seconds',
          },
          {
            value: 5000,
            label: '5 seconds',
          },
          {
            value: 10000,
            label: '10 seconds',
          },
          {
            value: 30000,
            label: '30 seconds',
          },
          {
            value: 60000,
            label: '1 minute',
          },
        ],
        unit: {
          singular: 'second',
          plural: 'seconds',
          per: 1000,
        },
        minimum: 0,
        maximum: 60000,
        default: 5000,
        defaultLabel: '5 seconds',
        value: 5000,
        valueLabel: '5 seconds',
        changed: false,
        command: 'tmt config set notifications.replyBatchWindowMs 5000 --global',
      },
      {
        key: 'notifications.typingQuietMs',
        title: 'Wait while you type',
        summary: 'Type nothing into a pane until your own typing there has paused for this long.',
        applies: 'For the next message.',
        kind: 'number',
        choices: [
          {
            value: 0,
            label: 'Off',
          },
          {
            value: 1000,
            label: '1 second',
          },
          {
            value: 2000,
            label: '2 seconds',
          },
          {
            value: 5000,
            label: '5 seconds',
          },
          {
            value: 10000,
            label: '10 seconds',
          },
        ],
        unit: {
          singular: 'second',
          plural: 'seconds',
          per: 1000,
        },
        minimum: 0,
        maximum: 30000,
        default: 2000,
        defaultLabel: '2 seconds',
        value: 2000,
        valueLabel: '2 seconds',
        changed: false,
        command: 'tmt config set notifications.typingQuietMs 2000 --global',
      },
      {
        key: 'exchange.retentionDays',
        title: 'Keep messages',
        summary: 'How long you can read a message and its reply.',
        applies: 'For new messages. Stored messages keep their date.',
        kind: 'number',
        choices: [
          {
            value: 7,
            label: '7 days',
          },
          {
            value: 30,
            label: '30 days',
          },
          {
            value: 90,
            label: '90 days',
          },
          {
            value: 180,
            label: '180 days',
          },
          {
            value: 365,
            label: '1 year',
          },
        ],
        unit: {
          singular: 'day',
          plural: 'days',
          per: 1,
        },
        minimum: 1,
        maximum: 3650,
        default: 90,
        defaultLabel: '90 days',
        value: 30,
        valueLabel: '30 days',
        changed: true,
        command: 'tmt config set exchange.retentionDays 30 --global',
      },
    ],
  },
  {
    id: 'agents',
    title: 'Agents',
    advanced: false,
    settings: [
      {
        key: 'preambleMode',
        title: 'Send agent instructions',
        summary:
          'Put the instructions you saved for an agent (its preamble) in front of messages to it.',
        applies: 'From the next message.',
        kind: 'switch',
        choices: [
          {
            value: 'always',
            label: 'On',
          },
          {
            value: 'disabled',
            label: 'Off',
          },
        ],
        default: 'always',
        defaultLabel: 'On',
        value: 'always',
        valueLabel: 'On',
        changed: false,
        command: 'tmt config set preambleMode always --global',
      },
      {
        key: 'preambleEvery',
        title: 'Repeat the instructions',
        summary: 'How often the same agent gets its instructions again.',
        applies: 'From the next message.',
        kind: 'number',
        choices: [
          {
            value: 1,
            label: 'With every message',
          },
          {
            value: 3,
            label: 'Every 3 messages',
          },
          {
            value: 5,
            label: 'Every 5 messages',
          },
          {
            value: 10,
            label: 'Every 10 messages',
          },
          {
            value: 0,
            label: 'Never',
          },
        ],
        unit: {
          singular: 'message',
          plural: 'messages',
          per: 1,
        },
        minimum: 0,
        maximum: 9007199254740991,
        default: 3,
        defaultLabel: 'Every 3 messages',
        value: 3,
        valueLabel: 'Every 3 messages',
        changed: false,
        command: 'tmt config set preambleEvery 3 --global',
      },
      {
        key: 'notes.compactionReminder',
        title: 'Remind agents of their notes',
        summary: "When an agent's context was compacted, tell it to read its notes again.",
        applies: 'From the next compaction.',
        kind: 'switch',
        choices: [
          {
            value: true,
            label: 'On',
          },
          {
            value: false,
            label: 'Off',
          },
        ],
        default: true,
        defaultLabel: 'On',
        value: true,
        valueLabel: 'On',
        changed: false,
        command: 'tmt config set notes.compactionReminder true --global',
      },
    ],
  },
  {
    id: 'workspace',
    title: 'Workspace and background',
    advanced: false,
    settings: [
      {
        key: 'workspace.snapshotEnabled',
        title: 'Save the workspace',
        summary: 'Keep a record of your windows and agents, so that you can restore them.',
        applies: 'At once. Saved workspaces stay.',
        kind: 'switch',
        choices: [
          {
            value: true,
            label: 'On',
          },
          {
            value: false,
            label: 'Off',
          },
        ],
        default: true,
        defaultLabel: 'On',
        value: true,
        valueLabel: 'On',
        changed: false,
        command: 'tmt config set workspace.snapshotEnabled true --global',
      },
      {
        key: 'workspace.snapshotIntervalMs',
        title: 'Time between saves',
        summary: 'Commands save the workspace again only after this long.',
        applies: 'From the next command.',
        kind: 'number',
        choices: [
          {
            value: 0,
            label: 'Save every time',
          },
          {
            value: 30000,
            label: '30 seconds',
          },
          {
            value: 60000,
            label: '1 minute',
          },
          {
            value: 300000,
            label: '5 minutes',
          },
          {
            value: 900000,
            label: '15 minutes',
          },
        ],
        unit: {
          singular: 'second',
          plural: 'seconds',
          per: 1000,
        },
        minimum: 0,
        maximum: 2147483647,
        default: 60000,
        defaultLabel: '1 minute',
        value: 60000,
        valueLabel: '1 minute',
        changed: false,
        command: 'tmt config set workspace.snapshotIntervalMs 60000 --global',
      },
      {
        key: 'service.mode',
        title: 'Background clock',
        summary: 'The clock runs timers and delivers collected messages while no board is open.',
        applies: 'The next time work needs the clock. A running clock goes on.',
        kind: 'choice',
        choices: [
          {
            value: 'auto',
            label: 'Starts by itself',
          },
          {
            value: 'manual',
            label: 'Only when you start it',
          },
        ],
        default: 'auto',
        defaultLabel: 'Starts by itself',
        value: 'auto',
        valueLabel: 'Starts by itself',
        changed: false,
        command: 'tmt config set service.mode auto --global',
      },
    ],
  },
  {
    id: 'advanced',
    title: 'Advanced',
    advanced: true,
    settings: [
      {
        key: 'pasteEnterDelayMs',
        title: 'Pause before Enter',
        summary:
          'The pause between a message and Enter in a pane. Raise it if messages stay unsent.',
        applies: 'From the next message.',
        kind: 'number',
        choices: [
          {
            value: 0,
            label: 'None',
          },
          {
            value: 250,
            label: '250 milliseconds',
          },
          {
            value: 500,
            label: '500 milliseconds',
          },
          {
            value: 1000,
            label: '1 second',
          },
          {
            value: 2000,
            label: '2 seconds',
          },
        ],
        unit: {
          singular: 'millisecond',
          plural: 'milliseconds',
          per: 1,
        },
        minimum: 0,
        maximum: 2147483647,
        default: 500,
        defaultLabel: '500 milliseconds',
        value: 500,
        valueLabel: '500 milliseconds',
        changed: false,
        command: 'tmt config set pasteEnterDelayMs 500 --global',
      },
      {
        key: 'experimental.channel',
        title: 'Message channel for Claude',
        summary:
          'Experimental. Lets you start Claude with --channel, which takes messages without typing.',
        applies: 'The next time an agent starts.',
        kind: 'switch',
        choices: [
          {
            value: true,
            label: 'On',
          },
          {
            value: false,
            label: 'Off',
          },
        ],
        default: false,
        defaultLabel: 'Off',
        value: false,
        valueLabel: 'Off',
        changed: false,
        reason: 'It changes how agents start, so it is set in the terminal.',
        command: 'tmt config set experimental.channel false --global',
      },
      {
        key: 'timeout',
        title: 'Wait for a reply',
        summary: 'How long tmt talk waits before it returns. The reply still arrives later.',
        applies: 'From the next command.',
        kind: 'number',
        unit: {
          singular: 'second',
          plural: 'seconds',
          per: 1,
        },
        minimum: 1,
        maximum: 86400,
        default: 180,
        defaultLabel: '180 seconds',
        value: 90.5,
        valueLabel: '90.5 seconds',
        changed: true,
        reason: 'It can only be changed in the settings file.',
        filePath: 'defaults.timeout',
      },
      {
        key: 'pollInterval',
        title: 'Look for a reply',
        summary: 'How often tmt talk looks for the reply while it waits.',
        applies: 'From the next command.',
        kind: 'number',
        unit: {
          singular: 'second',
          plural: 'seconds',
          per: 1,
        },
        minimum: 1,
        maximum: 9007199254740992,
        default: 1,
        defaultLabel: '1 second',
        value: 1,
        valueLabel: '1 second',
        changed: false,
        reason: 'It can only be changed in the settings file.',
        filePath: 'defaults.pollInterval',
      },
      {
        key: 'captureLines',
        title: 'Lines read from a pane',
        summary: 'How many lines tmt check reads.',
        applies: 'From the next command.',
        kind: 'number',
        unit: {
          singular: 'line',
          plural: 'lines',
          per: 1,
        },
        minimum: 0,
        maximum: 2147483647,
        default: 100,
        defaultLabel: '100 lines',
        value: 100,
        valueLabel: '100 lines',
        changed: false,
        reason: 'It can only be changed in the settings file.',
        filePath: 'defaults.captureLines',
      },
    ],
  },
];

/** The catalog with values a person rarely has: long ones, an invalid one and one without effect. */
export function strainedGroups(): readonly CoreSettingGroup[] {
  const groups = structuredClone(catalogGroups) as unknown as {
    settings: Record<string, unknown>[];
  }[];
  const setting = (key: string) =>
    groups.flatMap((group) => group.settings).find((item) => item.key === key)!;
  const name = 'Ann-Katrin-Sophia-von-Hohenlohe-Langenburg-Weikersheim-of-the-night-shift';
  Object.assign(setting('user.name'), { value: name, valueLabel: name, changed: true });
  Object.assign(setting('service.mode'), { changed: true, invalid: true });
  Object.assign(setting('preambleMode'), { value: 'disabled', valueLabel: 'Off', changed: true });
  Object.assign(setting('preambleEvery'), {
    inactive: 'Has no effect while “Send agent instructions” is off.',
  });
  return groups as unknown as readonly CoreSettingGroup[];
}

/** Remote's closed list (contracts/remote-channel-v1.md, Core settings). */
const WRITABLE = [
  'notes.compactionReminder',
  'notifications.replyBatchWindowMs',
  'notifications.typingQuietMs',
  'preambleMode',
  'preambleEvery',
  'pasteEnterDelayMs',
  'ui.paneBadge',
  'exchange.retentionDays',
];

/** What the settings read and the signed operations both hold when the page opens. */
export function sampleGroups(mode: string): readonly CoreSettingGroup[] {
  if (!mode.startsWith('strained')) return catalogGroups;
  const groups = structuredClone(strainedGroups());
  if (mode === 'strained-editable')
    for (const setting of groups.flatMap(({ settings }) => settings))
      if (setting.key === 'exchange.retentionDays')
        Object.assign(setting, { changed: true, invalid: true });
  return groups;
}

export const sampleAccess = (mode: string): CoreAccess =>
  mode === 'other-browser'
    ? { writable: [], readOnlyReason: 'local_cli_required' }
    : { writable: WRITABLE, readOnlyReason: null };

/** Stands in for the signed operations: it keeps the values, and answers as `mode` says. */
export function sampleRemote(mode: string): CoreSettings | undefined {
  if (
    !['editable', 'other-browser', 'stale', 'refused', 'lost', 'strained-editable'].includes(mode)
  )
    return undefined;
  const groups = structuredClone(sampleGroups(mode));
  const find = (key: string) =>
    groups.flatMap(({ settings }) => settings).find((setting) => setting.key === key)!;
  const put = (key: string, value: CoreValue | null) => {
    const setting = find(key);
    const { unit } = setting;
    setting.value = value ?? setting.default;
    setting.changed = setting.value !== setting.default;
    delete setting.invalid;
    setting.valueLabel =
      setting.choices?.find((choice) => choice.value === setting.value)?.label ??
      (unit ? `${Number(setting.value) / unit.per} ${unit.plural}` : String(setting.value));
  };
  const answered = () => new Promise((resolve) => setTimeout(resolve, 120));
  return {
    async show() {
      await answered();
      return { groups: structuredClone(groups), ...sampleAccess(mode) };
    },
    async set({ key, value }) {
      await answered();
      if (mode === 'refused') return { state: 'refused', reason: 'invalid_value' };
      if (mode === 'stale') put(key, find(key).choices!.at(-1)!.value);
      else put(key, value);
      if (mode === 'lost') return { state: 'unknown' };
      return { state: mode === 'stale' ? 'stale' : 'saved', groups: structuredClone(groups) };
    },
  };
}
