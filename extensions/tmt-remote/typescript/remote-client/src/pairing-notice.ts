/** The shell's own notice for a browser that may not open a module: the shared notice, so a page that
 * is loaded again after its pairing ended says the same thing in the same place (#8762). */
import { createIcon } from '@tmt/browser-ui/glyph';
import { browserUiClasses as c, writeCommand } from '@tmt/browser-ui/static';
import { pairingRecovery, ReopenSessionError, type ReopenSessionReason } from './session-reopen.js';

export interface PairingNotice {
  title: string;
  sentence: string;
  /** What to do, then the command it is about. */
  lead?: string;
  command?: string;
  after?: string;
  /** The label of the one action, which loads the page again. */
  again?: string;
}

/** The words of Work's own notice for a pairing that ended (`strings.ts`, `failurePairing…`). */
const ENDED: Partial<Record<ReopenSessionReason, string>> = {
  revoked: "This browser's pairing was removed.",
  expired: "This browser's pairing expired.",
};

/** Whether the machine ended this browser's pairing, by the refusal of a new session. */
export const endedPairing = (error: unknown): string | undefined =>
  error instanceof ReopenSessionError ? ENDED[error.reason] : undefined;

/** A failure that says nothing about the pairing: the way on is another try, never a new pairing. */
export function connectionNotice(error: unknown): PairingNotice | undefined {
  if (
    error === undefined ||
    endedPairing(error) ||
    (error instanceof ReopenSessionError &&
      (error.reason === 'unpaired' || error.reason === 'mismatch'))
  )
    return undefined;
  return { title: 'Could not connect', sentence: pairingRecovery(error), again: 'Try again' };
}

/** What a browser without a pairing is told; nothing where Remote's own pairing page is the way in. */
export function pairingNotice(
  title: string,
  ended: string | undefined,
  elsewhere: boolean,
): PairingNotice | undefined {
  // A network entry has no pairing page of its own: the owner's invitation is the only way in.
  const command = elsewhere
    ? 'tmt remote members invite Phone --role owner --confirm'
    : 'tmt remote pair';
  if (ended) return { title: 'Access ended', sentence: ended, lead: 'Pair again with:', command };
  if (!elsewhere) return undefined;
  return {
    title: 'Not paired',
    sentence: 'This browser is not paired with this machine.',
    lead: `To open ${title} here, run this on the machine:`,
    command,
    after: 'Then open the link that it prints in this browser.',
  };
}

/** Work's own sizes of the notice (`colab-header.css`, `notice-card.css`): its stylesheet is not
 * here, and this shell's are smaller, so the notice would shrink when the page is loaded again. */
const WORK_SIZES: Readonly<Record<string, string>> = {
  '--tmt-ui-host-eyebrow-line-height': '1.55',
  '--tmt-ui-host-notice-heading-size': 'clamp(26px, 4vw, 36px)',
  '--tmt-ui-notice-heading-line-height': '1.15',
  '--tmt-ui-host-notice-heading-weight': '700',
  '--tmt-ui-host-notice-heading-tracking': '-0.03em',
  '--tmt-ui-host-notice-body-size': '16px',
  '--tmt-ui-host-notice-body-line-height': '1.55',
  '--tmt-ui-host-notice-action-margin': '24px',
  '--tmt-ui-host-action-min-height': '24px',
  '--tmt-ui-host-action-underline-offset': '4px',
  'font-size': '16px',
  'line-height': '1.55',
};

export function drawPairingNotice(eyebrow: string, words: PairingNotice): HTMLElement {
  const make = <T extends keyof HTMLElementTagNameMap>(tag: T, className: string, text = '') => {
    const node = document.createElement(tag);
    if (className) node.className = className;
    node.textContent = text;
    return node;
  };
  const mark = make('div', c.noticeMark);
  const icon = make('span', '');
  icon.setAttribute('aria-hidden', 'true');
  // Work draws its icons in the header's size and in the middle of the line.
  const glyph = createIcon('x');
  Object.assign(glyph.style, {
    width: 'var(--tmt-ui-header-icon-size)',
    height: 'var(--tmt-ui-header-icon-size)',
    verticalAlign: 'middle',
    strokeWidth: 'var(--tmt-ui-header-icon-stroke)',
    strokeLinecap: 'square',
    strokeLinejoin: 'miter',
  });
  icon.append(glyph);
  mark.append(icon, make('span', '', 'failed'));
  const body = make('div', c.noticeBody);
  body.append(make('p', '', words.sentence));
  if (words.lead) body.append(make('p', '', words.lead));
  if (words.command) {
    const command = make('div', c.command);
    const text = make('pre', c.commandText);
    const code = make('code', '');
    writeCommand(code, words.command);
    text.append(code);
    command.append(text);
    body.append(command);
  }
  if (words.after) body.append(make('p', '', words.after));
  const reload = make('button', c.action);
  reload.type = 'button';
  reload.dataset.variant = 'text';
  reload.append(make('span', c.actionLabel, words.again ?? 'Reload'));
  reload.addEventListener('click', () => location.reload());
  const actions = make('div', c.noticeActions);
  actions.append(reload);
  const notice = make('section', c.notice);
  notice.dataset.tone = 'blocked';
  notice.setAttribute('role', 'alert');
  for (const [name, value] of Object.entries(WORK_SIZES)) notice.style.setProperty(name, value);
  const phone = matchMedia('(max-width: 640px)').matches;
  notice.style.width = phone ? 'calc(100% - 40px)' : 'min(680px, calc(100% - 48px))';
  notice.style.margin = `${phone ? '48px' : 'clamp(44px, 11vh, 104px)'} auto 64px`;
  notice.append(
    make('div', c.noticeEyebrow, eyebrow),
    mark,
    make('h2', c.noticeHeading, words.title),
    body,
    actions,
  );
  return notice;
}
