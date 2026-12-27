/** Deterministic management presentation; no credentials, storage or network effects. */
import 'virtual:tokens.css';
import '@tmt/browser-ui/static.css';
import '../src/style.css';
import { createRoot } from 'react-dom/client';
import { ShareDialog } from '../src/share-dialog.js';
import { GuestRefused, type GuestPort, type GuestView } from '../src/guest-port.js';
import {
  ShareRefused,
  type ShareAddress,
  type SharePort,
  type ShareView,
} from '../src/share-port.js';
import type { ManagementPort, ManagementView } from '../src/management.js';

const params = new URLSearchParams(location.search);
const shareCopy = params.has('share-copy');
// With `unconfirmed`, the first verification fails and a second one succeeds.
const unconfirmed = params.has('unconfirmed');
// A deliberately different artifact role proves results do not use the role picker.
const artifactRole = params.get('artifact-role');
let verifications = 0;
const pageId = '11111111-1111-4111-8111-111111111111';
const view: ManagementView = {
  page: {
    pageId,
    sharing: 'link',
    history: params.get('history') === 'current' ? 'current' : 'shared',
    archived: false,
    epoch: '1',
    retentionDays: 30,
    deleted: false,
    lastUpdateAtMs: null,
  },
  root: 'A'.repeat(43),
  revision: '1',
  ownerMember: 'owner',
  members: shareCopy ? [{ id: 'reviewer', role: 'viewer', pages: [pageId] }] : [],
  links: shareCopy
    ? [{ id: '22222222-2222-4222-8222-222222222222', role: 'viewer', pages: [pageId] }]
    : [],
};
let cleaned = false;
const storage = params.has('storage')
  ? {
      read: async () => {
        if (cleaned && params.has('storage-refresh-fail')) throw new Error('fixture read failed');
        return {
          pageId,
          title: 'Review notes',
          contentBytes: 118000,
          historyBytes: cleaned ? 300000 : 4200000,
          commentsBytes: 84000,
          attachmentsBytes: params.has('storage-known') ? 6100000 : null,
          unusedAttachmentBytes: params.has('storage-unused') ? 1200000 : null,
          unusedAttachmentsRemoveAtMs: params.has('storage-unused')
            ? Date.UTC(2026, 10, 30, 12)
            : null,
          totalBytes: null,
          freeable: { history: cleaned || params.has('storage-skipped') ? 0 : 3900000, files: 0 },
          lastCleanedAutomaticallyAtMs: params.has('storage-time') ? Date.now() - 7200000 : null,
          skipped: params.has('storage-skipped') ? 'no-tail' : null,
        };
      },
      reclaim: async () => {
        if (params.has('storage-error'))
          return {
            version: 1 as const,
            page: pageId,
            dryRun: false,
            freeable: { history: 3900000, files: 0 },
            freed: { history: params.has('storage-unknown') ? null : 250000, files: 0 },
            kept: ['comments', 'threads', 'archive'],
            skipped: null,
            error: { code: 'COLAB_UNAVAILABLE', message: 'Cleanup failed' },
          };
        cleaned = true;
        return {
          version: 1 as const,
          page: pageId,
          dryRun: false,
          freeable: { history: 3900000, files: 0 },
          freed: { history: 3900000, files: 0 },
          kept: ['comments', 'threads', 'archive'],
          skipped: null,
        };
      },
    }
  : undefined;
const port: ManagementPort = {
  storage,
  read: async () => view,
  prepare: async (_, selection) => {
    const link =
      selection.operation === 'link.add'
        ? selection.value
        : selection.operation === 'link.remove'
          ? selection.value.replacement
          : null;
    return {
      body: 'fixture-only',
      id: 'operation',
      page: pageId,
      context: view.page,
      operation: selection.operation,
      expiresAt: Date.now() + 60000,
      expectedRevision: '1',
      // New and replacement links carry the captured role and a one-time secret.
      artifact: link
        ? {
            linkId: '22222222-2222-4222-8222-222222222222',
            seed: 'A'.repeat(43),
            space: 'a'.repeat(32),
            root: 'A'.repeat(43),
            role:
              artifactRole === 'viewer' || artifactRole === 'commenter' || artifactRole === 'editor'
                ? artifactRole
                : link.role,
          }
        : undefined,
    };
  },
  send: async () => ({
    operationId: 'operation',
    membershipHead: { revision: '2', statementHash: 'A'.repeat(43) },
  }),
  verify: async () => {
    if (unconfirmed && verifications++ === 0) throw new Error('The signed log is not readable yet');
    return view;
  },
  manageProject: async () => {},
  setPinned: async () => {},
  newPage: async () => {
    throw new Error('not in this fixture');
  },
  setDefaultTemplate: async () => 'starter',
  readTemplates: async () => ({ default: 'starter', templates: [] }),
  setProjects: async () => {},
};
/** The person the page is shared with (#8764), by the state the serve would answer. */
const guest = params.get('guest');
const person = (state: 'invited' | 'joined', name = 'Sam') => ({
  id: '33333333-3333-4333-8333-333333333333',
  name,
  state,
  ...(state === 'invited' && { expiresAt: Date.now() + 86_400_000 }),
});
let guests: GuestView = {
  person: guest === 'invited' || guest === 'joined' ? person(guest) : null,
  cleaning: guest === 'cleaning',
  ...(guest === 'other-page' || guest === 'blocks-only' ? { unavailable: guest } : {}),
};
const guestCalls: string[] = [];
Object.assign(window, {
  guestCalls,
  guestJoins: () => (guests = { ...guests, person: person('joined', guests.person?.name) }),
});
const guestPort: GuestPort = {
  read: async () => {
    if (guest === 'unread') throw new Error('fixture read failed');
    return guests;
  },
  invite: async (_page, name) => {
    guestCalls.push(`invite ${name}`);
    if (guest === 'refused') throw new GuestRefused();
    guests = { person: person('invited', name), cleaning: false };
    // The invite was made, and its answer was lost on the way.
    if (guest === 'lost') throw new Error('fixture answer lost');
    return { view: guests, url: `https://hub.example/r/fixture/join#${'k'.repeat(43)}` };
  },
  remove: async () => {
    guestCalls.push('remove');
    guests = { person: null, cleaning: guests.person?.state === 'joined' };
    return guests;
  },
};
/** The page's links (#8980), by the state the serve would answer. */
const shares = params.get('shares');
const hosted = shares?.startsWith('hosted');
const OPEN = { edit: 1, view: 2 } as const;
const address = (n: number, right: 'edit' | 'view', name?: string): ShareAddress => ({
  id: `44444444-4444-4444-8444-${String(n).padStart(12, '0')}`,
  right,
  client: name ? 'mcp' : 'browser',
  ...(name && { name }),
});
let shareState: ShareView = {
  shared:
    shares === 'shared' ||
    shares === 'away' ||
    shares === 'closed' ||
    shares === 'hosted-shared' ||
    shares?.startsWith('stop-') ||
    shares?.startsWith('working')
      ? {
          workspace: shares === 'hosted-shared' ? 'Trial' : 'Home',
          reachable: shares !== 'away',
          addresses:
            shares === 'closed' || shares?.startsWith('working')
              ? []
              : shares === 'hosted-shared'
                ? [{ ...address(OPEN.edit, 'edit', 'Robin'), client: 'person' as const }]
                : [
                    address(OPEN.edit, 'edit'),
                    address(OPEN.view, 'view'),
                    address(3, 'edit', 'Scout'),
                  ],
        }
      : null,
  workspaces:
    shares === 'no-workspace'
      ? []
      : [
          { name: 'Home', address: '127.0.0.1:7444', default: true },
          { name: 'Work', address: '127.0.0.1:7555', default: false },
          ...(hosted
            ? [
                {
                  name: 'Trial',
                  address: 'https://pages.example.dev',
                  default: false,
                  hosted: true as const,
                },
              ]
            : []),
        ],
  ...((shares === 'none' || shares === 'missing' || shares === 'large' || hosted) && {
    goes: {
      pictures: 3,
      files: 2,
      bytes: 14_000_000,
      missing: shares === 'missing' ? ['plan.pdf'] : [],
      ...(hosted && {
        text: shares === 'hosted-large' ? 5_000_000 : 1_000_000,
        hostedText: 4_194_304,
      }),
    },
  }),
  ...(shares === 'working' && { working: 'start' as const }),
  ...(shares === 'working-stop' && { working: 'stop' as const }),
  ...(shares === 'html' && { unavailable: 'blocks-only' as const }),
};
/** The serve goes on with the work, until the test says that it is through. */
let through = false;
Object.assign(window, {
  shareThrough: () => (through = true),
  // Somebody stops it by a command.
  shareStopped: () => (shareState = { ...shareState, shared: null }),
});
async function goesOn() {
  await new Promise((resolve) => setTimeout(resolve, 100));
  if (!through) throw new ShareRefused('COLAB_SHARE_UNFINISHED');
  const { working: _, ...rest } = shareState;
  shareState = rest;
}
const shareCalls: string[] = [];
Object.assign(window, { shareCalls });
const shareAddresses = (addresses: readonly ShareAddress[]) =>
  (shareState = { ...shareState, shared: { ...shareState.shared!, addresses } });
const sharePort: SharePort = {
  read: async () => {
    if (shares === 'working' && through) shareAddresses([address(OPEN.edit, 'edit')]);
    const { working: _, ...rest } = shareState;
    if (through) shareState = rest;
    const now = shareState;
    // It answers from the second time on.
    if (shares === 'away' && now.shared)
      shareState = { ...now, shared: { ...now.shared, reachable: true } };
    return now;
  },
  start: async (_page, workspace) => {
    shareCalls.push(`start ${workspace}`);
    if (shares === 'long') await goesOn();
    if (shares === 'refused') throw new ShareRefused();
    if (shares === 'hosted-daily') throw new ShareRefused('COLAB_SHARE_DAILY');
    if (shares === 'hosted-shut') throw new ShareRefused('COLAB_SHARE_CLOSED');
    if (shares === 'large') throw new ShareRefused('COLAB_SHARE_TOO_LARGE');
    shareState = { ...shareState, shared: { workspace, reachable: true, addresses: [] } };
    shareAddresses([address(OPEN.edit, 'edit'), address(OPEN.view, 'view')]);
    // It was shared, and the answer was lost on the way.
    if (shares === 'lost') throw new Error('fixture answer lost');
    return shareState;
  },
  add: async (_page, { right, client, name }) => {
    shareCalls.push(`add ${client} ${right} ${name ?? ''}`.trim());
    const { addresses } = shareState.shared!;
    return shareAddresses([...addresses, address(10 + addresses.length, right, name)]);
  },
  copy: async (_page, id) => {
    shareCalls.push('copy');
    if (shares === 'hosted-shared') return 'https://pages.example.dev/P';
    return `http://127.0.0.1:7444/#${id.slice(-1).repeat(43)}`;
  },
  end: async (_page, id) => {
    shareCalls.push('end');
    if (shares === 'stop-unsure') throw new Error('fixture answer lost');
    return shareAddresses(shareState.shared!.addresses.filter((one) => one.id !== id));
  },
  stop: async () => {
    shareCalls.push('stop');
    if (shares === 'stop-unsure') throw new Error('fixture answer lost');
    if (shares === 'working-stop') await goesOn();
    if (shares === 'stop-slow' && shareCalls.length <= 61)
      throw new ShareRefused('COLAB_SHARE_UNFINISHED');
    if (shares === 'stop-lost') throw new ShareRefused('COLAB_SHARE_LOST');
    if (shares === 'stop-full') throw new ShareRefused('COLAB_SHARE_NO_ROOM');
    shareState = { ...shareState, shared: null };
    return {
      view: shareState,
      ...(shares === 'stop-slow' && { unconfirmed: true }),
      ...(shares === 'stop-undeleted' && { undeleted: true }),
      ...(shares === 'none' && {
        saved: '55555555-5555-4555-8555-555555555555',
        comments: ['66666666-6666-4666-8666-666666666666'],
      }),
    };
  },
};
const root = createRoot(document.getElementById('root')!);
root.render(
  <ShareDialog
    port={{
      ...port,
      ...(guest !== null && { guests: guestPort }),
      ...(shares !== null && { shares: sharePort }),
    }}
    pageId={pageId}
    title="Review notes"
    close={() => Object.assign(window, { dialogClosed: true })}
    committed={() => {}}
  />,
);

import { BrowserCommand } from '@tmt/browser-ui/react';
import { useState } from 'react';
export const longCommand = `tmt result "<café>"\n# ${'x'.repeat(256)}`;
function LongCommand() {
  const [feedback, setFeedback] = useState('');
  return (
    <BrowserCommand
      text={longCommand}
      feedback={feedback}
      action={
        <button
          type="button"
          className="tmt-ui-command-copy"
          onClick={async () => {
            await navigator.clipboard.writeText(longCommand);
            setFeedback('Copied.');
          }}
        >
          Copy
        </button>
      }
    />
  );
}
export function mountLong() {
  for (const dialog of document.querySelectorAll('dialog[open]'))
    (dialog as HTMLDialogElement).close();
  document.getElementById('root')!.hidden = true;
  const host = document.createElement('div');
  document.body.append(host);
  createRoot(host).render(<LongCommand />);
}
